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

package infra

import (
	"context"
	"fmt"
	"net/netip"
	"regexp"
	"strings"

	"github.com/shapeblue/mbx/internal/errkind"
)

var (
	routeSource = regexp.MustCompile(` src ([0-9.]+)`)
	routeDevice = regexp.MustCompile(` dev (\S+)`)
	sshHost     = regexp.MustCompile(`^root@([0-9.]+)(:|$)`)
)

// CheckRoute returns an error when traffic to an address in the network of the VMs goes
// somewhere else. A VPN can have a route for a part of that network, and then another
// machine would get what is meant for a VM.
func CheckRoute(ctx context.Context, runner Runner, network netip.Prefix, address string) error {
	ip, err := netip.ParseAddr(address)
	if err != nil || !network.Contains(ip) {
		return nil
	}
	route, err := runner.Output(ctx, "ip", "-o", "route", "get", address)
	source := routeSource.FindStringSubmatch(route)
	if err != nil || source == nil {
		return nil // nothing gets there
	}
	if from, err := netip.ParseAddr(source[1]); err == nil && network.Contains(from) {
		return nil
	}
	device := "another network"
	if match := routeDevice.FindStringSubmatch(route); match != nil {
		device = match[1]
	}
	return errkind.WithFix(fmt.Errorf("%w: traffic to %s goes to %s and not to the VMs of mbx, which use %v", errkind.ErrConflict, address, device, network),
		"disconnect the VPN that has this route, or move mbx to another network, see 'mbx network help'")
}

// Route is a range of addresses and the device that this machine reaches them with.
type Route struct {
	Network netip.Prefix
	Device  string
}

// Routes returns the IPv4 routes of this machine, without the default ones.
func Routes(ctx context.Context, runner Runner) ([]Route, error) {
	out, err := runner.Output(ctx, "ip", "-o", "-4", "route", "show", "table", "all")
	if err != nil {
		return nil, err
	}
	routes := []Route{}
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		// The type comes first, unless it is unicast
		for _, field := range fields[:min(2, len(fields))] {
			network, err := netip.ParsePrefix(field)
			if err != nil {
				ip, err := netip.ParseAddr(field)
				if err != nil {
					continue
				}
				network = netip.PrefixFrom(ip, ip.BitLen())
			}
			if network.Bits() == 0 {
				break
			}
			route := Route{Network: network, Device: fields[0]}
			if match := routeDevice.FindStringSubmatch(line); match != nil {
				route.Device = match[1]
			}
			routes = append(routes, route)
			break
		}
	}
	return routes, nil
}

// RouteChecker is a Runner that checks the route to a VM before each use of SSH, as a
// VPN can connect at any time.
type RouteChecker struct {
	Runner
	Network func(context.Context) netip.Prefix
}

// Run implements Runner.
func (r RouteChecker) Run(ctx context.Context, command Command) error {
	if err := r.check(ctx, command.Name, command.Args); err != nil {
		return err
	}
	return r.Runner.Run(ctx, command)
}

// Output implements Runner.
func (r RouteChecker) Output(ctx context.Context, name string, args ...string) (string, error) {
	if err := r.check(ctx, name, args); err != nil {
		return "", err
	}
	return r.Runner.Output(ctx, name, args...)
}

func (r RouteChecker) check(ctx context.Context, name string, args []string) error {
	if !strings.HasSuffix(name, "sshpass") {
		return nil
	}
	for _, arg := range args {
		if match := sshHost.FindStringSubmatch(arg); match != nil {
			return CheckRoute(ctx, r.Runner, r.Network(ctx), match[1])
		}
	}
	return nil
}
