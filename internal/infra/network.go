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
	"encoding/xml"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strings"
)

// Network is the libvirt network that all VMs are on.
const Network = "monkeynet"

var (
	gateway = regexp.MustCompile(`<ip [^>]*address='([0-9.]+)'`)
	bridge  = regexp.MustCompile(`<bridge [^>]*name='([^']+)'`)
)

// Gateway returns the host's address on the network.
func (l Libvirt) Gateway(ctx context.Context) (netip.Addr, error) {
	out, err := l.Runner.Output(ctx, "virsh", "-c", l.URI, "net-dumpxml", Network)
	if err != nil {
		return netip.Addr{}, err
	}
	match := gateway.FindStringSubmatch(out)
	if match == nil {
		return netip.Addr{}, fmt.Errorf("network %s has no IPv4 address", Network)
	}
	return netip.ParseAddr(match[1])
}

type dhcpHost struct {
	XMLName xml.Name `xml:"host"`
	MAC     string   `xml:"mac,attr"`
	Name    string   `xml:"name,attr"`
	IP      string   `xml:"ip,attr"`
}

// AddDHCPHost makes the DHCP server of the network always give ip to the VM with mac.
func (l Libvirt) AddDHCPHost(ctx context.Context, name, mac string, ip netip.Addr) error {
	return l.updateDHCPHost(ctx, "add-last", name, mac, ip)
}

// HasDHCPHost returns whether the DHCP server gives ip to the VM with mac.
func (l Libvirt) HasDHCPHost(ctx context.Context, mac string, ip netip.Addr) (bool, error) {
	out, err := l.Runner.Output(ctx, "virsh", "-c", l.URI, "net-dumpxml", Network)
	if err != nil {
		return false, err
	}
	var network struct {
		Hosts []dhcpHost `xml:"ip>dhcp>host"`
	}
	if err := xml.Unmarshal([]byte(out), &network); err != nil {
		return false, fmt.Errorf("reading network %s: %w", Network, err)
	}
	return slices.ContainsFunc(network.Hosts, func(h dhcpHost) bool {
		return strings.EqualFold(h.MAC, mac) && h.IP == ip.String()
	}), nil
}

// RemoveDHCPHost undoes AddDHCPHost.
func (l Libvirt) RemoveDHCPHost(ctx context.Context, name, mac string, ip netip.Addr) error {
	return l.updateDHCPHost(ctx, "delete", name, mac, ip)
}

func (l Libvirt) updateDHCPHost(ctx context.Context, action, name, mac string, ip netip.Addr) error {
	host, err := xml.Marshal(dhcpHost{MAC: mac, Name: name, IP: ip.String()})
	if err != nil {
		return err
	}
	active, err := l.Runner.Output(ctx, "virsh", "-c", l.URI, "net-list", "--name")
	if err != nil {
		return err
	}
	args := []string{"-c", l.URI, "net-update", Network, action, "ip-dhcp-host", string(host), "--config"}
	if slices.Contains(strings.Fields(active), Network) {
		args = append(args, "--live")
	}
	_, err = l.Runner.Output(ctx, "virsh", args...)
	return err
}

// Answers returns whether something uses an IP address now.
func Answers(ctx context.Context, runner Runner, ip netip.Addr) bool {
	_, err := runner.Output(ctx, "ping", "-c", "1", "-W", "1", ip.String())
	return err == nil
}

// Bridge returns the name of the network's bridge on this machine.
func (l Libvirt) Bridge(ctx context.Context) (string, error) {
	out, err := l.Runner.Output(ctx, "virsh", "-c", l.URI, "net-dumpxml", Network)
	if err != nil {
		return "", err
	}
	match := bridge.FindStringSubmatch(out)
	if match == nil {
		return "", fmt.Errorf("network %s has no bridge", Network)
	}
	return match[1], nil
}

// NetworkXML returns the definition of the network, as it is used at its next start.
func (l Libvirt) NetworkXML(ctx context.Context) (string, error) {
	return l.Runner.Output(ctx, "virsh", "-c", l.URI, "net-dumpxml", "--inactive", Network)
}

// StopNetwork stops the network, but does not remove it.
func (l Libvirt) StopNetwork(ctx context.Context) error {
	return l.virsh(ctx, "net-destroy", Network)
}

// NetworkUsers returns the active VMs that are on the network, also through its bridge.
func (l Libvirt) NetworkUsers(ctx context.Context, bridge string) ([]string, error) {
	// Without an option this has paused VMs too
	active, err := l.Runner.Output(ctx, "virsh", "-c", l.URI, "list", "--name")
	if err != nil {
		return nil, err
	}
	users := []string{}
	for _, vm := range strings.Split(active, "\n") {
		if vm = strings.TrimSpace(vm); vm == "" {
			continue
		}
		out, err := l.Runner.Output(ctx, "virsh", "-c", l.URI, "domiflist", vm)
		if err != nil {
			return nil, err
		}
		if fields := strings.Fields(out); slices.Contains(fields, Network) || slices.Contains(fields, bridge) {
			users = append(users, vm)
		}
	}
	return users, nil
}
