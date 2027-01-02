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

// Package cli is the command line of mbx.
package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"syscall"

	"github.com/shapeblue/mbx/internal/config"
	"github.com/shapeblue/mbx/internal/core"
	"github.com/shapeblue/mbx/internal/errkind"
	"github.com/shapeblue/mbx/internal/history"
	"github.com/shapeblue/mbx/internal/infra"
	"github.com/shapeblue/mbx/internal/jobs"
)

// Exit codes. They are in the help, and programs depend on them.
const (
	exitOK          = 0
	exitError       = 1
	exitUsage       = 2
	exitNotFound    = 3
	exitConflict    = 4
	exitDenied      = 5
	exitApproval    = 6
	exitInterrupted = 130
)

// errorKinds gives the exit code and the JSON name of each kind of error.
var errorKinds = []struct {
	err  error
	code int
	name string
}{
	{errkind.ErrUsage, exitUsage, "usage"},
	{errkind.ErrNotFound, exitNotFound, "not_found"},
	{errkind.ErrConflict, exitConflict, "conflict"},
	{errkind.ErrDenied, exitDenied, "denied"},
	{errkind.ErrApproval, exitApproval, "approval_needed"},
	{context.Canceled, exitInterrupted, "interrupted"},
}

const usage = `mbx builds, deploys and tests CloudStack environments.

Usage: mbx [--json] [--background] <command> [arguments]

Commands:
  init       check this machine, and set up its network and VM templates
  package    build packages from a git repo and branch, tag, SHA or PR
  builds     list the packages that were built
  list       list environments and templates
  deploy     create a QA environment: a management server and one or two hosts
  launch     launch the zone of a QA environment
  test       run Marvin tests on a launched environment
  run        do all of it: build, deploy, launch, test, report and destroy
  dev        create a dev environment with a single host
  agentscp   copy KVM agent changes to a dev environment and restart the agent
  upgrade    upgrade the CloudStack packages of a running environment
  ssh        ssh into a VM
  start      start all VMs of an environment
  stop       stop all VMs of an environment
  destroy    destroy an environment
  expire     set how long an environment is kept
  cleanup    destroy the environments that have expired
  ext        list extensions for storage such as Ceph, see 'mbx ext help'
  ip         reserve IP addresses for your own servers, see 'mbx ip help'
  network    show or change the network of the VMs, see 'mbx network help'
  job        list, follow and cancel background jobs, see 'mbx job help'
  approve    see and answer what AI agents ask for
  history    show who changed what with mbx
  help       show this help

Options:
  --json        print the result as one JSON document, and all other output to stderr
  --background  run the command as a background job and print its ID

Exit codes: 0 success, 1 failure, 2 wrong usage, 3 not found, 4 not possible in the
current state, 5 not allowed for an agent, 6 a person must
approve it first, 130 interrupted

Agents must set MBX_AGENT to their name. They can then change only what is their own,
see AGENTS.md.
`

// legacyCommands are not ported to Go yet, so mbx-legacy runs them.
var legacyCommands = []string{"agentscp"}

// commands are the ones in Go.
var commands = map[string]func(a *app, ctx context.Context, args []string) error{
	"init":    (*app).init,
	"list":    (*app).list,
	"deploy":  (*app).deploy,
	"dev":     (*app).dev,
	"launch":  (*app).launch,
	"upgrade": (*app).upgrade,
	"test":    (*app).test,
	"run":     (*app).runCommand,
	"package": (*app).packageCommand,
	"builds":  (*app).builds,
	"start":   (*app).start,
	"stop":    (*app).stop,
	"destroy": (*app).destroy,
	"ssh":     (*app).ssh,
	"ip":      (*app).ip,
	"ext":     (*app).ext,
	"network": (*app).network,
	"job":     (*app).job,
	"expire":  (*app).expire,
	"cleanup": (*app).cleanup,
	"history": (*app).history,
	"approve": (*app).approve,
}

// foregroundCommands make no sense as a background job or with a JSON result.
var foregroundCommands = []string{"ssh", "job", "history", "approve", "help"}

// execLegacy replaces this process with mbx-legacy. It returns only on failure.
var execLegacy = func(root string, args []string) error {
	path := filepath.Join(root, "mbx-legacy")
	return fmt.Errorf("running %s: %w", path, syscall.Exec(path, append([]string{path}, args...), os.Environ()))
}

// app is one call of the command line.
type app struct {
	cfg   *config.Config
	core  *core.Core
	jobs  jobs.Store
	owner string
	json  bool
	// action is in the history, and env is the environment that it is about
	action *history.Action
	env    string
	stdout io.Writer
	stderr io.Writer
}

// Run runs a command and returns the exit code of the program.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	args, asJSON, background := globalOptions(args)
	a := &app{json: asJSON, stdout: stdout, stderr: stderr}
	if len(args) == 0 || slices.Contains([]string{"help", "-h", "--help"}, args[0]) {
		fmt.Fprint(stdout, usage)
		return exitOK
	}
	err := a.run(ctx, args, background)
	code := a.exitCode(err)
	a.endAction(code, err)
	return code
}

