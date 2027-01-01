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
	"strings"
)

// Libvirt manages VMs through virsh.
type Libvirt struct {
	Runner Runner
	URI    string
}

// VMs returns whether each defined VM is running, by name.
func (l Libvirt) VMs(ctx context.Context) (map[string]bool, error) {
	vms := map[string]bool{}
	for _, state := range []struct {
		option  string
		running bool
	}{{"--all", false}, {"--state-running", true}} {
		out, err := l.Runner.Output(ctx, "virsh", "-c", l.URI, "list", "--name", state.option)
		if err != nil {
			return nil, err
		}
		for _, name := range strings.Fields(out) {
			vms[name] = state.running
		}
	}
	return vms, nil
}

// LookupIP returns the IP address of a VM, or "" if it has none yet. It uses getent
// because Go's own resolver may not use the libvirt modules in nsswitch.conf.
func LookupIP(ctx context.Context, runner Runner, host string) string {
	out, err := runner.Output(ctx, "getent", "hosts", host)
	if err != nil {
		return ""
	}
	if fields := strings.Fields(out); len(fields) > 0 {
		return fields[0]
	}
	return ""
}
