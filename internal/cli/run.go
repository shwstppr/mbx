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

package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/shapeblue/mbx/internal/core"
	"github.com/shapeblue/mbx/internal/errkind"
)

const runUsage = `Usage: mbx run --tag <tag> | --pr <number> | --build <tag>  <test>... | --all  [options]
       mbx run --reports

Goes from a branch or PR of CloudStack to test results: builds the packages, makes an
environment with them, launches its zone, runs Marvin tests and writes a report with the
logs. Then it destroys the environment. The exit code is 1 when a test fails.

What to test:
  --tag <tag>         build this branch, tag, SHA or PR number
  --pr <number>       build this PR
  --repo <repo>       GitHub repo to build from (default: apache/cloudstack)
  --flags <flags>     Maven flags, separated by commas (default: -DskipTests)
  --ci                for a simulator, take what the CI of CloudStack compiled
  --build <tag>       build nothing, and use what was built of this before

Environment:
  --name <name>       (default: run)
  --type <type>       all-in-one (default), standard or simulator
  --template <name>   for all VMs (default: ` + defaultTemplate + `)
  --hostcount <1 or 2>   hosts of a standard environment (default: 2). Tests that
                      migrate VMs need two
  --mgmt-count <1 to 3>  its management servers (default: 1)
  --storage <server>  primary storage, as for 'mbx deploy' (default: NFS)
  --storage-size <GB> how much of that it gets
  --zone <name>       zone of a simulator (default: advdualzone)

Tests, as for 'mbx test':
  --all               all smoke tests, which takes many hours
  --tags <tags>       (default: advanced)
  --timeout <time>    limit for each file (default: 2h)

  --keep              do not destroy the environment, also when something fails
  --dry-run           only check, and show what would be made
  --reports           run nothing, and list the reports of before

Examples:
  mbx run --pr 1234 test_vm_life_cycle test_service_offerings
  mbx --background run --tag 4.22 --type standard --template mbxt-kvm-ubuntu24 --all
`

