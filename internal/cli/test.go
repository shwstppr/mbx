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
	"time"

	"github.com/shapeblue/mbx/internal/core"
	"github.com/shapeblue/mbx/internal/errkind"
)

const testUsage = `Usage: mbx test <environment> <test>... [options]
       mbx test <environment> --all [options]
       mbx test <environment> --reports

Runs Marvin tests on a launched environment, one file after the other. A test is a file
of test/integration in CloudStack without .py, such as component/test_regions. Those
without a directory are smoke tests. Reports and logs are kept in the directory of the
environment. The exit code is 1 when a test fails.

Options:
  --all             all smoke tests, which takes many hours
  --reports         run nothing, and show the results of before
  --tags <tags>     which tests of the files to run (default: advanced)
  --timeout <time>  limit for each file, such as 90m (default: 2h)

Examples:
  mbx test qa1-mytest-1a2b3c4d-kvm test_service_offerings test_vm_life_cycle
  mbx --background test qa1-mytest-1a2b3c4d-kvm --all
`

// errTestsFailed is not printed, as the results tell it.
var errTestsFailed = errors.New("tests failed")

func (a *app) test(ctx context.Context, args []string) error {
	options := core.TestOptions{}
	flags := flag.NewFlagSet("test", flag.ContinueOnError)
	flags.BoolVar(&options.All, "all", false, "")
	reports := flags.Bool("reports", false, "")
	flags.StringVar(&options.Tags, "tags", "advanced", "")
	flags.DurationVar(&options.Limit, "timeout", 2*time.Hour, "")
	rest, err := parseRest(flags, args)
	if errors.Is(err, flag.ErrHelp) {
		fmt.Fprint(a.stdout, testUsage)
		return nil
	}
	if err != nil {
		return fmt.Errorf("%w, see 'mbx test --help'", err)
	}
	if len(rest) == 0 {
		return fmt.Errorf("%w: give an environment, see 'mbx test --help'", errkind.ErrUsage)
	}
	if *reports {
		if len(rest) != 1 || options.All {
			return fmt.Errorf("%w: --reports takes only an environment", errkind.ErrUsage)
		}
		return a.testReports(rest[0])
	}
	if options.Limit < time.Second {
		return fmt.Errorf("%w: --timeout must be at least a second", errkind.ErrUsage)
	}
	options.Tests, a.env = rest[1:], rest[0]
	report, err := a.core.Test(ctx, rest[0], options)
	if err != nil {
		return err
	}
	if a.json {
		err = a.printJSON(report)
	} else {
		fmt.Fprintf(a.stdout, "%d passed, %d failed, %d skipped. Reports are in %s\n", report.Passed, report.Failed, report.Skipped, report.Dir)
		for _, test := range report.Tests {
			if test.Result == core.TestFailed {
				fmt.Fprintf(a.stdout, "  failed: %s %s: %s\n", test.File, test.Name, test.Message)
			}
		}
	}
	if err == nil && report.Failed > 0 {
		return errTestsFailed
	}
	return err
}

func (a *app) testReports(env string) error {
	reports, err := a.core.Reports(env)
	if err != nil {
		return err
	}
	if a.json {
		return a.printJSON(map[string]any{"reports": reports})
	}
	if len(reports) == 0 {
		fmt.Fprintln(a.stdout, "No test reports found")
	}
	for _, report := range reports {
		fmt.Fprintf(a.stdout, "%s  %d passed, %d failed, %d skipped  %s\n", report.Time.Local().Format(time.DateTime), report.Passed, report.Failed, report.Skipped, report.Dir)
	}
	return nil
}
