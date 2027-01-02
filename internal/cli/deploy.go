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
	"github.com/shapeblue/mbx/internal/guest"
)

const defaultTemplate = "mbxt-kvm-el8"

const deployUsage = `Usage: mbx deploy [<name> [<mgmt server template> [<host template> [<repo>]]]] [options]

Creates a QA environment.

Types:
  standard    a management server and one or two hosts
  all-in-one  management server, database, storage and KVM host in one VM

Options:
  --type <type>               standard (default), all-in-one, or simulator, which is a
                              container with hosts that do not exist. It needs --build of
                              'mbx package --distro simulator'
  --zone <name>               zone of a simulator, from setup/dev of CloudStack
                              (default: advdualzone)
  --repo <url or dir>         packages: a repo URL or the directory of a local build
                              (default: CloudStack 4.22 of packages.shapeblue.com)
  --host-repo <url or dir>    packages of the hosts, when those have another OS than the
                              management server. A build with both needs only --build
  --build <tag>               packages that 'mbx package' built of this branch, tag, SHA
                              or PR number
  --hostcount <1 or 2>        number of hosts of a standard environment (default: 2)
  --mgmt-count <1 to 3>       number of management servers of a standard environment, which
                              share the database of the first one (default: 1)
  --mgmt-template <template>  (default: ` + defaultTemplate + `)
  --host-template <template>  (default: ` + defaultTemplate + `)
  --storage <server>          primary storage on a server of an extension, such as Ceph, see
                              'mbx ext list' (default: NFS of this machine)
  --storage-size <GB>         how much of that it gets, see 'mbx <extension> help'
  --expires <time>            how long to keep it, such as 8h or 3d, or never. After that
                              'mbx cleanup' destroys it (default: never, and for agents
                              24 hours)
  --dry-run                   only check, and show what would be made

Examples:
  mbx deploy mytest --hostcount 1
  mbx deploy mybox --type all-in-one
  mbx deploy mytest --build 4.22
`

const devUsage = `Usage: mbx dev [<name> [<host template>]] [--expires <time>]

Creates a dev environment with a single host, for a management server run from source.
With --expires, such as 8h or 3d, 'mbx cleanup' destroys it after that time.
`

func (a *app) deploy(ctx context.Context, args []string) error {
	o := core.DeployOptions{}
	flags := flag.NewFlagSet("deploy", flag.ContinueOnError)
	build := ""
	flags.StringVar(&build, "build", "", "")
	flags.StringVar(&o.Repo, "repo", "", "")
	dryRun := flags.Bool("dry-run", false, "")
	flags.StringVar(&o.Zone, "zone", "advdualzone", "")
	flags.StringVar(&o.HostRepo, "host-repo", "", "")
	flags.StringVar(&o.Storage, "storage", "", "")
	flags.IntVar(&o.StorageGB, "storage-size", 0, "")
	flags.IntVar(&o.Servers, "mgmt-count", 1, "")
	flags.IntVar(&o.Hosts, "hostcount", 0, "")
	flags.StringVar((*string)(&o.Type), "type", string(core.Standard), "")
	flags.StringVar(&o.MgmtTemplate, "mgmt-template", defaultTemplate, "")
	flags.StringVar(&o.HostTemplate, "host-template", defaultTemplate, "")
	expires := flags.String("expires", "", "")
	o.Name = "mbx-cs422"
	err := parseMixed(flags, args, &o.Name, &o.MgmtTemplate, &o.HostTemplate, &o.Repo)
	if errors.Is(err, flag.ErrHelp) {
		fmt.Fprint(a.stdout, deployUsage)
		return nil
	}
	if err != nil {
		return fmt.Errorf("%w, see 'mbx deploy --help'", err)
	}
	if err := setLifetime(&o, *expires); err != nil {
		return err
	}
	o.Storage = storageOf(o.Storage)
	switch {
	case build != "" && o.Repo != "":
		return fmt.Errorf("%w: give a repo or --build, not both", errkind.ErrUsage)
	case build != "":
		if o.Repo, err = a.core.FindBuild(build); err != nil {
			return err
		}
	}
	if o.Hosts == 0 {
		o.Hosts = 1
		if o.Type == core.Standard {
			o.Hosts = 2
		}
	}
	if !core.IsKVM(o.HostTemplate) && o.Type == core.Standard {
		if o.Servers != 1 || *dryRun || *expires != "" || o.Storage != "" {
			return fmt.Errorf("%w: only KVM environments can have more management servers, other storage, an expiry or a dry run", errkind.ErrUsage)
		}
		if o.Repo == "" {
			o.Repo = guest.EL.Repo
		}
		return a.legacy(ctx, []string{"deploy", o.Name, o.MgmtTemplate, o.HostTemplate, o.Repo, "--hostcount=" + strconv.Itoa(o.Hosts)})
	}
	if *dryRun {
		return a.planDeploy(ctx, o)
	}
	return a.runDeploy(ctx, o)
}

