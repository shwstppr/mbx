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
	"io"
	"strconv"

	"github.com/shapeblue/mbx/internal/core"
	"github.com/shapeblue/mbx/internal/errkind"
)

const defaultTemplate = "mbxt-kvm-el8"

const deployUsage = `Usage: mbx deploy [<name> [<mgmt server template> [<host template> [<repo>]]]] [options]

Creates a QA environment.

Types:
  standard    a management server and one or two hosts
  all-in-one  management server, database, storage and KVM host in one VM

Options:
  --type <type>               standard (default) or all-in-one
  --repo <url or dir>         packages: a repo URL or the directory of a local build
                              (default: ` + defaultRepo + `)
  --hostcount <1 or 2>        number of hosts of a standard environment (default: 2)
  --mgmt-template <template>  (default: ` + defaultTemplate + `)
  --host-template <template>  (default: ` + defaultTemplate + `)

Examples:
  mbx deploy mytest --hostcount 1
  mbx deploy mybox --type all-in-one
  mbx deploy mytest --repo /export/testing/builds/4.22
`

const defaultRepo = "http://packages.shapeblue.com/cloudstack/upstream/el8/4.22"

const devUsage = `Usage: mbx dev [<name> [<host template>]]

Creates a dev environment with a single host, for a management server run from source.
`

func (a *app) deploy(ctx context.Context, args []string) error {
	o := core.DeployOptions{}
	flags := flag.NewFlagSet("deploy", flag.ContinueOnError)
	flags.StringVar(&o.Repo, "repo", defaultRepo, "")
	flags.IntVar(&o.Hosts, "hostcount", 0, "")
	flags.StringVar((*string)(&o.Type), "type", string(core.Standard), "")
	flags.StringVar(&o.MgmtTemplate, "mgmt-template", defaultTemplate, "")
	flags.StringVar(&o.HostTemplate, "host-template", defaultTemplate, "")
	o.Name = "mbx-cs422"
	err := parseMixed(flags, args, &o.Name, &o.MgmtTemplate, &o.HostTemplate, &o.Repo)
	if errors.Is(err, flag.ErrHelp) {
		fmt.Fprint(a.stdout, deployUsage)
		return nil
	}
	if err != nil {
		return fmt.Errorf("%w, see 'mbx deploy --help'", err)
	}
	if o.Hosts == 0 {
		o.Hosts = 1
		if o.Type == core.Standard {
			o.Hosts = 2
		}
	}
	if !core.IsKVM(o.HostTemplate) && o.Type == core.Standard {
		return a.legacy(ctx, []string{"deploy", o.Name, o.MgmtTemplate, o.HostTemplate, o.Repo, "--hostcount=" + strconv.Itoa(o.Hosts)})
	}
	return a.runDeploy(ctx, o)
}

func (a *app) dev(ctx context.Context, args []string) error {
	o := core.DeployOptions{Name: "mbx-dev", Type: core.Dev, HostTemplate: defaultTemplate, Hosts: 1}
	err := parseMixed(flag.NewFlagSet("dev", flag.ContinueOnError), args, &o.Name, &o.HostTemplate)
	if errors.Is(err, flag.ErrHelp) {
		fmt.Fprint(a.stdout, devUsage)
		return nil
	}
	if err != nil {
		return fmt.Errorf("%w, see 'mbx dev --help'", err)
	}
	if !core.IsKVM(o.HostTemplate) {
		return a.legacy(ctx, []string{"dev", o.Name, o.HostTemplate})
	}
	return a.runDeploy(ctx, o)
}

func (a *app) runDeploy(ctx context.Context, o core.DeployOptions) error {
	env, err := a.core.Deploy(ctx, o)
	if err != nil {
		return err
	}
	if a.json {
		return a.printJSON(env)
	}
	if o.Type == core.Dev {
		fmt.Fprintf(a.stdout, "Deployed %s. Start the management server from source, then launch the zone with:\n"+
			"  python3 tools/marvin/marvin/deployDataCenter.py -i %s\n", env.Name, a.core.EnvFile(env.Name, "marvin.cfg"))
		return nil
	}
	fmt.Fprintf(a.stdout, "Deployed %s, launch its zone with:\n  mbx launch %s\n", env.Name, env.Name)
	return nil
}

// parseMixed reads flags that can be before, between and after positional arguments,
// which go to values in their order.
func parseMixed(flags *flag.FlagSet, args []string, values ...*string) error {
	flags.SetOutput(io.Discard)
	for {
		if err := flags.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return err
			}
			return fmt.Errorf("%w: %w", errkind.ErrUsage, err)
		}
		if flags.NArg() == 0 {
			return nil
		}
		if len(values) == 0 {
			return fmt.Errorf("%w: unexpected argument %q", errkind.ErrUsage, flags.Arg(0))
		}
		*values[0], values = flags.Arg(0), values[1:]
		args = flags.Args()[1:]
	}
}
