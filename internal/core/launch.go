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
	"fmt"
	"path/filepath"
	"time"

	"github.com/shapeblue/mbx/internal/cloudstack"
	"github.com/shapeblue/mbx/internal/errkind"
	"github.com/shapeblue/mbx/internal/guest"
	"github.com/shapeblue/mbx/internal/infra"
	"github.com/shapeblue/mbx/internal/state"
)

// zoneMaker makes the zones of an environment. Tests replace it.
type zoneMaker interface {
	WaitForAPI(ctx context.Context, limit time.Duration) error
	ChangeSettings(ctx context.Context, config *cloudstack.Config) error
	Launch(ctx context.Context, config *cloudstack.Config) error
	AddPools(pools []cloudstack.Storage) (bool, error)
}

// Env returns an environment.
func (c *Core) Env(name string) (state.Env, error) {
	return c.store.Get(name)
}

// Launch creates the zone of an environment, and waits until it can be used. It
// returns the management server with its address.
func (c *Core) Launch(ctx context.Context, name string) (VM, error) {
	env, release, err := c.use(name)
	if err != nil {
		return VM{}, err
	}
	defer release()
	servers := env.With(state.Management)
	if (env.Hypervisor != "kvm" && env.Hypervisor != "simulator") || len(servers) == 0 {
		return VM{}, fmt.Errorf("%w: only KVM and simulator environments with a management server can be launched", errkind.ErrUsage)
	}
	if env.Status == state.Deploying || env.Status == state.Failed {
		return VM{}, fmt.Errorf("%w: environment %s is %s", errkind.ErrConflict, name, env.Status)
	}
	if env.Hypervisor == "simulator" {
		return c.launchSimulator(ctx, env)
	}
	// Not checked sooner, as people can change this file before they launch
	configFile := c.store.Path(name, "marvin.cfg")
	config, err := cloudstack.ReadConfig(configFile)
	if err != nil {
		return VM{}, err
	}
	if err := c.startStorageOf(ctx, env); err != nil {
		return VM{}, errkind.AtStep(err, "check the storage server")
	}
	defined, err := c.libvirt.VMs(ctx)
	if err != nil {
		return VM{}, err
	}
	server := c.vmStatus(ctx, servers[0], defined)
	if server.IP == "" {
		return server, errkind.WithFix(fmt.Errorf("%w: %s is not running", errkind.ErrConflict, server.Name), "run 'mbx start "+name+"'")
	}

	others := []VM{}
	for _, vm := range servers[1:] {
		other := c.vmStatus(ctx, vm, defined)
		if other.IP == "" {
			return server, errkind.WithFix(fmt.Errorf("%w: %s is not running", errkind.ErrConflict, other.Name), "run 'mbx start "+name+"'")
		}
		others = append(others, other)
	}

	if err := c.CheckRoute(ctx, server.IP); err != nil {
		return server, err
	}
	zones := c.newZoneMaker("http://" + server.IP + ":8096/client/api")
	if err := zones.WaitForAPI(ctx, 10*time.Minute); err != nil {
		return server, errkind.AtStep(err, "wait for the management server")
	}
	if err := zones.ChangeSettings(ctx, config); err != nil {
		return server, errkind.AtStep(err, "change the global settings")
	}
	// CloudStack reads many settings only when it starts
	err = inParallel(ctx, len(servers), func(ctx context.Context, i int) error {
		ip := append([]VM{server}, others...)[i].IP
		if err := c.runScript(ctx, c.hostOutput(ip), ip, "systemctl restart cloudstack-management", nil); err != nil {
			return errkind.AtStep(err, "restart the management server")
		}
		return c.waitForManagement(ctx, ip)
	})
	if err != nil {
		return server, err
	}
	if err := zones.WaitForAPI(ctx, 10*time.Minute); err != nil {
		return server, errkind.AtStep(err, "wait for the management server")
	}
	output := &prefixWriter{prefix: server.Name + ": ", w: c.progress}
	// The system VMs have little to do here
	prepare := `set -ex
systemctl start cloudstack-usage
mysql -u root --execute="UPDATE cloud.service_offering SET ram_size=512 WHERE vm_type='consoleproxy';"
mkdir -p /marvin
`
	if err := c.runScript(ctx, output, server.IP, prepare, nil); err != nil {
		return server, err
	}
	if err := c.seedSystemVMTemplate(ctx, output, server.IP); err != nil {
		return server, errkind.AtStep(err, "copy the system VM template")
	}
	err = inParallel(ctx, len(others), func(ctx context.Context, i int) error {
		return c.seedSystemVMTemplate(ctx, c.hostOutput(others[i].IP), others[i].IP)
	})
	if err != nil {
		return server, err
	}
	err = inParallel(ctx, 2, func(ctx context.Context, i int) error {
		if i == 0 {
			return errkind.AtStep(zones.Launch(ctx, config), "create the zone")
		}
		// The zone works without it, so this is no reason to fail
		if err := c.installMarvin(ctx, output, guest.Named(servers[0].OS), server.IP, configFile); err != nil && ctx.Err() == nil {
			c.logf("Warning: could not install Marvin, so its tests cannot be run: %v", err)
		}
		return nil
	})
	if err != nil {
		return server, err
	}
	return server, c.launched(name)
}

func (c *Core) launched(name string) error {
	return c.store.Update(name, func(env *state.Env) { env.Status = state.Launched })
}

func (c *Core) installMarvin(ctx context.Context, output *prefixWriter, system guest.System, host, configFile string) error {
	scp := infra.SCP(host, "/marvin/", configFile,
		filepath.Join(c.root, "files", "smoketests.sh"), filepath.Join(c.root, "files", "result.py"))
	scp.Output = output
	if err := c.runner.Run(ctx, scp); err != nil {
		return err
	}
	return c.runScript(ctx, output, host, system.Marvin, nil)
}
