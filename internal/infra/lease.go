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
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"time"
)

// Lease is an address that the DHCP server gave to a VM.
type Lease struct {
	IP       netip.Addr
	MAC      string
	ClientID string
}

// Leases returns the DHCP leases of the network, also of VMs that are gone.
func (l Libvirt) Leases(ctx context.Context) ([]Lease, error) {
	out, err := l.Runner.Output(ctx, "virsh", "-c", l.URI, "net-dhcp-leases", Network)
	if err != nil {
		return nil, err
	}
	leases := []Lease{}
	for _, line := range strings.Split(out, "\n") {
		// Date, time, MAC, protocol, address, name and client ID
		fields := strings.Fields(line)
		if len(fields) < 7 || fields[3] != "ipv4" {
			continue
		}
		prefix, err := netip.ParsePrefix(fields[4])
		if err != nil {
			return nil, fmt.Errorf("reading the DHCP leases: %w", err)
		}
		leases = append(leases, Lease{IP: prefix.Addr(), MAC: fields[2], ClientID: fields[len(fields)-1]})
	}
	return leases, nil
}

// ReleaseLease tells the DHCP server that the VM of a lease does not need it any more.
// VMs that are powered off or deleted do not do that, and the server keeps the address
// for them until the lease ends.
func ReleaseLease(server netip.Addr, lease Lease) error {
	message, err := releaseMessage(server, lease)
	if err != nil {
		return err
	}
	conn, err := net.DialTimeout("udp4", netip.AddrPortFrom(server, 67).String(), 5*time.Second)
	if err != nil {
		return err
	}
	defer conn.Close()
	_, err = conn.Write(message)
	return err
}

// releaseMessage makes a DHCPRELEASE, see RFC 2131 and 2132.
func releaseMessage(server netip.Addr, lease Lease) ([]byte, error) {
	mac, err := net.ParseMAC(lease.MAC)
	if err != nil || len(mac) != 6 {
		return nil, fmt.Errorf("invalid MAC address %q in a lease", lease.MAC)
	}
	message := make([]byte, 236, 300)
	message[0], message[1], message[2] = 1, 1, 6 // a request, with an Ethernet address
	if _, err := rand.Read(message[4:8]); err != nil {
		return nil, err
	}
	copy(message[12:], lease.IP.AsSlice())
	copy(message[28:], mac)
	message = append(message, 0x63, 0x82, 0x53, 0x63) // the options start
	message = append(message, 53, 1, 7)               // DHCPRELEASE
	message = append(append(message, 54, 4), server.AsSlice()...)
	if id, err := hex.DecodeString(strings.ReplaceAll(lease.ClientID, ":", "")); err == nil && len(id) > 0 && len(id) < 256 {
		message = append(append(message, 61, byte(len(id))), id...)
	}
	return append(message, 255), nil
}