func (a *app) runCommand(ctx context.Context, args []string) error {
	o := core.RunOptions{}
	var tag, pr, repo, mavenFlags, build, template string
	var ci, dryRun, reports bool
	flags := flag.NewFlagSet("run", flag.ContinueOnError)
	flags.StringVar(&tag, "tag", "", "")
	flags.StringVar(&pr, "pr", "", "")
	flags.StringVar(&repo, "repo", "apache/cloudstack", "")
	flags.StringVar(&mavenFlags, "flags", "-DskipTests", "")
	flags.BoolVar(&ci, "ci", false, "")
	flags.StringVar(&build, "build", "", "")
	flags.StringVar(&o.Deploy.Name, "name", "run", "")
	flags.StringVar((*string)(&o.Deploy.Type), "type", string(core.AllInOne), "")
	flags.StringVar(&template, "template", defaultTemplate, "")
	flags.IntVar(&o.Deploy.Hosts, "hostcount", 0, "")
	flags.IntVar(&o.Deploy.Servers, "mgmt-count", 1, "")
	flags.StringVar(&o.Deploy.Zone, "zone", "advdualzone", "")
	flags.StringVar(&o.Deploy.Storage, "storage", "", "")
	flags.IntVar(&o.Deploy.StorageGB, "storage-size", 0, "")
	flags.BoolVar(&o.Test.All, "all", false, "")
	flags.StringVar(&o.Test.Tags, "tags", "advanced", "")
	flags.DurationVar(&o.Test.Limit, "timeout", 2*time.Hour, "")
	flags.BoolVar(&o.Keep, "keep", false, "")
	flags.BoolVar(&dryRun, "dry-run", false, "")
	flags.BoolVar(&reports, "reports", false, "")
	tests, err := parseRest(flags, args)
	if errors.Is(err, flag.ErrHelp) {
		fmt.Fprint(a.stdout, runUsage)
		return nil
	}
	if err == nil && reports {
		if flags.NFlag() > 1 || len(tests) > 0 {
			return fmt.Errorf("%w: --reports takes nothing else", errkind.ErrUsage)
		}
		return a.runReports()
	}
	o.Test.Tests = tests
	sources := 0
	for _, source := range []string{tag, pr, build} {
		if source != "" {
			sources++
		}
	}
	switch {
	case err != nil:
	case sources != 1:
		err = fmt.Errorf("%w: give one of --tag, --pr and --build", errkind.ErrUsage)
	case o.Test.Limit < time.Second:
		err = fmt.Errorf("%w: --timeout must be at least a second", errkind.ErrUsage)
	case ci && (build != "" || o.Deploy.Type != core.Simulator):
		err = fmt.Errorf("%w: --ci is only for a simulator that is built", errkind.ErrUsage)
	}
	if err != nil {
		return fmt.Errorf("%w, see 'mbx run --help'", err)
	}
	if o.Deploy.MgmtTemplate, o.Deploy.HostTemplate = template, template; o.Deploy.Hosts == 0 {
		o.Deploy.Hosts = 1
		if o.Deploy.Type == core.Standard {
			o.Deploy.Hosts = 2
		}
	}
	o.Deploy.Storage = storageOf(o.Deploy.Storage)
	if build != "" {
		if o.Deploy.Repo, err = a.core.FindBuild(build); err != nil {
			return err
		}
	} else {
		// The defaults are the ones of 'mbx package'
		ref := tag
		if ref == "" {
			ref = pr
		}
		packages, err := packageOptions([]string{"--repo=" + repo, "--tag=" + ref, "--pr=" + pr, "--flags=" + mavenFlags}, a.cfg.NFSDir)
		if err != nil {
			return err
		}
		packages.CI = ci
		o.Package = &packages
	}
	if dryRun {
		return a.planRun(ctx, o)
	}
	report, err := a.core.Run(ctx, o)
	a.env = report.Env
	if err != nil {
		return err
	}
	if a.json {
		err = a.printJSON(report)
	} else {
		fmt.Fprintf(a.stdout, "\n%s\nThe report is in %s\n", report.Markdown(), report.Dir)
		if report.Kept {
			fmt.Fprintf(a.stdout, "Environment %s was kept, remove it with:\n  mbx destroy %[1]s\n", report.Env)
		}
	}
	if err == nil && report.Result == core.RunFailed {
		return errTestsFailed
	}
	return err
}

func (a *app) planRun(ctx context.Context, o core.RunOptions) error {
	plan, distros, err := a.core.PlanRun(ctx, o)
	if err != nil {
		return err
	}
	if a.json {
		return a.printJSON(struct {
			core.Plan
			Builds []string `json:"builds"`
			Keep   bool     `json:"keep"`
		}{plan, distros, o.Keep})
	}
	if len(distros) > 0 {
		fmt.Fprintf(a.stdout, "Would build for %s\n", strings.Join(distros, " and "))
	}
	a.printPlan(plan)
	return nil
}

func (a *app) runReports() error {
	runs, err := a.core.Runs()
	if err != nil {
		return err
	}
	if a.json {
		return a.printJSON(map[string]any{"runs": runs})
	}
	if len(runs) == 0 {
		fmt.Fprintln(a.stdout, "No runs found")
		return nil
	}
	table := tabwriter.NewWriter(a.stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(table, "STARTED\tNAME\tRESULT\tPASSED\tFAILED\tSKIPPED\tREPORT")
	for _, run := range runs {
		counts := "-\t-\t-"
		if run.Tests != nil {
			counts = fmt.Sprintf("%d\t%d\t%d", run.Tests.Passed, run.Tests.Failed, run.Tests.Skipped)
		}
		fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%s\n", run.Started.Local().Format(time.DateTime), run.Name, run.Result, counts, run.Dir)
	}
	return table.Flush()
}
