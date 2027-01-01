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
	"bytes"
	"context"
	"net/netip"
	"testing"
)

type output string

func (o output) Output(context.Context, string, ...string) (string, error) { return string(o), nil }
func (o output) Run(context.Context, Command) error                        { return nil }

func TestLeases(t *testing.T) {
	leases, err := Libvirt{Runner: output(` Expiry Time           MAC address         Protocol   IP address        Hostname   Client ID or DUID
---------------------------------------------------------------------------------------------------
 2027-01-01 23:47:58   52:54:00:16:16:16   ipv4       172.20.0.149/16   p16test    01:52:54:00:16:16:16
 2027-01-01 23:47:37   52:54:00:b1:27:24   ipv4       172.20.0.2/16     -          -

`)}.Leases(context.Background())
	if err != nil || len(leases) != 2 || leases[0].IP.String() != "172.20.0.149" ||
		leases[0].ClientID != "01:52:54:00:16:16:16" || leases[1].MAC != "52:54:00:b1:27:24" {
		t.Fatalf("got %+v, %v", leases, err)
	}

	server := netip.MustParseAddr("172.20.0.1")
	message, err := releaseMessage(server, leases[0])
	if err != nil {
		t.Fatal(err)
	}
	want := []byte{0x63, 0x82, 0x53, 0x63, 53, 1, 7, 54, 4, 172, 20, 0, 1, 61, 7, 1, 0x52, 0x54, 0, 0x16, 0x16, 0x16, 255}
	if !bytes.Equal(message[236:], want) {
		t.Errorf("got options %v\nwant        %v", message[236:], want)
	}
	if !bytes.Equal(message[12:16], []byte{172, 20, 0, 149}) || !bytes.Equal(message[28:34], []byte{0x52, 0x54, 0, 0x16, 0x16, 0x16}) {
		t.Errorf("got %v", message[:40])
	}
	// Without a client ID
	if message, err = releaseMessage(server, leases[1]); err != nil || bytes.IndexByte(message[240:], 61) >= 0 {
		t.Errorf("got %v, %v", message, err)
	}
}
