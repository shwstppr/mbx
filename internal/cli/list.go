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
	"fmt"
	"strings"
	"text/tabwriter"

	"github.com/shapeblue/mbx/internal/errkind"
)

func (a *app) list(ctx context.Context, args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("%w: list takes no arguments", errkind.ErrUsage)
	}
	listing, err := a.core.List(ctx)
	if err != nil {
		return err
	}
	if a.json {
		return a.printJSON(listing)
	}
	stdout := a.stdout
	if len(listing.Envs) == 0 {
		fmt.Fprint(stdout, "No mbx environments found\n\n")
	}
	for _, env := range listing.Envs {
		fmt.Fprintf(stdout, "Name: %s\n", env.Name)
		if env.Owner != "" {
			fmt.Fprintf(stdout, "Owner: %s, %s\n", env.Owner, expiryText(env.Env))
		}
		if env.Storage != "" {
			fmt.Fprintf(stdout, "Storage: %s\n", env.Storage)
		}
		table := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
		for _, vm := range env.VMs {
			row := strings.Join([]string{vm.Name, vm.State, vm.IP, vm.URL}, "\t")
			fmt.Fprintln(table, strings.TrimRight(row, "\t"))
		}
		if err := table.Flush(); err != nil {
			return err
		}
		fmt.Fprintln(stdout)
	}
	fmt.Fprintln(stdout, "Following mbx templates are available:")
	for _, name := range listing.Templates {
		fmt.Fprintln(stdout, name)
	}
	return nil
}
