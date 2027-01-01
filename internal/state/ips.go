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

package state

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"syscall"
)

const ipsFile = "reserved-ips.json"

// Reservation is an IP address on monkeynet that mbx does not use itself.
type Reservation struct {
	Name string     `json:"name"`
	IP   netip.Addr `json:"ip"`
	// MAC is set when monkeynet's DHCP server gives the address to that VM.
	MAC string `json:"mac,omitempty"`
}

// Reservations returns the reserved addresses.
func (s Store) Reservations() ([]Reservation, error) {
	data, err := os.ReadFile(filepath.Join(s.Dir, ipsFile))
	if errors.Is(err, fs.ErrNotExist) {
		return []Reservation{}, nil
	}
	if err != nil {
		return nil, err
	}
	reservations := []Reservation{}
	if err := json.Unmarshal(data, &reservations); err != nil {
		return nil, fmt.Errorf("reading %s: %w", ipsFile, err)
	}
	return reservations, nil
}

// UpdateReservations saves what change returns. Other callers wait until it is done,
// and nothing is saved if change fails.
func (s Store) UpdateReservations(change func([]Reservation) ([]Reservation, error)) error {
	if err := os.MkdirAll(s.Dir, 0o775); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(s.Dir, ipsFile+".lock"), os.O_CREATE|os.O_RDWR, 0o664)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	reservations, err := s.Reservations()
	if err != nil {
		return err
	}
	if reservations, err = change(reservations); err != nil {
		return err
	}
	return WriteJSON(filepath.Join(s.Dir, ipsFile), reservations)
}
