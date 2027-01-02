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
package core

import (
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"os"
	"slices"
	"strings"

	"github.com/shapeblue/mbx/internal/errkind"
	"github.com/shapeblue/mbx/internal/infra"
	"github.com/shapeblue/mbx/internal/state"
)

// EnvNetwork is an environment and the network that it was made on.
type EnvNetwork struct {
	Env     string       `json:"env"`
	Network netip.Prefix `json:"network"`
}

// NetworkInfo describes the network of the VMs.
type NetworkInfo struct {
	Network netip.Prefix `json:"network"`
	Gateway netip.Addr   `json:"gateway"`
	Bridge  string       `json:"bridge"`
	Active  bool         `json:"active"`
	// OtherEnvs were made on another network, and only work there.
	OtherEnvs []EnvNetwork `json:"other_envs"`
}

// NetworkChange is what SetNetwork does.
type NetworkChange struct {
	Old netip.Prefix `json:"old"`
	New netip.Prefix `json:"new"`
	// OtherEnvs cannot start until the network is changed back.
	OtherEnvs []EnvNetwork `json:"other_envs"`
	// Reservations have their new addresses.
	Reservations []state.Reservation `json:"reservations"`
	Warnings     []string            `json:"warnings"`
}

// Network returns the network of the VMs as it is now.
func (c *Core) Network(ctx context.Context) (NetworkInfo, error) {
	info := NetworkInfo{}
	defined, active, err := c.libvirt.HasNetwork(ctx)
	if err != nil {
		return info, err
	}
	if !defined {
		return info, errkind.WithFix(fmt.Errorf("%w: network %s", errkind.ErrNotFound, infra.Network), "make it with 'mbx init'")
	}
	info.Active = active
	if info.Gateway, err = c.libvirt.Gateway(ctx); err != nil {
		return info, err
	}
	if info.Bridge, err = c.libvirt.Bridge(ctx); err != nil {
		return info, err
	}
	info.Network = networkOf(info.Gateway)
	info.OtherEnvs, err = c.envsNotOn(info.Network)
	return info, err
}

// SetNetwork gives the network of the VMs another /16 range. Nothing may use the network
// then. With dryRun it only checks and tells what would change.
func (c *Core) SetNetwork(ctx context.Context, cidr string, dryRun bool) (NetworkChange, error) {
	change := NetworkChange{Warnings: []string{}, Reservations: []state.Reservation{}}
	target, err := netip.ParsePrefix(cidr)
	if err != nil || !target.Addr().Is4() || target.Bits() != 16 || target != target.Masked() || !target.Addr().IsPrivate() {
		return change, fmt.Errorf("%w: network %q must be a private /16 network, such as 172.30.0.0/16 or 10.50.0.0/16", errkind.ErrUsage, cidr)
	}
	info, err := c.Network(ctx)
	if err != nil {
		return change, err
	}
	change.Old, change.New = info.Network, target
	if change.OtherEnvs, err = c.envsNotOn(target); err != nil {
		return change, err
	}
	if change.Old == change.New {
		change.Reservations, err = c.ReservedIPs()
		return change, err
	}
	if err := c.checkUnused(ctx, info.Bridge); err != nil {
		return change, err
	}
	if change.Warnings, err = c.checkFree(ctx, target, info.Bridge); err != nil {
		return change, err
	}
	if dryRun {
		reservations, err := c.ReservedIPs()
		change.Reservations = moveReservations(reservations, target)
		return change, err
	}
	err = c.store.UpdateReservations(func(all []state.Reservation) ([]state.Reservation, error) {
		change.Reservations = moveReservations(all, target)
		c.logf("Changing network %s from %s to %s", infra.Network, change.Old, target)
		return change.Reservations, c.replaceNetwork(ctx, info, target)
	})
	c.forgetNetwork()
	return change, err
}

