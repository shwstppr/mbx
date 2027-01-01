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
	"slices"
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

// CloneVM makes a new VM from a stopped one, with its disk in the file disk.
func (l Libvirt) CloneVM(ctx context.Context, original, name, disk, memory string) error {
	_, err := l.Runner.Output(ctx, "virt-clone", "--connect", l.URI, "--original", original,
		"--name", name, "--file", disk, "--check", "all=off")
	if err != nil {
		return err
	}
	if err := l.virsh(ctx, "setmaxmem", name, memory, "--config"); err != nil {
		return err
	}
	// Without this the VM gets no more than its template has
	return l.virsh(ctx, "setmem", name, memory, "--config")
}

// StartVM starts a VM that is not running.
func (l Libvirt) StartVM(ctx context.Context, name string) error {
	return l.virsh(ctx, "start", name)
}

// StopVM powers off a running VM.
func (l Libvirt) StopVM(ctx context.Context, name string) error {
	return l.virsh(ctx, "destroy", name)
}

// UndefineVM removes a stopped VM, but not its disks.
func (l Libvirt) UndefineVM(ctx context.Context, name string) error {
	return l.virsh(ctx, "undefine", name, "--nvram", "--snapshots-metadata")
}

// RemovePool removes a storage pool, but not its files, if there is one.
func (l Libvirt) RemovePool(ctx context.Context, name string) error {
	for _, step := range []struct {
		action string
		list   []string
	}{
		{"pool-destroy", []string{"pool-list", "--name"}}, // only active pools
		{"pool-undefine", []string{"pool-list", "--name", "--all"}},
	} {
		out, err := l.Runner.Output(ctx, "virsh", append([]string{"-c", l.URI}, step.list...)...)
		if err != nil {
			return err
		}
		if !slices.Contains(strings.Fields(out), name) {
			continue
		}
		if err := l.virsh(ctx, step.action, name); err != nil {
			return err
		}
	}
	return nil
}

func (l Libvirt) virsh(ctx context.Context, args ...string) error {
	_, err := l.Runner.Output(ctx, "virsh", append([]string{"-c", l.URI}, args...)...)
	return err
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
