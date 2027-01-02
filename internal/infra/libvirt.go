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
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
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

// AddDisk gives a VM an empty disk in a new file. It is /dev/vdb there.
func (l Libvirt) AddDisk(ctx context.Context, vm, file string, sizeGB int, running bool) error {
	if _, err := l.Runner.Output(ctx, "qemu-img", "create", "-q", "-f", "qcow2", file, strconv.Itoa(sizeGB)+"G"); err != nil {
		return err
	}
	args := []string{"attach-disk", vm, file, "vdb", "--driver", "qemu", "--subdriver", "qcow2", "--targetbus", "virtio", "--config"}
	if running {
		args = append(args, "--live")
	}
	return l.virsh(ctx, args...)
}

var macAddress = regexp.MustCompile(`(?i)\b(?:[0-9a-f]{2}:){5}[0-9a-f]{2}\b`)

// MAC returns the MAC address of the first network card of a VM.
func (l Libvirt) MAC(ctx context.Context, vm string) (string, error) {
	out, err := l.Runner.Output(ctx, "virsh", "-c", l.URI, "domiflist", vm)
	if err != nil {
		return "", err
	}
	mac := macAddress.FindString(out)
	if mac == "" {
		return "", fmt.Errorf("VM %s has no network card", vm)
	}
	return mac, nil
}

// StartVM starts a VM that is not running.
func (l Libvirt) StartVM(ctx context.Context, name string) error {
	return l.virsh(ctx, "start", name)
}

// StopVM powers off a running VM.
func (l Libvirt) StopVM(ctx context.Context, name string) error {
	return l.virsh(ctx, "destroy", name)
}

// ShutDownVM lets a running VM end cleanly, and powers it off when it takes too long.
func (l Libvirt) ShutDownVM(ctx context.Context, name string, limit time.Duration) error {
	if err := l.virsh(ctx, "shutdown", name); err != nil {
		return err
	}
	for end := time.Now().Add(limit); time.Now().Before(end); {
		vms, err := l.VMs(ctx)
		if err != nil || !vms[name] {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
	return l.StopVM(ctx, name)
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

// IP returns the IP address of a VM, or "" if it has none yet. It uses getent because
// Go's own resolver may not use the libvirt modules in nsswitch.conf. Machines without
// those modules get the address from the DHCP leases.
func (l Libvirt) IP(ctx context.Context, vm string) string {
	if out, err := l.Runner.Output(ctx, "getent", "hosts", vm); err == nil {
		if fields := strings.Fields(out); len(fields) > 0 {
			return fields[0]
		}
	}
	out, err := l.Runner.Output(ctx, "virsh", "-c", l.URI, "domiflist", vm)
	if err != nil {
		return ""
	}
	leases, err := l.Leases(ctx)
	if err != nil {
		return ""
	}
	interfaces := strings.Fields(strings.ToLower(out))
	for _, lease := range leases {
		if slices.Contains(interfaces, strings.ToLower(lease.MAC)) {
			return lease.IP.String()
		}
	}
	return ""
}

// HasNetwork returns whether the network is defined, and whether it is active.
func (l Libvirt) HasNetwork(ctx context.Context) (defined, active bool, err error) {
	all, err := l.Runner.Output(ctx, "virsh", "-c", l.URI, "net-list", "--name", "--all")
	if err != nil {
		return false, false, err
	}
	running, err := l.Runner.Output(ctx, "virsh", "-c", l.URI, "net-list", "--name")
	return slices.Contains(strings.Fields(all), Network), slices.Contains(strings.Fields(running), Network), err
}

// StartNetwork starts the network, now and when the machine boots.
func (l Libvirt) StartNetwork(ctx context.Context) error {
	if err := l.virsh(ctx, "net-start", Network); err != nil {
		return err
	}
	return l.virsh(ctx, "net-autostart", Network)
}

// DefineNetwork makes the network from an XML file.
func (l Libvirt) DefineNetwork(ctx context.Context, file string) error {
	return l.virsh(ctx, "net-define", file)
}

// UndefineNetwork removes the network when it is not active.
func (l Libvirt) UndefineNetwork(ctx context.Context) error {
	return l.virsh(ctx, "net-undefine", Network)
}

// DefineVM makes a VM from an XML file, or changes it.
func (l Libvirt) DefineVM(ctx context.Context, file string) error {
	return l.virsh(ctx, "define", file)
}

// Disks returns the files of the disks of a VM.
func (l Libvirt) Disks(ctx context.Context, vm string) ([]string, error) {
	out, err := l.Runner.Output(ctx, "virsh", "-c", l.URI, "domblklist", vm)
	if err != nil {
		return nil, err
	}
	files := []string{}
	for _, line := range strings.Split(out, "\n") {
		if i := strings.Index(line, "/"); i >= 0 {
			files = append(files, strings.TrimSpace(line[i:]))
		}
	}
	return files, nil
}