// storageOf lets people name the default.
func storageOf(name string) string {
	if name == "nfs" {
		return ""
	}
	return name
}

// setLifetime reads --expires, which can be empty.
func setLifetime(o *core.DeployOptions, expires string) error {
	if expires == "" {
		return nil
	}
	var err error
	o.Lifetime, err = core.ParseLifetime(expires)
	o.Forever = o.Lifetime == 0
	return err
}

func (a *app) planDeploy(ctx context.Context, o core.DeployOptions) error {
	plan, err := a.core.PlanDeploy(ctx, o)
	if err != nil {
		return err
	}
	if a.json {
		return a.printJSON(plan)
	}
	a.printPlan(plan)
	return nil
}

func (a *app) printPlan(plan core.Plan) {
	fmt.Fprintf(a.stdout, "Would make %d VM(s), which can use %d GB of memory:\n", len(plan.VMs), plan.MemoryGB)
	for _, vm := range plan.VMs {
		repo := vm.Repo
		if repo == "" {
			repo = "the ones of the build"
		}
		fmt.Fprintf(a.stdout, "  %s from %s with %d GB, packages: %s\n", vm.Name, vm.Template, vm.MemoryGB, repo)
	}
}

func (a *app) dev(ctx context.Context, args []string) error {
	o := core.DeployOptions{Name: "mbx-dev", Type: core.Dev, HostTemplate: defaultTemplate, Hosts: 1, Servers: 1}
	flags := flag.NewFlagSet("dev", flag.ContinueOnError)
	expires := flags.String("expires", "", "")
	err := parseMixed(flags, args, &o.Name, &o.HostTemplate)
	if errors.Is(err, flag.ErrHelp) {
		fmt.Fprint(a.stdout, devUsage)
		return nil
	}
	if err != nil {
		return fmt.Errorf("%w, see 'mbx dev --help'", err)
	}
	if err := setLifetime(&o, *expires); err != nil {
		return err
	}
	if !core.IsKVM(o.HostTemplate) {
		if *expires != "" {
			return fmt.Errorf("%w: only KVM environments can have an expiry", errkind.ErrUsage)
		}
		return a.legacy(ctx, []string{"dev", o.Name, o.HostTemplate})
	}
	return a.runDeploy(ctx, o)
}

func (a *app) runDeploy(ctx context.Context, o core.DeployOptions) error {
	env, err := a.core.Deploy(ctx, o)
	a.env = env.Name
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
	rest, err := parseRest(flags, args)
	if err != nil {
		return err
	}
	if len(rest) > len(values) {
		return fmt.Errorf("%w: unexpected argument %q", errkind.ErrUsage, rest[len(values)])
	}
	for i, value := range rest {
		*values[i] = value
	}
	return nil
}

// parseRest does the same for any number of positional arguments, and returns them.
func parseRest(flags *flag.FlagSet, args []string) ([]string, error) {
	flags.SetOutput(io.Discard)
	rest := []string{}
	for {
		if err := flags.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil, err
			}
			return nil, fmt.Errorf("%w: %w", errkind.ErrUsage, err)
		}
		if flags.NArg() == 0 {
			return rest, nil
		}
		rest = append(rest, flags.Arg(0))
		args = flags.Args()[1:]
	}
}