// replaceNetwork changes the definition of the network, and starts it again. Its DHCP
// hosts are in there too. After a failure it is as before.
func (c *Core) replaceNetwork(ctx context.Context, info NetworkInfo, target netip.Prefix) error {
	old, err := c.libvirt.NetworkXML(ctx)
	if err != nil {
		return err
	}
	define := func(ctx context.Context, xml string) error {
		return withFile(xml, func(file string) error { return c.libvirt.DefineNetwork(ctx, file) })
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// Not stopped halfway
	ctx = context.WithoutCancel(ctx)
	if err := define(ctx, strings.ReplaceAll(old, "'"+firstBytes(info.Network), "'"+firstBytes(target))); err != nil {
		return err
	}
	if info.Active {
		err = c.libvirt.StopNetwork(ctx)
	}
	if err == nil {
		err = c.libvirt.StartNetwork(ctx)
	}
	if err == nil {
		return nil
	}
	err = fmt.Errorf("changing network %s to %s: %w", infra.Network, target, err)
	undo := define(ctx, old)
	if undo == nil && info.Active {
		// It can be active, with either range
		_ = c.libvirt.StopNetwork(ctx)
		undo = c.libvirt.StartNetwork(ctx)
	}
	if undo != nil {
		return fmt.Errorf("%w; going back to %s failed too: %v", err, info.Network, undo)
	}
	return fmt.Errorf("%w; it is %s again", err, info.Network)
}

// checkUnused returns an error when a VM is on the network, or soon will be.
func (c *Core) checkUnused(ctx context.Context, bridge string) error {
	users, err := c.libvirt.NetworkUsers(ctx, bridge)
	if err != nil {
		return err
	}
	if len(users) > 0 {
		return errkind.WithFix(fmt.Errorf("%w: running VMs use network %s: %s", errkind.ErrConflict, infra.Network, strings.Join(users, ", ")),
			"stop them first, those of an environment with 'mbx stop <env>'")
	}
	envs, err := c.store.List()
	if err != nil {
		return err
	}
	for _, env := range envs {
		if env.Status == state.Deploying && env.Hypervisor != "simulator" {
			return errkind.WithFix(fmt.Errorf("%w: environment %s is being deployed", errkind.ErrConflict, env.Name),
				fmt.Sprintf("wait for it, or if its deploy was interrupted remove it with 'mbx destroy %s'", env.Name))
		}
	}
	return nil
}

// checkFree returns an error when this machine reaches a part of network through another
// device than bridge, as a VPN or Docker can have it.
func (c *Core) checkFree(ctx context.Context, network netip.Prefix, bridge string) (warnings []string, err error) {
	routes, err := infra.Routes(ctx, c.runner)
	if err != nil {
		return nil, err
	}
	warnings = []string{}
	for _, route := range routes {
		if route.Device == bridge || !route.Network.Overlaps(network) {
			continue
		}
		if route.Network.Bits() >= network.Bits() {
			err := fmt.Errorf("%w: %s is in use on this machine, as %s goes to %s", errkind.ErrConflict, network, route.Network, route.Device)
			if free, ok := freeNetwork(routes); ok {
				err = errkind.WithFix(err, fmt.Sprintf("use another network, %s is free", free))
			}
			return nil, err
		}
		warnings = append(warnings, fmt.Sprintf("%s goes to %s, and its part %s will not be reachable there any more", route.Network, route.Device, network))
	}
	return warnings, nil
}

// freeNetwork returns a /16 network that no route has.
func freeNetwork(routes []infra.Route) (netip.Prefix, bool) {
	for i := range 16 {
		network := netip.PrefixFrom(netip.AddrFrom4([4]byte{172, byte(31 - i), 0, 0}), 16)
		if !slices.ContainsFunc(routes, func(r infra.Route) bool { return r.Network.Overlaps(network) }) {
			return network, true
		}
	}
	return netip.Prefix{}, false
}

// moveReservations keeps the last two numbers of each address.
func moveReservations(reservations []state.Reservation, network netip.Prefix) []state.Reservation {
	moved := slices.Clone(reservations)
	for i, r := range moved {
		bytes, first := r.IP.As4(), network.Addr().As4()
		copy(bytes[:2], first[:2])
		moved[i].IP = netip.AddrFrom4(bytes)
	}
	return moved
}

// envsNotOn returns the environments that were made on another network.
func (c *Core) envsNotOn(network netip.Prefix) ([]EnvNetwork, error) {
	others := []EnvNetwork{}
	envs, err := c.store.List()
	for _, env := range envs {
		if made, ok := c.networkOfEnv(env); ok && made != network {
			others = append(others, EnvNetwork{env.Name, made})
		}
	}
	return others, err
}

// networkOfEnv returns the network that an environment was made on. Its Marvin config has
// it, also when the old script made it.
func (c *Core) networkOfEnv(env state.Env) (netip.Prefix, bool) {
	if env.Hypervisor == "simulator" {
		return netip.Prefix{}, false
	}
	data, err := os.ReadFile(c.store.Path(env.Name, "marvin.cfg"))
	if err != nil {
		return netip.Prefix{}, false
	}
	var config struct {
		Zones []struct {
			Pods []struct {
				Gateway netip.Addr `json:"gateway"`
			} `json:"pods"`
		} `json:"zones"`
	}
	if json.Unmarshal(data, &config) != nil || len(config.Zones) == 0 || len(config.Zones[0].Pods) == 0 {
		return netip.Prefix{}, false
	}
	gateway := config.Zones[0].Pods[0].Gateway
	return networkOf(gateway), gateway.Is4()
}

// checkEnvNetwork returns an error when an environment was made on another network.
// CloudStack has the addresses in its database, so it would not work.
func (c *Core) checkEnvNetwork(ctx context.Context, env state.Env) error {
	made, ok := c.networkOfEnv(env)
	if !ok {
		return nil
	}
	gateway, err := c.libvirt.Gateway(ctx)
	if err != nil {
		return err
	}
	if now := networkOf(gateway); made != now {
		return errkind.WithFix(fmt.Errorf("%w: %s was made on network %s and only works there, but the network is %s now", errkind.ErrConflict, env.Name, made, now),
			fmt.Sprintf("go back with 'mbx network set %s', or deploy a new environment", made))
	}
	return nil
}

// vmNetwork returns the range that the VMs have now. The config file can have another one.
func (c *Core) vmNetwork(ctx context.Context) netip.Prefix {
	c.liveLock.Lock()
	defer c.liveLock.Unlock()
	if !c.live.IsValid() {
		gateway, err := c.libvirt.Gateway(ctx)
		if err != nil {
			return c.network
		}
		c.live = networkOf(gateway)
	}
	return c.live
}

func (c *Core) forgetNetwork() {
	c.liveLock.Lock()
	defer c.liveLock.Unlock()
	c.live = netip.Prefix{}
}

// networkOf returns the /16 network of an address.
func networkOf(ip netip.Addr) netip.Prefix {
	return netip.PrefixFrom(ip, 16).Masked()
}

// firstBytes returns what all addresses in a network start with, such as "172.20."
func firstBytes(network netip.Prefix) string {
	bytes := network.Addr().As4()
	return fmt.Sprintf("%d.%d.", bytes[0], bytes[1])
}
