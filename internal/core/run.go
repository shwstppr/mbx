// Licensed to the Apache Software Foundation (ASF) under one
// or more contributor license agreements.  See the NOTICE file
// distributed with this work for additional information
// regarding copyright ownership.  The ASF licenses this file
// to you under the Apache License, Version 2.0 (the
// "License"); you may not use this file except in compliance
// with the License.  You may obtain a copy of the License at
//
//   http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing,
// software distributed under the License is distributed on an
// "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY
// KIND, either express or implied.  See the License for the
// specific language governing permissions and limitations
// under the License.

package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/shapeblue/mbx/internal/errkind"
	"github.com/shapeblue/mbx/internal/state"
)

// RunOptions say what Run does from a branch or PR to the results of tests.
type RunOptions struct {
	// Package is what to build. Its distribution comes from the environment. Without it,
	// Deploy has the repo of a build that exists.
	Package *PackageOptions
	Deploy  DeployOptions
	Test    TestOptions
	// Keep leaves the environment for after the report, also when something fails.
	Keep bool
}

// Results of a run.
const (
	RunPassed = "passed"
	// RunFailed means that tests failed, and RunError that the run could not be finished.
	RunFailed = "failed"
	RunError  = "error"
	// RunRunning is for one that has not ended, or was killed.
	RunRunning = "running"
)

// RunStep is a part of a run.
type RunStep struct {
	Name    string  `json:"name"`
	Seconds float64 `json:"seconds"`
	Error   string  `json:"error,omitempty"`
}

// RunReport is the result of Run.
type RunReport struct {
	Name    string      `json:"name"`
	Result  string      `json:"result"`
	Error   string      `json:"error,omitempty"`
	Started time.Time   `json:"started"`
	Ended   *time.Time  `json:"ended,omitempty"`
	Owner   string      `json:"owner,omitempty"`
	Env     string      `json:"env,omitempty"`
	Kept    bool        `json:"kept"`
	Builds  []Build     `json:"builds"`
	Steps   []RunStep   `json:"steps"`
	Tests   *TestReport `json:"tests,omitempty"`
	// Dir has this report, the log, and those of the tests and VMs.
	Dir string `json:"dir"`
}

const runReportFile = "report.json"

func (c *Core) runsDir() string { return filepath.Join(c.jobsDir, "runs") }

// Runs returns the reports of all runs, newest first.
func (c *Core) Runs() ([]RunReport, error) {
	paths, err := filepath.Glob(filepath.Join(c.runsDir(), "*", runReportFile))
	if err != nil {
		return nil, err
	}
	runs := []RunReport{}
	for _, path := range paths {
		var run RunReport
		if data, err := os.ReadFile(path); err == nil && json.Unmarshal(data, &run) == nil {
			runs = append(runs, run)
		}
	}
	slices.Reverse(runs) // Glob sorts them, and the names start with the time
	return runs, nil
}

// distros returns what the packages of an environment must be built for.
func (o DeployOptions) distros() []string {
	if o.Type == Simulator {
		return []string{simulatorDistro}
	}
	distros := []string{}
	for _, m := range o.machines("") {
		if name := systemOf(m.template).Name; !slices.Contains(distros, name) {
			distros = append(distros, name)
		}
	}
	return distros
}

// PlanRun checks what can be checked before a build, as that takes long. It changes
// nothing, and returns the distributions to build for.
func (c *Core) PlanRun(ctx context.Context, options RunOptions) (Plan, []string, error) {
	if _, err := options.Test.files(); err != nil {
		return Plan{}, nil, err
	}
	deploy := options.Deploy
	if options.Package == nil {
		plan, err := c.PlanDeploy(ctx, deploy)
		return plan, []string{}, err
	}
	if err := deploy.check(); err != nil {
		return Plan{}, nil, err
	}
	distros := deploy.distros()
	for _, distro := range distros {
		build := *options.Package
		build.Distro = distro
		if err := build.check(); err != nil {
			return Plan{}, nil, err
		}
	}
	if deploy.Type == Simulator {
		if !validZone.MatchString(deploy.Zone) {
			return Plan{}, nil, fmt.Errorf("%w: invalid zone %q", errkind.ErrUsage, deploy.Zone)
		}
		plan, err := c.plan(deploy, nil)
		return plan, distros, err
	}
	// A URL is not looked at, so this checks all but the packages
	deploy.Repo, deploy.HostRepo = "https://the.build/", ""
	plan, err := c.PlanDeploy(ctx, deploy)
	for i := range plan.VMs {
		plan.VMs[i].Repo = ""
	}
	return plan, distros, err
}

