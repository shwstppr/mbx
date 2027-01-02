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
	"os"
	"slices"
	"strings"

	"github.com/shapeblue/mbx/internal/core"
	"github.com/shapeblue/mbx/internal/errkind"
	"github.com/shapeblue/mbx/internal/host"
	"github.com/shapeblue/mbx/internal/infra"
)

const initUsage = `Usage: mbx init [--check | --all | <template>... [--image <file>]]

Checks this machine, makes the network of the VMs, and downloads KVM templates
(default: ` + core.DefaultTemplate + `). It can be run again, and keeps what exists.

Template ` + core.UbuntuTemplate + ` is made here, from the Ubuntu 24.04 server cloud
image. That takes some minutes.

Options:
  --image <file>  use this cloud image for it, and do not download one
  --check  only check the machine, and change nothing
  --all    download the templates of all hypervisors with the old script, which VMware and
           XenServer/XCP-ng environments need. It makes all templates again, and uses sudo.
`

func (a *app) init(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("init", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	check := flags.Bool("check", false, "")
	all := flags.Bool("all", false, "")
	image := flags.String("image", "", "")
	templates, err := parseRest(flags, args)
	if errors.Is(err, flag.ErrHelp) {
		fmt.Fprint(a.stdout, initUsage)
		return nil
	} else if err != nil {
		return fmt.Errorf("%w, see 'mbx init --help'", err)
	}
	if (*check && *all) || ((*check || *all) && len(templates) > 0) {
		return fmt.Errorf("%w: see 'mbx init --help'", errkind.ErrUsage)
	}
	if *image != "" {
		if !slices.Contains(templates, core.UbuntuTemplate) {
			return fmt.Errorf("%w: --image is only for %s", errkind.ErrUsage, core.UbuntuTemplate)
		}
		if info, err := os.Stat(*image); err != nil || !info.Mode().IsRegular() {
			return fmt.Errorf("%w: image %s", errkind.ErrNotFound, *image)
		}
	}
	if !*check {
		if err := a.core.CheckPerson("mbx init, except with --check"); err != nil {
			return err
		}
	}
	if *all {
		return a.initAll(ctx)
	}
	for _, name := range templates {
		if !core.IsKVM(name) {
			return fmt.Errorf("%w: %s is no KVM template of EL8 or newer, use 'mbx init --all' for the others", errkind.ErrUsage, name)
		}
	}
	if len(templates) == 0 {
		templates = []string{core.DefaultTemplate}
	}

	results := host.New(a.cfg, infra.Exec{}).Run(ctx)
	if err := ctx.Err(); err != nil {
		return err
	}
	problems := 0
	for _, result := range results {
		if result.Status == host.Problem {
			problems++
		}
	}
	if *check && a.json {
		// The result has all details, so a problem is not an error here
		return a.printJSON(map[string]any{"ready": problems == 0, "checks": results})
	}
	out := a.stdout
	if a.json {
		out = a.stderr
	}
	printChecks(out, results)
	if problems > 0 {
		return fmt.Errorf("%w: this machine has %d problem(s), fix them and run 'mbx init' again", errkind.ErrConflict, problems)
	}
	if *check {
		return nil
	}
	if err := a.core.Init(ctx, templates, *image); err != nil {
		return err
	}
	if a.json {
		return a.printJSON(map[string]any{"ready": true, "checks": results, "templates": templates})
	}
	fmt.Fprintln(a.stdout, "mbx is ready")
	return nil
}

func printChecks(w io.Writer, results []host.Result) {
	for _, result := range results {
		fmt.Fprintf(w, "%-8s %s: %s\n", result.Status, result.Name, result.Detail)
		if result.Status != host.OK && result.Fix != "" {
			fmt.Fprintf(w, "         %s\n", strings.ReplaceAll(result.Fix, "\n", "\n         "))
		}
	}
}

// initAll runs the old script for everything but the reservations.
func (a *app) initAll(ctx context.Context) error {
	out := a.stdout
	if a.json {
		out = a.stderr
	}
	if err := a.runLegacy(ctx, []string{"init"}, out); err != nil {
		return err
	}
	if err := a.core.RestoreReservations(ctx); err != nil {
		return err
	}
	if a.json {
		return a.printJSON(map[string]string{"command": "init", "result": "ok"})
	}
	return nil
}
