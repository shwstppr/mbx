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
	"flag"
	"fmt"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/shapeblue/mbx/internal/core"
	"github.com/shapeblue/mbx/internal/errkind"
	"github.com/shapeblue/mbx/internal/ext"
)

const extUsage = `Usage: mbx ext list

Shows the extensions and the storage servers. Extensions let environments have other
primary storage than NFS. Use one as a command, see 'mbx <extension> help', and then
'mbx deploy --storage <server>'.

Extensions are programs in the directory extensions of mbx, and in the one of the
setting extensions_dir (default: ~/.config/mbx/extensions).
`

func (a *app) ext(ctx context.Context, args []string) error {
	if len(args) == 0 || slices.Contains([]string{"help", "-h", "--help"}, args[0]) {
		fmt.Fprint(a.stdout, extUsage)
		return nil
	}
	if len(args) != 1 || args[0] != "list" {
		return fmt.Errorf("%w: see 'mbx ext help'", errkind.ErrUsage)
	}
	listing, err := a.core.ListStorage(ctx)
	if err != nil {
		return err
	}
	if a.json {
		return a.printJSON(listing)
	}
	if len(listing.Extensions) == 0 {
		fmt.Fprintln(a.stdout, "No extensions found")
	}
	for _, e := range listing.Extensions {
		if e.Error != "" {
			fmt.Fprintf(a.stdout, "%s: cannot be used: %s\n", e.Name, e.Error)
			continue
		}
		fmt.Fprintf(a.stdout, "%s: %s\n", e.Name, e.Description)
	}
	if len(listing.Servers) == 0 {
		return nil
	}
	fmt.Fprintln(a.stdout)
	table := tabwriter.NewWriter(a.stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(table, "SERVER\tEXTENSION\tSTATUS\tVM\tADDRESS\tOWNER\tUSED BY")
	for _, s := range listing.Servers {
		vm := "not made by mbx"
		if s.VM != "" {
			vm = s.VM + " (" + s.State + ")"
		}
		users := strings.Join(s.Envs, ", ")
		if len(s.Leftovers) > 0 {
			users += fmt.Sprintf(" (%d to clean up)", len(s.Leftovers))
		}
		row := []string{s.Name, s.Extension, s.Status, vm, s.Address, s.Owner, strings.TrimSpace(users)}
		for i := range row {
			if row[i] == "" {
				row[i] = "-"
			}
		}
		fmt.Fprintln(table, strings.Join(row, "\t"))
	}
	return table.Flush()
}

// extension runs a command of an extension, such as 'mbx ceph create'.
func (a *app) extension(ctx context.Context, name string, args []string) error {
	info, err := a.core.ExtensionInfo(ctx, name)
	if err != nil {
		return err
	}
	command := "help"
	if len(args) > 0 {
		command, args = args[0], args[1:]
	}
	if slices.Contains([]string{"help", "-h", "--help"}, command) || slices.Contains(args, "--help") || slices.Contains(args, "-h") {
		a.extensionHelp(name, info)
		return nil
	}
	errUsage := fmt.Errorf("%w: see 'mbx %s help'", errkind.ErrUsage, name)
	known := []ext.Option{}
	switch {
	case command == "create" && info.Create != nil:
		known = *info.Create
	case command == "connect" && info.Connect != nil:
		known = *info.Connect
	case !slices.Contains([]string{"attach", "remove", "start", "stop"}, command):
		return errUsage
	}
	flags := flag.NewFlagSet(name, flag.ContinueOnError)
	server := flags.String("name", name, "")
	size := 0
	if command == "attach" {
		flags.IntVar(&size, "storage-size", 0, "")
	}
	for _, option := range known {
		if option.Name != "name" {
			flags.String(option.Name, "", "")
		}
	}
	rest, err := parseRest(flags, args)
	if err != nil {
		return fmt.Errorf("%w, see 'mbx %s help'", err, name)
	}
	if (command == "connect" || command == "attach") != (len(rest) == 1) || len(rest) > 1 {
		return errUsage
	}
	options := map[string]string{}
	flags.Visit(func(f *flag.Flag) {
		if f.Name != "name" && f.Name != "storage-size" {
			options[f.Name] = f.Value.String()
		}
	})
	var status core.ServerStatus
	switch command {
	case "create":
		status, err = a.core.CreateServer(ctx, name, *server, options)
	case "connect":
		status, err = a.core.ConnectServer(ctx, name, *server, rest[0], options)
	case "attach":
		a.env = rest[0]
		return a.attach(ctx, name, *server, rest[0], size)
	case "remove":
		err = a.core.RemoveServer(ctx, name, *server)
	case "start":
		err = a.core.StartServer(ctx, name, *server)
	case "stop":
		err = a.core.StopServer(ctx, name, *server)
	}
	if err != nil {
		return err
	}
	made := command == "create" || command == "connect"
	switch {
	case a.json && made:
		return a.printJSON(status)
	case a.json:
		return a.printJSON(map[string]string{"command": name + " " + command, "result": "ok"})
	case made:
		fmt.Fprintf(a.stdout, "Storage server %s is ready at %s. Use it with:\n  mbx deploy --storage %[1]s\n", status.Name, status.Address)
	}
	return nil
}

func (a *app) attach(ctx context.Context, extension, server, env string, size int) error {
	result, err := a.core.AttachStorage(ctx, extension, server, env, size)
	if err != nil {
		return err
	}
	if a.json {
		return a.printJSON(result)
	}
	when := "CloudStack can use it now"
	if !result.Added {
		when = "it is added when the zone is launched"
	}
	fmt.Fprintf(a.stdout, "%s has primary storage %s on %s, %s\n", env, strings.Join(result.Pools, " and "), server, when)
	return nil
}

func (a *app) extensionHelp(name string, info ext.Info) {
	fmt.Fprintf(a.stdout, "Usage: mbx %s <command>\n\n%s: %s\n\nCommands:\n", name, name, info.Description)
	show := func(options []ext.Option) {
		for _, o := range options {
			value, notes := "<value>", ""
			if o.Secret {
				value = "<file>"
			}
			if o.Required {
				notes = " (needed)"
			} else if o.Default != "" {
				notes = " (default: " + o.Default + ")"
			}
			fmt.Fprintf(a.stdout, "      --%s %s  %s%s\n", o.Name, value, o.Description, notes)
		}
	}
	if info.Create != nil {
		fmt.Fprintln(a.stdout, "  create              make a server in a VM, which environments share")
		show(*info.Create)
	}
	if info.Connect != nil {
		fmt.Fprintln(a.stdout, "  connect <address>   use a server that exists")
		show(*info.Connect)
	}
	if info.Size != nil {
		limit := "no limit"
		if info.Size.DefaultGB > 0 {
			limit = fmt.Sprintf("%d GB", info.Size.DefaultGB)
		}
		defer fmt.Fprintf(a.stdout, "--storage-size <GB> of 'mbx deploy' and 'attach' sets %s (default: %s).\n", info.Size.Description, limit)
	}
	fmt.Fprintf(a.stdout, `  attach <environment>
                      add storage on it to an environment that runs, beside what it has
  start               start it if needed, and check that it works
  stop                shut down its VM
  remove              remove its VM, or forget a server that mbx did not make

With --name <name> there can be more than one (default: %s). See them with 'mbx ext list',
and use one with 'mbx deploy --storage <name>'.
`, name)
}
