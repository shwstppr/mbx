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
	"errors"
	"fmt"
	"net"
	"net/netip"
	"regexp"
	"slices"
	"strings"

	"github.com/shapeblue/mbx/internal/errkind"
	"github.com/shapeblue/mbx/internal/infra"
	"github.com/shapeblue/mbx/internal/state"
)

// reservable returns the first and the last address that can be reserved, such as
// 172.20.0.2 and 172.20.0.49. Monkeynet's gateway is before them, and its DHCP range and
// the ranges of the environments are after them.
func (c *Core) reservable(ctx context.Context) (first, last netip.Addr, err error) {
	gateway, err := c.libvirt.Gateway(ctx)
	if err != nil {
		return first, last, err
	}
	bytes := gateway.As4()
	return gateway.Next(), netip.AddrFrom4([4]byte{bytes[0], bytes[1], bytes[2], 49}), nil
}

// hostName matches names that can also be used in DNS.
var hostName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// ReserveIP reserves an address for a server that is not managed by mbx. Without ip
// it picks a free one. With mac, DHCP gives the address to the VM with that MAC. A name
// that has an address keeps it when it is reserved again with a mac, for a new VM.
func (c *Core) ReserveIP(ctx context.Context, name, ip, mac string) (state.Reservation, error) {
	reservation := state.Reservation{Name: name, Owner: c.owner}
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
	first, last, err := c.reservable(ctx)
	if err != nil {
		return reservation, err
	}
	if ip != "" {
		parsed, err := netip.ParseAddr(ip)
		if err != nil || parsed.Less(first) || last.Less(parsed) {
			return reservation, fmt.Errorf("%w: IP address %q is not in %s-%s", errkind.ErrUsage, ip, first, last)
		}
		reservation.IP = parsed
	}

	err = c.store.UpdateReservations(func(all []state.Reservation) ([]state.Reservation, error) {
		existing := slices.IndexFunc(all, func(r state.Reservation) bool { return r.Name == name })
		if existing >= 0 && mac != "" && (ip == "" || all[existing].IP == reservation.IP) {
			reservation.IP, reservation.Owner = all[existing].IP, all[existing].Owner
			if err := c.CheckOwner("address "+name, reservation.Owner); err != nil {
				return nil, err
			}
			return c.changeMAC(ctx, all, existing, reservation.MAC)
		}
		for _, other := range all {
			if other.Name == name || other.IP == reservation.IP || (mac != "" && other.MAC == reservation.MAC) {
				return nil, fmt.Errorf("%w: %s is already reserved for %s", errkind.ErrConflict, other.IP, other.Name)
			}
		}
		if ip == "" {
			var err error
			if reservation.IP, err = c.freeIP(ctx, all, first, last); err != nil {
				return nil, err
			}
		} else if infra.Answers(ctx, c.runner, reservation.IP) {
			return nil, fmt.Errorf("%w: something already uses %s", errkind.ErrConflict, ip)
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if mac != "" {
			if err := c.addDHCP(ctx, reservation); err != nil {
				return nil, err
			}
		}
		all = append(all, reservation)
		slices.SortFunc(all, func(a, b state.Reservation) int { return a.IP.Compare(b.IP) })
		return all, nil
	})
	return reservation, err
}

func (c *Core) changeMAC(ctx context.Context, all []state.Reservation, i int, mac string) ([]state.Reservation, error) {
	old := all[i]
	for j, other := range all {
		if j != i && other.MAC == mac {
			return nil, fmt.Errorf("%w: %s is already reserved for %s", errkind.ErrConflict, other.IP, other.Name)
		}
	}
	if old.MAC == mac {
		return all, c.addDHCP(ctx, old)
	}
	if infra.Answers(ctx, c.runner, old.IP) {
		return nil, fmt.Errorf("%w: something still uses %s, shut it down first", errkind.ErrConflict, old.IP)
	}
	if old.MAC != "" {
		has, err := c.libvirt.HasDHCPHost(ctx, old.MAC, old.IP)
		if err != nil {
			return nil, err
		}
		if has {
			if err := c.libvirt.RemoveDHCPHost(ctx, old.Name, old.MAC, old.IP); err != nil {
				return nil, fmt.Errorf("removing the old MAC address from DHCP: %w", err)
			}
		}
	}
	all[i].MAC = mac
	if err := c.addDHCP(ctx, all[i]); err != nil {
		if old.MAC != "" {
			// As nothing is saved, the old one must work again
			err = errors.Join(err, c.addDHCP(context.WithoutCancel(ctx), old))
		}
		return nil, err
	}
	return all, nil
}

// addDHCP makes the DHCP server know a reservation, if it does not yet.
func (c *Core) addDHCP(ctx context.Context, r state.Reservation) error {
	has, err := c.libvirt.HasDHCPHost(ctx, r.MAC, r.IP)
	if err != nil {
		return err
	}
	if !has {
		if err := c.libvirt.AddDHCPHost(ctx, r.Name, r.MAC, r.IP); err != nil {
			return err
		}
	}
	if err := c.freeLease(ctx, r); err != nil {
		c.logf("Warning: an old VM can keep %s for up to an hour: %v", r.IP, err)
	}
	return nil
}

// freeLease ends the lease that another VM has on a reserved address, as the DHCP server
// gives the address to nobody else before that.
func (c *Core) freeLease(ctx context.Context, r state.Reservation) error {
	leases, err := c.libvirt.Leases(ctx)
	if err != nil {
		return err
	}
	for _, lease := range leases {
		if lease.IP != r.IP || strings.EqualFold(lease.MAC, r.MAC) {
			continue
		}
		if infra.Answers(ctx, c.runner, r.IP) {
			return fmt.Errorf("%s still uses it", lease.MAC)
		}
		gateway, err := c.libvirt.Gateway(ctx)
		if err != nil {
			return err
		}
		if err := c.releaseLease(gateway, lease); err != nil {
			return err
		}
	}
	return nil
}

// RestoreReservations gives the DHCP server the reservations that it does not have,
// as a network that was made again has none.
func (c *Core) RestoreReservations(ctx context.Context) error {
	return c.store.UpdateReservations(func(all []state.Reservation) ([]state.Reservation, error) {
		for _, r := range all {
			if r.MAC == "" {
				continue
			}
			if err := c.addDHCP(ctx, r); err != nil {
				return nil, fmt.Errorf("reservation of %s for %s: %w", r.IP, r.Name, err)
			}
		}
		return all, nil
	})
}

func (c *Core) freeIP(ctx context.Context, all []state.Reservation, first, last netip.Addr) (netip.Addr, error) {
	for ip := first; !last.Less(ip); ip = ip.Next() {
		reserved := slices.ContainsFunc(all, func(r state.Reservation) bool { return r.IP == ip })
		if !reserved && !infra.Answers(ctx, c.runner, ip) {
			return ip, nil
		}
	}
	return netip.Addr{}, fmt.Errorf("%w: all addresses in %s-%s are in use", errkind.ErrConflict, first, last)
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
		if err := c.CheckOwner("address "+released.Name, released.Owner); err != nil {
			return nil, err
		}
		if released.MAC != "" {
			has, err := c.libvirt.HasDHCPHost(ctx, released.MAC, released.IP)
			if err == nil && has {
				err = c.libvirt.RemoveDHCPHost(ctx, released.Name, released.MAC, released.IP)
			}
			if err != nil {
				return nil, fmt.Errorf("removing it from DHCP: %w", err)
			}
		}
		return slices.Delete(all, i, i+1), nil
	})
	return released, err
}
