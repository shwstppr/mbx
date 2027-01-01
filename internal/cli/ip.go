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
	"text/tabwriter"

	"github.com/shapeblue/mbx/internal/errkind"
)

const ipUsage = `Usage: mbx ip <command>

Reserves IP addresses on monkeynet for your own servers, such as Veeam or MinIO.
mbx and its DHCP server do not give these addresses to anything else.

Commands:
  list                                     show the reserved addresses
  reserve <name> [--ip <ip>] [--mac <mac>] reserve an address that ends in .2 to .49
  release <name or ip>                     give an address back

Without --ip the first free address is used. Set the address in the VM itself, or pass
its MAC address with --mac to have the DHCP server give it the address and name.
Reserve the same name again with another --mac when the VM is made again.
`

func (a *app) ip(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprint(a.stdout, ipUsage)
		return nil
	}
	errUsage := fmt.Errorf("%w: see 'mbx ip help'", errkind.ErrUsage)
	command, args := args[0], args[1:]
	switch command {
	case "list":
		if len(args) != 0 {
			return errUsage
		}
		return a.ipList()
	case "reserve":
		if len(args) == 0 {
			return errUsage
		}
		flags := flag.NewFlagSet("reserve", flag.ContinueOnError)
		flags.SetOutput(io.Discard)
		ip := flags.String("ip", "", "")
		mac := flags.String("mac", "", "")
		if err := flags.Parse(args[1:]); err != nil || flags.NArg() > 0 {
			return errors.Join(errUsage, err)
		}
		reservation, err := a.core.ReserveIP(ctx, args[0], *ip, *mac)
		if err != nil {
			return err
		}
		if a.json {
			return a.printJSON(reservation)
		}
		fmt.Fprintln(a.stdout, reservation.IP)
		if reservation.MAC == "" {
			fmt.Fprintln(a.stderr, "Set it in the VM, with netmask 255.255.0.0 and as gateway and DNS server the address that ends in .0.1")
		}
		return nil
	case "release":
		if len(args) != 1 {
			return errUsage
		}
		reservation, err := a.core.ReleaseIP(ctx, args[0])
		if err != nil {
			return err
		}
		if a.json {
			return a.printJSON(reservation)
		}
		fmt.Fprintf(a.stdout, "Released %s of %s\n", reservation.IP, reservation.Name)
		return nil
	}
	return errUsage
}

func (a *app) ipList() error {
	reserved, err := a.core.ReservedIPs()
	if err != nil {
		return err
	}
	if a.json {
		return a.printJSON(map[string]any{"reservations": reserved})
	}
	if len(reserved) == 0 {
		fmt.Fprintln(a.stdout, "No reserved IP addresses found")
		return nil
	}
	table := tabwriter.NewWriter(a.stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(table, "IP\tNAME\tMAC")
	for _, r := range reserved {
		mac := r.MAC
		if mac == "" {
			mac = "-"
		}
		fmt.Fprintf(table, "%s\t%s\t%s\n", r.IP, r.Name, mac)
	}
	return table.Flush()
}
