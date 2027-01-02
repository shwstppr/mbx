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
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/shapeblue/mbx/internal/errkind"
	"github.com/shapeblue/mbx/internal/infra"
)

// runRunner plays a simulator for all steps of a run.
type runRunner struct {
	noseRunner
	during func(line string)
}

func (r *runRunner) Run(ctx context.Context, command infra.Command) error {
	if r.during != nil {
		r.during(strings.Join(command.Args, " "))
	}
	if r.fail != "" && strings.Contains(strings.Join(command.Args, " "), r.fail) {
		return errors.New("failed")
	}
	if command.Name == "cp" {
		return os.CopyFS(command.Args[len(command.Args)-1], os.DirFS(command.Args[len(command.Args)-2]))
	}
	if command.Name == "docker" && command.Stdin != nil {
		data, _ := io.ReadAll(command.Stdin)
		if strings.Contains(string(data), "tar czf") {
			_, err := io.WriteString(command.Output, "logs")
			return err
		}
		command.Stdin = strings.NewReader(string(data))
	}
	return r.noseRunner.Run(ctx, command)
}

func runCore(t *testing.T) (*Core, *runRunner, RunOptions) {
	t.Helper()
	core := newCore(t, nil, nil)
	runner := &runRunner{}
	core.runner, core.libvirt.Runner = runner, runner
	core.newZoneMaker = func(string) zoneMaker { return &fakeZones{} }
	core.makeBuild = func(_ context.Context, o PackageOptions) (*Build, error) {
		for path, content := range map[string]string{"client/target/cloud-client-ui-4.22.jar": "", "setup/dev/basic.cfg": `{"zones": [{"name": "z"}]}`} {
			path = filepath.Join(buildDir(o.OutputDir, o.Ref, o.PR), o.Distro, path)
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				return nil, err
			}
			if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
				return nil, err
			}
		}
		return &Build{Repo: o.Repo, PR: o.PR, Ref: o.Ref, Distro: o.Distro, Commit: "abc"}, nil
	}
	return core, runner, RunOptions{
		Package: &PackageOptions{Repo: "a/b", Ref: "12", PR: "12", OutputDir: core.BuildsDir()},
		Deploy:  DeployOptions{Name: "a", Type: Simulator, HostTemplate: "mbxt-kvm-el8", MgmtTemplate: "mbxt-kvm-el8", Hosts: 1, Servers: 1, Zone: "basic"},
		Test:    TestOptions{Tests: []string{"test_a"}, Tags: "advanced", Limit: time.Minute},
	}
}

func stepsOf(report RunReport) string {
	names := []string{}
	for _, step := range report.Steps {
		name := step.Name
		if step.Error != "" {
			name += "!"
		}
		names = append(names, name)
	}
	return strings.Join(names, ", ")
}

func TestRun(t *testing.T) {
	core, _, options := runCore(t)
	report, err := core.Run(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}
	if got := stepsOf(report); got != "build for simulator, deploy, launch, test, save logs, destroy" {
		t.Errorf("steps: %s", got)
	}
	if report.Result != RunFailed || report.Kept || report.Tests == nil || report.Tests.Passed != 1 || report.Ended == nil || len(report.Builds) != 1 {
		t.Errorf("got %+v", report)
	}
	if envs, _ := core.store.List(); len(envs) != 0 {
		t.Errorf("left %v", envs)
	}
	// All of it is there without the environment
	for _, file := range []string{"report.json", "report.md", "run.log", "tests/smoke.test_a.xml", "tests/results.json", report.Env + "-sim1-logs.tar.gz"} {
		if info, err := os.Stat(filepath.Join(report.Dir, file)); err != nil || info.Size() == 0 {
			t.Errorf("%s: %v, %v", file, info, err)
		}
	}
	text, _ := os.ReadFile(filepath.Join(report.Dir, "report.md"))
	for _, want := range []string{"# a: failed", "a/b PR 12 at abc", "1 passed, 2 failed, 1 skipped", "| smoke/test_a | test_02 | no VM", "| destroy |"} {
		if !strings.Contains(string(text), want) {
			t.Errorf("no %q in %s", want, text)
		}
	}
	runs, err := core.Runs()
	if err != nil || len(runs) != 1 || runs[0].Result != RunFailed || runs[0].Env != report.Env {
		t.Errorf("got %+v, %v", runs, err)
	}
}

func TestRunKeepsTheEnv(t *testing.T) {
	core, _, options := runCore(t)
	options.Keep = true
	report, err := core.Run(context.Background(), options)
	if envs, _ := core.store.List(); err != nil || !report.Kept || len(envs) != 1 || envs[0].Name != report.Env {
		t.Errorf("got %+v, %v, %v", report, envs, err)
	}
}

