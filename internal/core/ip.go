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

package core

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"regexp"
	"slices"

	"github.com/shapeblue/mbx/internal/errkind"
	"github.com/shapeblue/mbx/internal/infra"
	"github.com/shapeblue/mbx/internal/state"
)

// The addresses that can be reserved. Monkeynet's gateway is before them, and its
// DHCP range and the ranges of the environments are after them.
var (
	firstReservable = netip.MustParseAddr("172.20.0.2")
	lastReservable  = netip.MustParseAddr("172.20.0.49")
)

// hostName matches names that can also be used in DNS.
var hostName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// ReserveIP reserves an address for a server that is not managed by mbx. Without ip
// it picks a free one. With mac, DHCP gives the address to the VM with that MAC.
func (c *Core) ReserveIP(ctx context.Context, name, ip, mac string) (state.Reservation, error) {
	reservation := state.Reservation{Name: name}
	if !hostName.MatchString(name) {
		return reservation, fmt.Errorf("%w: name %q must have only lowercase letters, digits and dashes", errkind.ErrUsage, name)
	}
	if mac != "" {
		parsed, err := net.ParseMAC(mac)
		if err != nil || len(parsed) != 6 {
			return reservation, fmt.Errorf("%w: invalid MAC address %q", errkind.ErrUsage, mac)
		}
		reservation.MAC = parsed.String()
	}
	if ip != "" {
		parsed, err := netip.ParseAddr(ip)
		if err != nil || parsed.Less(firstReservable) || lastReservable.Less(parsed) {
			return reservation, fmt.Errorf("%w: IP address %q is not in %s-%s", errkind.ErrUsage, ip, firstReservable, lastReservable)
		}
		reservation.IP = parsed
	}

	err := c.store.UpdateReservations(func(all []state.Reservation) ([]state.Reservation, error) {
		for _, other := range all {
			if other.Name == name || other.IP == reservation.IP || (mac != "" && other.MAC == reservation.MAC) {
				return nil, fmt.Errorf("%w: %s is already reserved for %s", errkind.ErrConflict, other.IP, other.Name)
			}
		}
		if ip == "" {
			var err error
			if reservation.IP, err = c.freeIP(ctx, all); err != nil {
				return nil, err
			}
		} else if infra.Answers(ctx, c.runner, reservation.IP) {
			return nil, fmt.Errorf("%w: something already uses %s", errkind.ErrConflict, ip)
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if mac != "" {
			if err := c.libvirt.AddDHCPHost(ctx, name, reservation.MAC, reservation.IP); err != nil {
				return nil, err
			}
		}
		all = append(all, reservation)
		slices.SortFunc(all, func(a, b state.Reservation) int { return a.IP.Compare(b.IP) })
		return all, nil
	})
	return reservation, err
}

func (c *Core) freeIP(ctx context.Context, all []state.Reservation) (netip.Addr, error) {
	for ip := firstReservable; !lastReservable.Less(ip); ip = ip.Next() {
		reserved := slices.ContainsFunc(all, func(r state.Reservation) bool { return r.IP == ip })
		if !reserved && !infra.Answers(ctx, c.runner, ip) {
			return ip, nil
		}
	}
	return netip.Addr{}, fmt.Errorf("%w: all addresses in %s-%s are in use", errkind.ErrConflict, firstReservable, lastReservable)
}

// ReservedIPs returns all reservations, in the order of their addresses.
func (c *Core) ReservedIPs() ([]state.Reservation, error) {
	return c.store.Reservations()
}

// ReleaseIP removes the reservation with a name or IP address.
func (c *Core) ReleaseIP(ctx context.Context, nameOrIP string) (state.Reservation, error) {
	var released state.Reservation
	err := c.store.UpdateReservations(func(all []state.Reservation) ([]state.Reservation, error) {
		i := slices.IndexFunc(all, func(r state.Reservation) bool { return r.Name == nameOrIP || r.IP.String() == nameOrIP })
		if i < 0 {
			return nil, fmt.Errorf("%w: no reservation for %q", errkind.ErrNotFound, nameOrIP)
		}
		released = all[i]
		if released.MAC != "" {
			if err := c.libvirt.RemoveDHCPHost(ctx, released.Name, released.MAC, released.IP); err != nil {
				return nil, fmt.Errorf("removing it from DHCP: %w", err)
			}
		}
		return slices.Delete(all, i, i+1), nil
	})
	return released, err
}
