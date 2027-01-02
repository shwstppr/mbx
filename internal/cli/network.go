// Licensed to the Apache Software Foundation (ASF) under one
// or more contributor license agreements.  See the NOTICE file
// distributed with this work for additional information
// regarding copyright ownership.  The ASF licenses this file
// to you under the Apache License, Version 2.0 (the
// "License"); you may not use this file except in compliance
// with the License.  You may obtain a copy of the License at
//
//	http://www.apache.org/licenses/LICENSE-2.0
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
	"io"

	"github.com/shapeblue/mbx/internal/core"
	"github.com/shapeblue/mbx/internal/errkind"
)

const networkUsage = `Usage: mbx network [set <cidr> [--dry-run]]

Shows the network of the VMs, or gives it another range, such as 172.30.0.0/16. Use that
when a VPN or something else on this machine needs the current range.

All VMs on the network must be stopped first. Environments are kept, but they only work on
the network that they were made on, so 'mbx start' refuses them until it is set back.
Reserved IP addresses move along and keep their last numbers.

Options:
  --dry-run  only check, and show what would change
`

func (a *app) network(ctx context.Context, args []string) error {
	errUsage := fmt.Errorf("%w: see 'mbx network help'", errkind.ErrUsage)
	if len(args) == 0 {
		return a.showNetwork(ctx)
	}
	switch args[0] {
	case "help", "-h", "--help":
		fmt.Fprint(a.stdout, networkUsage)
		return nil
	case "set":
	default:
		return errUsage
	}
	flags := flag.NewFlagSet("network set", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	dryRun := flags.Bool("dry-run", false, "")
	rest, err := parseRest(flags, args[1:])
	if errors.Is(err, flag.ErrHelp) {
		fmt.Fprint(a.stdout, networkUsage)
		return nil
	} else if err != nil || len(rest) != 1 {
		return errUsage
	}
	if !*dryRun {
		if err := a.core.CheckPerson("mbx network set"); err != nil {
			return err
		}
	}
	change, err := a.core.SetNetwork(ctx, rest[0], *dryRun)
	if err != nil {
		return err
	}
	if !*dryRun {
		// For when 'mbx init' has to make the network again
		if err := a.cfg.SaveNetwork(change.New.String()); err != nil {
			change.Warnings = append(change.Warnings, fmt.Sprintf("the network was changed, but not in the config file: %v", err))
		}
	}
	if a.json {
		return a.printJSON(struct {
			core.NetworkChange
			DryRun bool `json:"dry_run"`
		}{change, *dryRun})
	}
	for _, warning := range change.Warnings {
		fmt.Fprintln(a.stdout, "Warning:", warning)
	}
	switch {
	case change.Old == change.New:
		fmt.Fprintf(a.stdout, "The network is %s already\n", change.New)
	case *dryRun:
		fmt.Fprintf(a.stdout, "The network can change from %s to %s\n", change.Old, change.New)
	default:
		fmt.Fprintf(a.stdout, "The network is %s now\n", change.New)
	}
	if change.Old != change.New {
		for _, r := range change.Reservations {
			note := ""
			if r.MAC == "" {
				note = ", set it in the VM"
			}
			fmt.Fprintf(a.stdout, "Reserved address of %s: %s%s\n", r.Name, r.IP, note)
		}
	}
	a.printOtherEnvs(change.OtherEnvs)
	return nil
}

func (a *app) showNetwork(ctx context.Context) error {
	info, err := a.core.Network(ctx)
	if err != nil {
		return err
	}
	if a.json {
		return a.printJSON(info)
	}
	state := "active"
	if !info.Active {
		state = "not active, start it with 'mbx init'"
	}
	fmt.Fprintf(a.stdout, "Network: %s\nGateway: %s, this machine\nBridge:  %s\nState:   %s\n", info.Network, info.Gateway, info.Bridge, state)
	a.printOtherEnvs(info.OtherEnvs)
	return nil
}

func (a *app) printOtherEnvs(envs []core.EnvNetwork) {
	for _, env := range envs {
		fmt.Fprintf(a.stdout, "Environment %s only works on %s\n", env.Env, env.Network)
	}
}
