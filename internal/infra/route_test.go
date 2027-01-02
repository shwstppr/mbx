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
	"errors"
	"net/netip"
	"testing"

	"github.com/shapeblue/mbx/internal/errkind"
)

type routeRunner struct {
	route string
	ran   int
}

func (r *routeRunner) Output(context.Context, string, ...string) (string, error) { return r.route, nil }

func (r *routeRunner) Run(context.Context, Command) error { r.ran++; return nil }

func TestRouteChecker(t *testing.T) {
	const (
		vpn    = "10.5.0.60 via 10.9.0.1 dev tun0 src 10.9.0.3 uid 1000 \\    cache"
		bridge = "10.5.0.60 dev virbr1 src 10.5.0.1 uid 1000 \\    cache"
	)
	for _, test := range []struct {
		name, route string
		command     Command
		fails       bool
	}{
		{"ssh over a VPN", vpn, SSH("10.5.0.60", "true"), true},
		{"copy over a VPN", vpn, SCP("10.5.0.60", "/tmp", "file"), true},
		{"ssh to a VM", bridge, SSH("10.5.0.60", "true"), false},
		{"another server", vpn, SSH("192.168.5.5", "true"), false},
		{"no route", "", SSH("10.5.0.60", "true"), false},
		{"another program", vpn, Command{Name: "docker", Args: []string{"root@10.5.0.60"}}, false},
	} {
		runner := &routeRunner{route: test.route}
		err := RouteChecker{runner, netip.MustParsePrefix("10.5.0.0/16")}.Run(context.Background(), test.command)
		if errors.Is(err, errkind.ErrConflict) != test.fails || (runner.ran == 0) != test.fails {
			t.Errorf("%s: got %v, ran %d", test.name, err, runner.ran)
		}
	}
}
