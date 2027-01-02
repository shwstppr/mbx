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
	"net/netip"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/shapeblue/mbx/internal/state"
)

const templatePrefix = "mbxt-"

// VM states.
const (
	Running = "running"
	Stopped = "stopped"
	Missing = "missing"
	Unknown = "unknown"
)

// VM is a VM of an environment as it is now.
type VM struct {
	Name  string       `json:"name"`
	Roles []state.Role `json:"roles,omitempty"`
	State string       `json:"state"`
	IP    string       `json:"ip,omitempty"`
	URL   string       `json:"url,omitempty"`
}

// EnvStatus is an environment with its VMs as they are now.
type EnvStatus struct {
	state.Env
	// InUse is set while a command of mbx uses it.
	InUse bool `json:"in_use,omitempty"`
	VMs   []VM `json:"vms"`
}

// Listing is the result of List.
type Listing struct {
	Envs      []EnvStatus `json:"envs"`
	Templates []string    `json:"templates"`
}

// List returns all environments and the templates that are available.
func (c *Core) List(ctx context.Context) (*Listing, error) {
	envs, err := c.store.List()
	if err != nil {
		return nil, err
	}
	defined, err := c.libvirt.VMs(ctx)
	if err != nil {
		return nil, err
	}

	// Docker is not needed on a machine without such environments
	all, err := c.vms(ctx, envs...)
	if err != nil {
		return nil, err
	}

	listing := &Listing{Envs: make([]EnvStatus, len(envs)), Templates: []string{}}
	for name := range defined {
		if strings.HasPrefix(name, templatePrefix) {
			listing.Templates = append(listing.Templates, name)
		}
	}
	sort.Strings(listing.Templates)

	var wg sync.WaitGroup
	for i, env := range envs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			listing.Envs[i] = c.envStatus(ctx, env, all)
		}()
	}
	wg.Wait()
	return listing, ctx.Err()
}

func (c *Core) envStatus(ctx context.Context, env state.Env, defined map[string]bool) EnvStatus {
	status := EnvStatus{Env: env, InUse: c.store.InUse(env.Name), VMs: []VM{}}
	for _, envVM := range env.VMs {
		name := envVM.Name
		vm := c.vmStatus(ctx, envVM, defined)
		status.VMs = append(status.VMs, vm)
		// vCenter is a nested VM on the first ESXi host
		if env.Hypervisor == "vmw" && strings.HasSuffix(name, "-host1") && vm.State == Running {
			status.VMs = append(status.VMs, c.vcenterStatus(ctx, env.Name+"-vcsvr", name))
		}
	}
	return status
}

var guestIP = regexp.MustCompile(`ipAddress = "([0-9.]+)"`)

func (c *Core) vcenterStatus(ctx context.Context, name, host string) VM {
	vm := VM{Name: name, State: Unknown}
	out, err := c.runner.Output(ctx, "sshpass", "-p", "P@ssword123", "ssh",
		"-o", "ConnectTimeout=1", "-o", "UserKnownHostsFile=/dev/null",
		"-o", "StrictHostKeyChecking=no", "-o", "LogLevel=ERROR",
		"root@"+host, "vim-cmd vmsvc/get.guest 1")
	if err != nil {
		return vm
	}
	if match := guestIP.FindStringSubmatch(out); match != nil {
		vm.State, vm.IP, vm.URL = Running, match[1], "https://"+match[1]+"/"
	}
	return vm
}

// Address returns the IP address of a VM, or host itself when that is no known VM.
func (c *Core) Address(ctx context.Context, host string) string {
	if _, err := netip.ParseAddr(host); err != nil {
		if ip := c.libvirt.IP(ctx, host); ip != "" {
			return ip
		}
	}
	return host
}

func (c *Core) vmStatus(ctx context.Context, envVM state.VM, defined map[string]bool) VM {
	vm := VM{Name: envVM.Name, Roles: envVM.Roles, State: Missing}
	running, ok := defined[vm.Name]
	if !ok {
		return vm
	}
	if !running {
		vm.State = Stopped
		return vm
	}
	vm.State = Running
	vm.IP = c.addressOf(ctx, envVM)
	if vm.IP != "" && envVM.Has(state.Management) {
		vm.URL = "http://" + vm.IP + ":8080/client"
	}
	return vm
}
