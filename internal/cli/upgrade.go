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

	"github.com/shapeblue/mbx/internal/core"
	"github.com/shapeblue/mbx/internal/errkind"
)

const upgradeUsage = `Usage: mbx upgrade <environment or mgmt server> <repo> [options]
       mbx upgrade <environment or mgmt server> --build <tag> [options]
       mbx upgrade <environment or mgmt server> --rollback

Upgrades the CloudStack packages of a running management server and its KVM hosts.
Guest VMs keep running. The management server can be given by VM name or IP address,
also when mbx did not make it.

The repo is a URL or the directory of a local build. It can have the packages
itself, or in a directory for the OS, such as el8.

Options:
  --build <tag>      use what 'mbx package' built of this branch, tag, SHA or PR number
  --hosts <ip1,ip2>  upgrade these KVM hosts, not the ones of the environment and
                     the CloudStack database
  --skip-hosts       upgrade only the management server
  --dry-run          only check, and show what would be upgraded
  --rollback         go back to the packages, settings and databases of before the
                     last upgrade. What changed in CloudStack since then is lost

Examples:
  mbx upgrade qa1-mytest-2fcd26d4-kvm /export/testing/builds/4.22
  mbx upgrade 172.20.1.10 http://192.168.1.50/builds/4.22/el8/
`

func (a *app) upgrade(ctx context.Context, args []string) error {
	o := core.UpgradeOptions{}
	hosts, build, rollback := "", "", false
	flags := flag.NewFlagSet("upgrade", flag.ContinueOnError)
	flags.StringVar(&build, "build", "", "")
	flags.StringVar(&hosts, "hosts", "", "")
	flags.BoolVar(&o.SkipHosts, "skip-hosts", false, "")
	flags.BoolVar(&o.DryRun, "dry-run", false, "")
	flags.BoolVar(&rollback, "rollback", false, "")
	err := parseMixed(flags, args, &o.Target, &o.Repo)
	if errors.Is(err, flag.ErrHelp) {
		fmt.Fprint(a.stdout, upgradeUsage)
		return nil
	}
	if err == nil {
		o.Hosts = strings.FieldsFunc(hosts, func(r rune) bool { return r == ',' || r == ' ' })
		switch {
		case o.Target == "":
			err = fmt.Errorf("%w: no environment given", errkind.ErrUsage)
		case rollback && (o.Repo != "" || build != "" || hosts != "" || o.SkipHosts || o.DryRun):
			err = fmt.Errorf("%w: --rollback takes no repo or other options", errkind.ErrUsage)
		case build != "" && o.Repo != "":
			err = fmt.Errorf("%w: give a repo or --build, not both", errkind.ErrUsage)
		case !rollback && o.Repo == "" && build == "":
			err = fmt.Errorf("%w: no repo given", errkind.ErrUsage)
		case o.SkipHosts && hosts != "":
			err = fmt.Errorf("%w: --hosts and --skip-hosts cannot be used together", errkind.ErrUsage)
		}
	}
	if err != nil {
		return fmt.Errorf("%w, see 'mbx upgrade --help'", err)
	}
	if build != "" {
		if o.Repo, err = a.core.FindBuild(build); err != nil {
			return err
		}
	}
	var result core.UpgradeResult
	if rollback {
		result, err = a.core.Rollback(ctx, o.Target)
	} else {
		result, err = a.core.Upgrade(ctx, o)
	}
	a.env = result.Env
	if err != nil {
		return err
	}
	if a.json {
		return a.printJSON(result)
	}
	action := "Upgraded"
	if rollback {
		action = "Rolled back"
	} else if o.DryRun {
		action = "Would upgrade"
	}
	fmt.Fprintf(a.stdout, "%s %s from %s to %s: http://%s:8080/client\n", action, o.Target, result.From, result.To, result.Server)
	for _, warning := range result.Warnings {
		fmt.Fprintln(a.stdout, "Warning:", warning)
	}
	return nil
}
