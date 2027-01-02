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
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/shapeblue/mbx/internal/errkind"
	"github.com/shapeblue/mbx/internal/jobs"
)

const jobUsage = `Usage: mbx job <command>

Commands:
  list                show all jobs
  status <id>         show one job
  logs <id>           print the log of a job
    -f, --follow        until the job ends
    --tail <lines>      only the last lines
  wait <id>           wait for a job, and fail if it did not succeed
    --timeout <time>    at most this long, such as 90s or 20m. The job goes on, and
                        the exit code is 4
  cancel <id>         stop a job and wait until it has cleaned up

The state of a job is running, succeeded, failed, cancelled, or lost when it was
stopped from outside, such as by a reboot.
`

// superviseCommand is how mbx calls itself to run a job. It is not for users.
const superviseCommand = "supervise"

func (a *app) startJob(args []string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	// The job's own process must find the same installation
	if err := os.Setenv("MBX_ROOT", a.cfg.Root); err != nil {
		return err
	}
	job, err := a.jobs.Start(a.owner, args, []string{self, "job", superviseCommand})
	if err != nil {
		return err
	}
	if a.json {
		return a.printJSON(job)
	}
	fmt.Fprintln(a.stdout, job.ID)
	fmt.Fprintf(a.stderr, "Started in the background, follow it with: mbx job logs %s -f\n", job.ID)
	return nil
}

func (a *app) job(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprint(a.stdout, jobUsage)
		return nil
	}
	command, args := args[0], args[1:]
	if command == "list" && len(args) == 0 {
		return a.jobList()
	}
	id, follow, tail, timeout := "", false, -1, time.Duration(0)
	flags := flag.NewFlagSet("job", flag.ContinueOnError)
	switch command {
	case "logs":
		flags.BoolVar(&follow, "f", false, "")
		flags.BoolVar(&follow, "follow", false, "")
		flags.IntVar(&tail, "tail", -1, "")
	case "wait":
		flags.DurationVar(&timeout, "timeout", 0, "")
	}
	if err := parseMixed(flags, args, &id); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(a.stdout, jobUsage)
			return nil
		}
		return fmt.Errorf("%w, see 'mbx job help'", err)
	}
	if id == "" || timeout < 0 {
		return fmt.Errorf("%w: see 'mbx job help'", errkind.ErrUsage)
	}
	switch command {
	case "status":
		job, err := a.jobs.Get(id)
		if err != nil {
			return err
		}
		return a.printJob(job)
	case "logs":
		if a.json {
			return fmt.Errorf("%w: job logs has no JSON output", errkind.ErrUsage)
		}
		return a.jobs.Logs(ctx, id, follow, tail, a.stdout)
	case "wait":
		waiting, cancel := ctx, context.CancelFunc(func() {})
		if timeout > 0 {
			waiting, cancel = context.WithTimeout(ctx, timeout)
		}
		defer cancel()
		job, err := a.jobs.Wait(waiting, id)
		if errors.Is(err, context.DeadlineExceeded) {
			return fmt.Errorf("%w: job %s is still running after %v", errkind.ErrConflict, id, timeout)
		}
		if err != nil {
			return err
		}
		if job.State != jobs.Succeeded {
			return fmt.Errorf("job %s has %s, see its log in %s", id, job.State, job.Log)
		}
		return a.printJob(job)
	case "cancel":
		job, err := a.jobs.Get(id)
		if err != nil {
			return err
		}
		if err := a.core.CheckOwner("job "+id, job.Owner); err != nil {
			return err
		}
		if _, err := a.jobs.Cancel(id); err != nil {
			return err
		}
		job, err = a.jobs.Wait(ctx, id)
		if err != nil {
			return err
		}
		return a.printJob(job)
	case superviseCommand:
		self, err := os.Executable()
		if err != nil {
			return err
		}
		return a.jobs.Supervise(id, self)
	}
	return fmt.Errorf("%w: unknown job command %q, see 'mbx job help'", errkind.ErrUsage, command)
}

func (a *app) jobList() error {
	list, err := a.jobs.List()
	if err != nil {
		return err
	}
	if a.json {
		return a.printJSON(map[string]any{"jobs": list})
	}
	if len(list) == 0 {
		fmt.Fprintln(a.stdout, "No jobs found")
		return nil
	}
	table := tabwriter.NewWriter(a.stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(table, "ID\tSTATE\tTIME\tOWNER\tCOMMAND")
	for _, job := range list {
		fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%s\n", job.ID, job.State, duration(job), orDash(job.Owner), strings.Join(job.Command, " "))
	}
	return table.Flush()
}

func (a *app) printJob(job jobs.Job) error {
	if a.json {
		return a.printJSON(job)
	}
	table := tabwriter.NewWriter(a.stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintf(table, "ID:\t%s\nCommand:\t%s\nState:\t%s\n", job.ID, strings.Join(job.Command, " "), job.State)
	if job.ExitCode != nil {
		fmt.Fprintf(table, "Exit code:\t%d\n", *job.ExitCode)
	}
	fmt.Fprintf(table, "Started:\t%s\n", job.Started.Local().Format(time.DateTime))
	if d := duration(job); d != "" {
		fmt.Fprintf(table, "Time:\t%s\n", d)
	}
	fmt.Fprintf(table, "Log:\t%s\n", job.Log)
	return table.Flush()
}

// duration is empty for lost jobs, as nobody knows when those ended.
func duration(job jobs.Job) string {
	switch {
	case job.Finished != nil:
		return job.Finished.Sub(job.Started).String()
	case job.State == jobs.Running:
		return time.Since(job.Started).Truncate(time.Second).String()
	}
	return ""
}