func (a *app) run(ctx context.Context, args []string, background bool) error {
	command := args[0]
	legacy := slices.Contains(legacyCommands, command)
	run, ported := commands[command]
	if background && slices.Contains(foregroundCommands, command) {
		return fmt.Errorf("%w: %s cannot run in the background", errkind.ErrUsage, command)
	}

	var err error
	if a.cfg, err = config.Load(); err != nil {
		return err
	}
	if a.owner, err = core.OwnerOf(os.Getenv(core.AgentVariable)); err != nil {
		return err
	}
	a.core = core.New(a.cfg, core.Options{Runner: infra.Exec{}, Progress: a.progress(), Prompts: !a.json, Owner: a.owner, Command: jobs.Redact(args)})
	a.jobs = jobs.Store{Dir: a.cfg.JobsDir}
	if !legacy && !ported && !a.core.HasExtension(command) {
		return fmt.Errorf("%w: unknown command %q, run 'mbx help' to see the commands", errkind.ErrUsage, command)
	}
	if background {
		return a.startJob(args)
	}
	a.startAction(args)
	switch {
	case ported:
		return run(a, ctx, args[1:])
	case legacy:
		return a.legacy(ctx, args)
	default:
		return a.extension(ctx, command, args[1:])
	}
}

// progress is where messages go that are not the result.
func (a *app) progress() io.Writer {
	if a.json {
		return a.stderr
	}
	return a.stdout
}

// globalOptions takes the options that work with every command out of args. What
// follows "--" is left alone, and the arguments of ssh, as they are for the VM.
func globalOptions(args []string) (rest []string, asJSON, background bool) {
	for i, arg := range args {
		if arg == "--" || (arg == "ssh" && len(rest) == 0) {
			return append(rest, args[i:]...), asJSON, background
		}
		switch arg {
		case "--json":
			asJSON = true
		case "--background":
			background = true
		default:
			rest = append(rest, arg)
		}
	}
	return rest, asJSON, background
}

func (a *app) legacy(ctx context.Context, args []string) error {
	if err := a.hasLegacy(); err != nil {
		return err
	}
	if a.json {
		return a.legacyJSON(ctx, args)
	}
	return execLegacy(a.cfg.Root, args)
}

// legacyJSON runs mbx-legacy with its output on stderr, as stdout is for the result.
func (a *app) legacyJSON(ctx context.Context, args []string) error {
	if slices.Contains(foregroundCommands, args[0]) {
		return fmt.Errorf("%w: %s has no JSON output", errkind.ErrUsage, args[0])
	}
	if err := a.runLegacy(ctx, args, a.stderr); err != nil {
		return err
	}
	return a.printJSON(map[string]string{"command": args[0], "result": "ok"})
}

// hasLegacy returns an error when mbx-legacy is missing, as the package does not have it.
func (a *app) hasLegacy() error {
	// It knows nothing about owners
	if err := a.core.CheckPerson("what still needs the old script"); err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(a.cfg.Root, "mbx-legacy")); err != nil {
		return fmt.Errorf("%w: this still needs the old script, which the package does not have; use a git checkout of mbx for it", errkind.ErrUsage)
	}
	return nil
}

// runLegacy runs mbx-legacy and waits for it.
func (a *app) runLegacy(ctx context.Context, args []string, stdout io.Writer) error {
	if err := a.hasLegacy(); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, filepath.Join(a.cfg.Root, "mbx-legacy"), args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, stdout, a.stderr
	// Let it clean up, and wait for that
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("%s failed: %w", args[0], err)
	}
	return nil
}

// jsonFormat is in every JSON result. It changes only when a program that reads the
// results could break, not when something is added.
const jsonFormat = 1

// printJSON prints an object, with the format number as its first value.
func (a *app) printJSON(value any) error {
	data := new(bytes.Buffer)
	encoder := json.NewEncoder(data)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return err
	}
	rest := bytes.TrimSpace(data.Bytes())
	if len(rest) < 2 || rest[0] != '{' {
		return fmt.Errorf("the result is no JSON object: %.20s", rest)
	}
	document := fmt.Appendf(nil, `{"format": %d`, jsonFormat)
	if len(rest) > 2 {
		document = append(document, ',')
	}
	indented := new(bytes.Buffer)
	if err := json.Indent(indented, append(document, rest[1:]...), "", "  "); err != nil {
		return err
	}
	indented.WriteByte('\n')
	_, err := indented.WriteTo(a.stdout)
	return err
}

// exitCode reports an error and returns the exit code for it.
func (a *app) exitCode(err error) int {
	if err == nil {
		return exitOK
	}
	if errors.Is(err, errTestsFailed) {
		return exitError
	}
	code, name := exitError, "failed"
	for _, kind := range errorKinds {
		if errors.Is(err, kind.err) {
			code, name = kind.code, kind.name
			break
		}
	}
	step, fix := errkind.Details(err)
	if a.json {
		failure := map[string]string{"kind": name, "message": err.Error()}
		if step != "" {
			failure["step"] = step
		}
		if fix != "" {
			failure["fix"] = fix
		}
		a.printJSON(map[string]any{"error": failure})
		return code
	}
	fmt.Fprintln(a.stderr, "mbx:", err)
	if step != "" {
		fmt.Fprintln(a.stderr, "Failed step:", step)
	}
	if fix != "" {
		fmt.Fprintln(a.stderr, "To fix it:", fix)
	}
	return code
}
