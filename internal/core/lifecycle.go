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
	"os"
	"path/filepath"

	"github.com/shapeblue/mbx/internal/errkind"
)

// Start starts the VMs of an environment that are not running.
func (c *Core) Start(ctx context.Context, name string) error {
	return c.eachVM(ctx, name, func(vm string, defined, running bool) error {
		if !defined {
			return fmt.Errorf("%w: VM %s", errkind.ErrNotFound, vm)
		}
		if running {
			return nil
		}
		c.logf("Starting %s", vm)
		return c.libvirt.StartVM(ctx, vm)
	})
}

// Stop powers off the VMs of an environment.
func (c *Core) Stop(ctx context.Context, name string) error {
	return c.eachVM(ctx, name, func(vm string, _, running bool) error {
		if !running {
			return nil
		}
		c.logf("Stopping %s", vm)
		return c.libvirt.StopVM(ctx, vm)
	})
}

// Destroy removes an environment with its VMs and storage. When a step fails the
// environment stays on the list, so that it can be called again.
func (c *Core) Destroy(ctx context.Context, name string) error {
	err := c.eachVM(ctx, name, func(vm string, defined, running bool) error {
		if !defined {
			return nil
		}
		c.logf("Removing %s", vm)
		if running {
			if err := c.libvirt.StopVM(ctx, vm); err != nil {
				return err
			}
		}
		return c.libvirt.UndefineVM(ctx, vm)
	})
	if err != nil {
		return err
	}
	if err := c.libvirt.RemovePool(ctx, name); err != nil {
		return err
	}
	c.logf("Removing the storage of %s", name)
	storage := filepath.Join(c.nfsDir, name)
	if _, err := os.Lstat(storage); err == nil {
		// Its files belong to the users of the VMs
		if err := c.sudo(ctx, "rm", "-fr", storage); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return c.store.Remove(name)
}

// eachVM calls do for all VMs, also when it fails for one of them.
func (c *Core) eachVM(ctx context.Context, name string, do func(vm string, defined, running bool) error) error {
	env, err := c.store.Get(name)
	if err != nil {
		return err
	}
	vms, err := c.libvirt.VMs(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, vm := range env.VMs {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		running, defined := vms[vm]
		errs = append(errs, do(vm, defined, running))
	}
	return errors.Join(errs...)
}