// Run builds CloudStack, makes an environment with it, and tests that. It always returns
// a report when it has started. After that it destroys the environment, unless it must
// be kept. Tests that fail are in the report, and are no error.
func (c *Core) Run(ctx context.Context, options RunOptions) (report RunReport, err error) {
	_, distros, err := c.PlanRun(ctx, options)
	if err != nil {
		return report, err
	}
	report = RunReport{Name: options.Deploy.Name, Result: RunRunning, Started: *now(), Owner: c.owner, Builds: []Build{}, Steps: []RunStep{}}
	id, err := randomID()
	if err != nil {
		return report, err
	}
	report.Dir = filepath.Join(c.runsDir(), report.Started.Format("20060102150405")+"-"+report.Name+"-"+id)
	if err := os.MkdirAll(report.Dir, 0o775); err != nil {
		return report, err
	}
	log, err := os.OpenFile(filepath.Join(report.Dir, "run.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o664)
	if err != nil {
		return report, err
	}
	defer log.Close()
	before := c.progress
	c.progress = &syncWriter{w: io.MultiWriter(before, log)}
	defer func() { c.progress = before }()

	// Saved after each step, to follow it and for when this is killed
	save := func() {
		if err := errors.Join(state.WriteJSON(filepath.Join(report.Dir, runReportFile), report),
			os.WriteFile(filepath.Join(report.Dir, "report.md"), []byte(report.Markdown()), 0o664)); err != nil {
			c.logf("Warning: could not save the report: %v", err)
		}
	}
	step := func(name string, do func() error) error {
		c.logf("== %s", name)
		started := time.Now()
		err := do()
		done := RunStep{Name: name, Seconds: time.Since(started).Round(time.Second).Seconds()}
		if err != nil {
			done.Error = err.Error()
		}
		report.Steps = append(report.Steps, done)
		save()
		return err
	}
	save()

	err = c.runSteps(ctx, options, distros, &report, step)
	report.Result = RunPassed
	switch {
	case err != nil:
		report.Result, report.Error = RunError, err.Error()
	case report.Tests != nil && report.Tests.Failed > 0:
		report.Result = RunFailed
	}

	if report.Env != "" {
		if ctx.Err() == nil {
			step("save logs", func() error { return c.saveLogs(ctx, report.Env, report.Dir) })
		}
		c.takeTests(&report)
		report.Kept = true
		if !options.Keep {
			// Also when this was interrupted, where a job has two minutes to clean up
			cleaning, cancel := context.WithoutCancel(ctx), context.CancelFunc(func() {})
			if ctx.Err() != nil {
				cleaning, cancel = context.WithTimeout(cleaning, 100*time.Second)
			}
			defer cancel()
			destroyErr := step("destroy", func() error { return c.Destroy(cleaning, report.Env) })
			report.Kept = destroyErr != nil
			if destroyErr != nil {
				c.logf("Warning: remove environment %s with 'mbx destroy %[1]s'", report.Env)
			}
		}
	}
	report.Ended = now()
	save()
	fix := "see the report in " + report.Dir
	if report.Kept {
		fix += fmt.Sprintf(". Environment %s was kept, remove it with 'mbx destroy %[1]s'", report.Env)
	}
	return report, errkind.WithFix(err, fix)
}

func (c *Core) runSteps(ctx context.Context, options RunOptions, distros []string, report *RunReport, step func(string, func() error) error) error {
	deploy := options.Deploy
	if options.Package != nil {
		// One after the other, as each needs much memory
		for _, distro := range distros {
			err := step("build for "+distro, func() error {
				wanted := *options.Package
				wanted.Distro = distro
				build, err := c.makeBuild(ctx, wanted)
				if err == nil {
					report.Builds = append(report.Builds, *build)
				}
				return err
			})
			if err != nil {
				return errkind.AtStep(err, "build")
			}
		}
		deploy.Repo, deploy.HostRepo = buildDir(options.Package.OutputDir, options.Package.Ref, options.Package.PR), ""
	}
	err := step("deploy", func() error {
		env, err := c.Deploy(ctx, deploy)
		report.Env = env.Name // also when it failed, to destroy it
		return err
	})
	if err != nil {
		return errkind.AtStep(err, "deploy")
	}
	err = step("launch", func() error {
		_, err := c.Launch(ctx, report.Env)
		return err
	})
	if err != nil {
		return errkind.AtStep(err, "launch")
	}
	err = step("test", func() error {
		tests, err := c.Test(ctx, report.Env, options.Test)
		if tests.Dir != "" {
			report.Tests = &tests
		}
		return err
	})
	return errkind.AtStep(err, "test")
}

// takeTests copies the results of the tests, which go with the environment.
func (c *Core) takeTests(report *RunReport) {
	if report.Tests == nil {
		return
	}
	from, to := report.Tests.Dir, filepath.Join(report.Dir, "tests")
	if err := os.CopyFS(to, os.DirFS(from)); err != nil {
		c.logf("Warning: could not copy the results of the tests: %v", err)
		return
	}
	report.Tests.Dir = to
	for i, test := range report.Tests.Tests {
		report.Tests.Tests[i].Message = strings.ReplaceAll(test.Message, from, to)
	}
}

// logsOf writes an archive of the logs of a VM. Files can change while they are read.
const logsOf = `cd /
set --
for dir in var/log/cloudstack var/log/libvirt tmp/MarvinLogs marvin/log; do
  if [ -e "$dir" ]; then set -- "$@" "$dir"; fi
done
if [ $# -gt 0 ]; then tar czf - --ignore-failed-read "$@" 2>/dev/null || true; fi
`

// saveLogs saves the logs of all VMs that run.
func (c *Core) saveLogs(ctx context.Context, name, dir string) error {
	env, release, err := c.use(name)
	if err != nil {
		return err
	}
	defer release()
	defined, err := c.vms(ctx, env)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	var errs []error
	for _, vm := range env.VMs {
		status := c.vmStatus(ctx, vm, defined)
		if status.IP == "" {
			c.logf("Warning: %s is not running, so its logs are not in the report", vm.Name)
			continue
		}
		file, err := os.Create(filepath.Join(dir, vm.Name+"-logs.tar.gz"))
		if err != nil {
			return err
		}
		err = c.runOn(ctx, file, testPlace{vm: vm, ip: status.IP}, logsOf, nil)
		if err != nil {
			err = fmt.Errorf("%s: %w", vm.Name, err)
		}
		errs = append(errs, err, file.Close())
	}
	return errors.Join(errs...)
}

// Markdown returns the report for people, such as for a comment on a PR.
func (r RunReport) Markdown() string {
	text := new(strings.Builder)
	fmt.Fprintf(text, "# %s: %s\n\n", r.Name, r.Result)
	if r.Error != "" {
		fmt.Fprintf(text, "%s\n\n", r.Error)
	}
	for _, b := range r.Builds {
		ref := b.Ref
		if b.PR != "" {
			ref = "PR " + b.PR
		}
		fmt.Fprintf(text, "- %s %s at %s, version %s for %s\n", b.Repo, ref, b.Commit, b.Version, b.Distro)
	}
	if len(r.Builds) > 0 {
		text.WriteString("\n")
	}
	text.WriteString("| Step | Time | Result |\n|---|---|---|\n")
	for _, s := range r.Steps {
		result := "ok"
		if s.Error != "" {
			result = "failed: " + cell(s.Error)
		}
		fmt.Fprintf(text, "| %s | %v | %s |\n", s.Name, time.Duration(s.Seconds)*time.Second, result)
	}
	if r.Tests == nil {
		return text.String()
	}
	fmt.Fprintf(text, "\n%d passed, %d failed, %d skipped\n", r.Tests.Passed, r.Tests.Failed, r.Tests.Skipped)
	for _, result := range []string{TestFailed, TestSkipped} {
		rows := ""
		for _, test := range r.Tests.Tests {
			if test.Result == result {
				rows += fmt.Sprintf("| %s | %s | %s |\n", test.File, test.Name, cell(test.Message))
			}
		}
		if rows != "" {
			fmt.Fprintf(text, "\n## Tests that were %s\n\n| File | Test | Message |\n|---|---|---|\n%s", result, rows)
		}
	}
	return text.String()
}

// cell makes a text fit in a table.
func cell(text string) string {
	return strings.NewReplacer("|", "\\|", "\r", " ", "\n", " ", "<", "&lt;").Replace(text)
}
