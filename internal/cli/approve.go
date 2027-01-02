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
	"syscall"
	"text/tabwriter"
	"time"
	"unsafe"

	"github.com/shapeblue/mbx/internal/core"
	"github.com/shapeblue/mbx/internal/errkind"
	"github.com/shapeblue/mbx/internal/state"
)

const approveUsage = `Usage: mbx approve [<request> [--for <time> | --deny]]

Shows what AI agents want to do with the environments of people, or answers a request.
Agents ask when agent_access in the config file is "ask". With "deny", the default, they
can do nothing there, and with "allow" they ask only to destroy one or change its expiry.

An approval is for that one command, once. Answers need a terminal.

Options:
  --for <time>  approve all changes of this agent to this environment for so long, such
                as 2h, but not to destroy it
  --deny        refuse it
`

// onTerminal returns whether a person can be at the other end. Agents mostly have none.
var onTerminal = func() bool {
	var settings [256]byte // larger than what the kernel writes
	_, _, err := syscall.Syscall(syscall.SYS_IOCTL, os.Stdin.Fd(), syscall.TCGETS, uintptr(unsafe.Pointer(&settings)))
	return err == 0
}

func (a *app) approve(_ context.Context, args []string) error {
	flags := flag.NewFlagSet("approve", flag.ContinueOnError)
	id, lifetime := "", time.Duration(0)
	text := flags.String("for", "", "")
	deny := flags.Bool("deny", false, "")
	err := parseMixed(flags, args, &id)
	if errors.Is(err, flag.ErrHelp) {
		fmt.Fprint(a.stdout, approveUsage)
		return nil
	}
	if err == nil && *text != "" {
		if lifetime, err = core.ParseLifetime(*text); err == nil && lifetime == 0 {
			err = fmt.Errorf("%w: --for needs a limit", errkind.ErrUsage)
		}
	}
	if err == nil && ((id == "" && (*deny || *text != "")) || (*deny && *text != "")) {
		err = errkind.ErrUsage
	}
	if err != nil {
		return fmt.Errorf("%w, see 'mbx approve --help'", err)
	}
	if id == "" {
		return a.requests()
	}
	if err := a.core.CheckPerson("mbx approve"); err != nil {
		return err
	}
	if !onTerminal() {
		return errkind.WithFix(fmt.Errorf("%w: only a person in a terminal can answer a request", errkind.ErrDenied), "run it in a terminal yourself")
	}
	request, err := a.core.Answer(id, !*deny, lifetime)
	if err != nil {
		return err
	}
	a.env = request.Env
	if a.json {
		return a.printJSON(request)
	}
	switch {
	case *deny:
		fmt.Fprintf(a.stdout, "Denied for %s: %s\n", request.Agent, core.CommandLine(request.Command))
	case request.Until != nil:
		fmt.Fprintf(a.stdout, "%s can change %s until %s\n", request.Agent, request.Env, request.Until.Local().Format("2006-01-02 15:04"))
	default:
		fmt.Fprintf(a.stdout, "Approved once for %s: %s\n", request.Agent, core.CommandLine(request.Command))
	}
	return nil
}

func (a *app) requests() error {
	requests, err := a.core.Requests()
	if err != nil {
		return err
	}
	if a.json {
		return a.printJSON(map[string]any{"requests": requests})
	}
	if len(requests) == 0 {
		fmt.Fprintln(a.stdout, "No requests found")
		return nil
	}
	table := tabwriter.NewWriter(a.stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(table, "ID\tSTATE\tAGENT\tENVIRONMENT\tCOMMAND")
	for _, r := range requests {
		what := core.CommandLine(r.Command)
		if r.Until != nil {
			what = "all changes until " + r.Until.Local().Format("2006-01-02 15:04")
		}
		fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%s\n", r.ID, r.State, r.Agent, r.Env, what)
	}
	if err := table.Flush(); err != nil {
		return err
	}
	for _, r := range requests {
		if r.State == state.Pending {
			fmt.Fprintln(a.stdout, "\nAnswer with: mbx approve <ID> [--for 2h | --deny]")
			break
		}
	}
	return nil
}
