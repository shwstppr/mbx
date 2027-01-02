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
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/shapeblue/mbx/internal/core"
	"github.com/shapeblue/mbx/internal/errkind"
	"github.com/shapeblue/mbx/internal/history"
	"github.com/shapeblue/mbx/internal/jobs"
	"github.com/shapeblue/mbx/internal/state"
)

const expireUsage = `Usage: mbx expire <environment> <time>

Sets how long an environment is kept, from now: 90m, 8h, 3d or never. After that,
'mbx cleanup' destroys it. 'mbx deploy' and 'mbx dev' have --expires for it.
`

const cleanupUsage = `Usage: mbx cleanup [--dry-run]

Destroys the environments that have expired, but none that a command of mbx uses now.

Options:
  --dry-run  only show them
`

const historyUsage = `Usage: mbx history [options]

Shows which commands changed something, who ran them, and how they ended.

Options:
  --env <environment>  only for this one
  --owner <name>       only of this user or agent, such as agent/claude
  --last <number>      how many to show, or 0 for all (default: 20)
`

func (a *app) expire(_ context.Context, args []string) error {
	name, text := "", ""
	err := parseMixed(flag.NewFlagSet("expire", flag.ContinueOnError), args, &name, &text)
	if errors.Is(err, flag.ErrHelp) {
		fmt.Fprint(a.stdout, expireUsage)
		return nil
	}
	if err == nil && text == "" {
		err = errkind.ErrUsage
	}
	if err != nil {
		return fmt.Errorf("%w, see 'mbx expire --help'", err)
	}
	lifetime, err := core.ParseLifetime(text)
	if err != nil {
		return err
	}
	a.env = name
	env, err := a.core.Expire(name, lifetime)
	if err != nil {
		return err
	}
	if a.json {
		return a.printJSON(env)
	}
	fmt.Fprintf(a.stdout, "%s %s\n", name, expiryText(env))
	return nil
}

func expiryText(env state.Env) string {
	switch {
	case env.Expires == nil:
		return "does not expire"
	case env.Expires.Before(time.Now()):
		return "has expired, 'mbx cleanup' destroys it"
	}
	return "expires at " + env.Expires.Local().Format("2006-01-02 15:04")
}

func (a *app) cleanup(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("cleanup", flag.ContinueOnError)
	dryRun := flags.Bool("dry-run", false, "")
	err := parseMixed(flags, args)
	if errors.Is(err, flag.ErrHelp) {
		fmt.Fprint(a.stdout, cleanupUsage)
		return nil
	}
	if err != nil {
		return fmt.Errorf("%w, see 'mbx cleanup --help'", err)
	}
	cleaned, err := a.core.Cleanup(ctx, *dryRun)
	if err != nil {
		return err
	}
	if a.json {
		return a.printJSON(struct {
			core.Cleaned
			DryRun bool `json:"dry_run"`
		}{cleaned, *dryRun})
	}
	action := "Destroyed"
	if *dryRun {
		action = "Would destroy"
	}
	for _, name := range cleaned.Destroyed {
		fmt.Fprintln(a.stdout, action, name)
	}
	for _, name := range cleaned.InUse {
		fmt.Fprintln(a.stdout, "In use, so kept:", name)
	}
	if len(cleaned.Destroyed)+len(cleaned.InUse) == 0 {
		fmt.Fprintln(a.stdout, "No environment has expired")
	}
	return nil
}

func (a *app) history(_ context.Context, args []string) error {
	flags := flag.NewFlagSet("history", flag.ContinueOnError)
	env := flags.String("env", "", "")
	owner := flags.String("owner", "", "")
	last := flags.Int("last", 20, "")
	err := parseMixed(flags, args)
	if errors.Is(err, flag.ErrHelp) {
		fmt.Fprint(a.stdout, historyUsage)
		return nil
	}
	if err == nil && *last < 0 {
		err = errkind.ErrUsage
	}
	if err != nil {
		return fmt.Errorf("%w, see 'mbx history --help'", err)
	}
	actions, err := a.log().Read(*last, func(action history.Action) bool {
		return (*owner == "" || action.Owner == *owner) &&
			(*env == "" || action.Env == *env || slices.Contains(action.Command, *env))
	})
	if err != nil {
		return err
	}
	if a.json {
		return a.printJSON(map[string]any{"actions": actions})
	}
	table := tabwriter.NewWriter(a.stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(table, "STARTED\tTIME\tOWNER\tRESULT\tCOMMAND")
	for _, action := range actions {
		took, result := "-", "-" // running, or killed
		if action.Ended != nil && action.ExitCode != nil {
			took, result = action.Ended.Sub(action.Time).String(), "ok"
			if *action.ExitCode != exitOK {
				result = fmt.Sprintf("failed (%d)", *action.ExitCode)
			}
		}
		fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%s\n", action.Time.Local().Format(time.DateTime), took, orDash(action.Owner), result, strings.Join(action.Command, " "))
	}
	return table.Flush()
}

func orDash(text string) string {
	if text == "" {
		return "-"
	}
	return text
}

func (a *app) log() history.Log {
	return history.Log{Path: filepath.Join(a.cfg.JobsDir, "history.jsonl")}
}

// changing are the commands that go into the history.
var changing = []string{"init", "package", "deploy", "launch", "test", "run", "dev", "agentscp", "upgrade", "ssh",
	"start", "stop", "destroy", "expire", "cleanup"}

// changes returns whether a command can change something.
func changes(args []string) bool {
	for _, arg := range args {
		if slices.Contains([]string{"-h", "--help", "--dry-run", "--check", "--reports"}, arg) && args[0] != "ssh" {
			return false
		}
	}
	command, sub := args[0], ""
	if len(args) > 1 {
		sub = args[1]
	}
	switch command {
	case "ip":
		return sub == "reserve" || sub == "release"
	case "network":
		return sub == "set"
	case "approve":
		return sub != ""
	case "job":
		return sub == "cancel"
	}
	// What is not a command of mbx is an extension
	if _, ported := commands[command]; !ported && !slices.Contains(legacyCommands, command) {
		return slices.Contains([]string{"create", "connect", "attach", "remove", "start", "stop"}, sub)
	}
	return slices.Contains(changing, command)
}

// startAction adds a command to the history. A problem with that is no reason to stop.
func (a *app) startAction(args []string) {
	if !changes(args) {
		return
	}
	command := jobs.Redact(args)
	if args[0] == "ssh" && len(args) > 2 {
		command = args[:2] // what runs on the VM can have a password
	}
	action, err := a.log().Start(a.owner, command)
	if err != nil {
		fmt.Fprintln(a.stderr, "Warning: could not write the history:", err)
		return
	}
	a.action = &action
}

func (a *app) endAction(code int, err error) {
	if a.action == nil {
		return
	}
	if err := a.log().End(*a.action, a.env, code, err); err != nil {
		fmt.Fprintln(a.stderr, "Warning: could not write the history:", err)
	}
}