func TestRunWithAnOldBuild(t *testing.T) {
	core, _, options := runCore(t)
	if _, err := core.makeBuild(context.Background(), PackageOptions{Ref: "4.22", Distro: "simulator", OutputDir: core.BuildsDir()}); err != nil {
		t.Fatal(err)
	}
	core.makeBuild = nil
	options.Package, options.Deploy.Repo = nil, filepath.Join(core.BuildsDir(), "4.22")
	if report, err := core.Run(context.Background(), options); err != nil || !strings.HasPrefix(stepsOf(report), "deploy,") {
		t.Errorf("got %+v, %v", report, err)
	}
}

func TestRunThatFails(t *testing.T) {
	for _, test := range []struct{ fail, steps, step string }{
		{"build", "build for simulator!", "build"},
		{"run -d", "build for simulator, deploy!, save logs, destroy", "deploy"},
		{"deployDataCenter", "build for simulator, deploy, launch!, save logs, destroy", "launch"},
	} {
		core, runner, options := runCore(t)
		runner.fail = test.fail
		if test.fail == "build" {
			core.makeBuild = func(context.Context, PackageOptions) (*Build, error) { return nil, errors.New("no build") }
		}
		report, err := core.Run(context.Background(), options)
		if err == nil || report.Result != RunError || report.Error == "" || stepsOf(report) != test.steps {
			t.Errorf("%s: got %q, %+v, %v", test.fail, stepsOf(report), report, err)
		}
		if _, fix := errkind.Details(err); !strings.Contains(fix, report.Dir) || strings.Contains(fix, "was kept") {
			t.Errorf("%s: got fix %q", test.fail, fix)
		}
		if envs, _ := core.store.List(); len(envs) != 0 {
			t.Errorf("%s: left %v", test.fail, envs)
		}
	}
}

func TestRunThatIsInterrupted(t *testing.T) {
	core, runner, options := runCore(t)
	ctx, cancel := context.WithCancel(context.Background())
	runner.during = func(line string) {
		if strings.Contains(line, "FILE=smoke/test_a") {
			cancel()
		}
	}
	report, err := core.Run(ctx, options)
	if !errors.Is(err, context.Canceled) || report.Result != RunError || report.Kept {
		t.Errorf("got %+v, %v", report, err)
	}
	if envs, _ := core.store.List(); len(envs) != 0 {
		t.Errorf("left %v", envs)
	}
}

func TestPlanRun(t *testing.T) {
	core, _ := deployCore(t)
	good := RunOptions{Package: &PackageOptions{Repo: "a/b", Ref: "4.22"}, Deploy: standard, Test: TestOptions{All: true, Tags: "advanced"}}
	good.Deploy.HostTemplate, good.Deploy.Repo = "mbxt-kvm-ubuntu24", ""
	plan, distros, err := core.PlanRun(context.Background(), good)
	if err != nil || strings.Join(distros, " ") != "el8 debian" || len(plan.VMs) != 3 || plan.VMs[0].Repo != "" {
		t.Errorf("got %+v, %v, %v", plan, distros, err)
	}
	for name, test := range map[string]struct {
		change func(*RunOptions)
		want   error
	}{
		"test":     {func(o *RunOptions) { o.Test.Tests = []string{"x"} }, errkind.ErrUsage},
		"ref":      {func(o *RunOptions) { o.Package = &PackageOptions{Repo: "a/b", Ref: "../x"} }, errkind.ErrUsage},
		"hosts":    {func(o *RunOptions) { o.Deploy.Hosts = 3 }, errkind.ErrUsage},
		"template": {func(o *RunOptions) { o.Deploy.HostTemplate = "mbxt-kvm-el10" }, errkind.ErrNotFound},
		"running":  {func(o *RunOptions) { o.Deploy.HostTemplate = "mbxt-kvm-el9" }, errkind.ErrConflict},
		"build":    {func(o *RunOptions) { o.Package, o.Deploy.Repo = nil, "/nowhere" }, errkind.ErrNotFound},
	} {
		options := good
		test.change(&options)
		if _, _, err := core.PlanRun(context.Background(), options); !errors.Is(err, test.want) {
			t.Errorf("%s: got %v", name, err)
		}
		if report, err := core.Run(context.Background(), options); err == nil || report.Dir != "" {
			t.Errorf("%s: started anyway", name)
		}
	}
}

func TestLostConnections(t *testing.T) {
	core, runner, options := runCore(t)
	options.Keep = true
	report, err := core.Run(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}
	tests := TestOptions{Tests: []string{"test_crash", "component/test_c", "test_a", "test_a", "test_a"}, Tags: "advanced", Limit: time.Minute}
	// One that is lost does not end it
	runner.fail = "FILE=component/test_c"
	got, err := core.Test(context.Background(), report.Env, tests)
	if err != nil || len(got.Tests) != 14 || !strings.Contains(got.Tests[1].Message, "could not be run") {
		t.Errorf("got %+v, %v", got, err)
	}
	runner.fail = "FILE="
	if got, err := core.Test(context.Background(), report.Env, tests); err == nil || len(got.Tests) != maxBroken || got.Failed != maxBroken {
		t.Errorf("got %+v, %v", got, err)
	}
}
