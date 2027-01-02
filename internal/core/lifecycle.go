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
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/shapeblue/mbx/internal/errkind"
	"github.com/shapeblue/mbx/internal/state"
)

// Start starts the VMs of an environment that are not running.
func (c *Core) Start(ctx context.Context, name string) error {
	env, release, err := c.use(name)
	if err != nil {
		return err
	}
	defer release()
	if err := c.checkEnvNetwork(ctx, env); err != nil {
		return err
	}
	if err := c.startStorageOf(ctx, env); err != nil {
		return err
	}
	return c.eachVM(ctx, name, func(vm state.VM, defined, running bool) error {
		if !defined {
			return fmt.Errorf("%w: VM %s", errkind.ErrNotFound, vm.Name)
		}
		if running {
			return nil
		}
		return c.startVM(ctx, vm)
	})
}

// Stop powers off the VMs of an environment.
func (c *Core) Stop(ctx context.Context, name string) error {
	_, release, err := c.use(name)
	if err != nil {
		return err
	}
	defer release()
	return c.eachVM(ctx, name, func(vm state.VM, _, running bool) error {
		if !running {
			return nil
		}
		return c.stopVM(ctx, vm)
	})
}

// Destruction is what Destroy would remove.
type Destruction struct {
	Env     string `json:"env"`
	VMs     []VM   `json:"vms"`
	Storage string `json:"storage,omitempty"`
	// Server is the storage server where it has something.
	Server string `json:"server,omitempty"`
}

// PlanDestroy changes nothing.
func (c *Core) PlanDestroy(ctx context.Context, name string) (Destruction, error) {
	plan := Destruction{Env: name, VMs: []VM{}}
	env, err := c.store.Get(name)
	if err != nil {
		return plan, err
	}
	plan.Server = env.Storage
	defined, err := c.vms(ctx, env)
	if err != nil {
		return plan, err
	}
	for _, vm := range env.VMs {
		if status := c.vmStatus(ctx, vm, defined); status.State != Missing {
			plan.VMs = append(plan.VMs, status)
		}
	}
	if storage := filepath.Join(c.nfsDir, name); exist([]string{storage}) {
		plan.Storage = storage
	}
	return plan, nil
}

// Destroy removes an environment with its VMs and storage. When a step fails the
// environment stays on the list, so that it can be called again.
func (c *Core) Destroy(ctx context.Context, name string) error {
	_, release, err := c.useFor(name, true)
	if err != nil {
		return err
	}
	defer release()
	return c.destroy(ctx, name)
}

func (c *Core) destroy(ctx context.Context, name string) error {
	if err := c.emptyStorage(ctx, name); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		c.logf("Warning: could not empty the storage from a VM: %v", err)
	}
	err := c.eachVM(ctx, name, func(vm state.VM, defined, running bool) error {
		if !defined {
			return nil
		}
		return c.removeVM(ctx, vm, running)
	})
	if err != nil {
		return err
	}
	env, err := c.store.Get(name)
	if err != nil {
		return err
	}
	if env.Hypervisor != "simulator" {
		if err := c.libvirt.RemovePool(ctx, name); err != nil {
			return err
		}
	}
	if env.Storage != "" {
		// Now nothing uses it any more
		if err := c.cleanStorage(ctx, env); err != nil {
			return err
		}
	}
	c.logf("Removing the storage of %s", name)
	storage := filepath.Join(c.nfsDir, name)
	if err := os.RemoveAll(storage); err != nil {
		if err := c.sudo(ctx, "rm", "-fr", storage); err != nil {
			return fmt.Errorf("%s has files of root, run this again in a terminal where sudo can ask for your password: %w", storage, err)
		}
	}
	return c.store.Remove(name)
}

// emptyStorage lets a running VM delete the files that the VMs made on the storage of
// the environment. They belong to root, so deleting them here would need sudo.
func (c *Core) emptyStorage(ctx context.Context, name string) error {
	env, err := c.store.Get(name)
	if err != nil {
		return nil // reported by the next step
	}
	storage := filepath.Join(c.nfsDir, name)
	if canRemove(storage) {
		return nil
	}
	defined, err := c.libvirt.VMs(ctx)
	if err != nil {
		return err
	}
	// The management server is the best one, as it has no VMs that use the storage
	var cleaner VM
	for _, vm := range append(env.With(state.Management), env.VMs...) {
		if defined[vm.Name] && cleaner.IP == "" {
			cleaner = c.vmStatus(ctx, vm, defined)
		}
	}
	if cleaner.IP == "" {
		return fmt.Errorf("no VM is running")
	}
	// Hosts would make new files
	for _, vm := range env.VMs {
		if vm.Name != cleaner.Name && defined[vm.Name] {
			c.logf("Stopping %s", vm.Name)
			if err := c.libvirt.StopVM(ctx, vm.Name); err != nil {
				return err
			}
		}
	}
	gateway, err := c.libvirt.Gateway(ctx)
	if err != nil {
		return err
	}
	c.logf("Emptying the storage of %s from %s", name, cleaner.Name)
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	return c.runScript(ctx, c.progress, cleaner.IP, `set -e
# The VM is deleted next, so nothing needs to end cleanly
systemctl stop --no-block cloudstack-management cloudstack-agent 2>/dev/null || true
systemctl kill -s KILL cloudstack-management cloudstack-agent 2>/dev/null || true
pkill -9 "qemu-(kvm|system)" || true
dir=$(mktemp -d)
mount -t nfs "$STORAGE" "$dir"
find "$dir" -mindepth 2 -delete || result=1
umount "$dir"
rmdir "$dir"
exit ${result:-0}
`, map[string]string{"STORAGE": gateway.String() + ":" + storage})
}

// canRemove tells whether all files in dir can be deleted without sudo.
func canRemove(dir string) bool {
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.IsDir() {
			return err
		}
		return syscall.Access(path, 7) // read, write and enter
	})
	return err == nil || errors.Is(err, fs.ErrNotExist)
}

// eachVM calls do for all VMs, also when it fails for one of them.
func (c *Core) eachVM(ctx context.Context, name string, do func(vm state.VM, defined, running bool) error) error {
	env, err := c.store.Get(name)
	if err != nil {
		return err
	}
	vms, err := c.vms(ctx, env)
	if err != nil {
		return err
	}
	var errs []error
	for _, vm := range env.VMs {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		running, defined := vms[vm.Name]
		errs = append(errs, do(vm, defined, running))
	}
	return errors.Join(errs...)
}
