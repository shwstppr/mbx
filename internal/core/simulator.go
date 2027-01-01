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
	"regexp"
	"strings"
	"time"

	"github.com/shapeblue/mbx/internal/errkind"
	"github.com/shapeblue/mbx/internal/infra"
	"github.com/shapeblue/mbx/internal/state"
)

// Simulator environments run a build in a container, with hosts that do not exist.
const Simulator DeployType = "simulator"

const (
	simulatorDistro = "simulator"
	// simulatorImage has all but CloudStack. It is the one of the PR previews of
	// CloudStack (apache/cloudstack#15175), and gets a build at /artifacts.
	simulatorImage = "ghcr.io/shwstppr/cloudstack-pr-preview-runner:main"
	// envLabel is on all containers that mbx runs as part of an environment.
	envLabel = "mbx.env"
)

var (
	simulatorJar = filepath.Join("client", "target", "cloud-client-ui-*.jar")
	validZone    = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
)

// findSimulatorBuild checks the build of an environment, like findPackages.
func findSimulatorBuild(repo, zone string) (string, error) {
	if !validZone.MatchString(zone) {
		return "", fmt.Errorf("%w: invalid zone %q", errkind.ErrUsage, zone)
	}
	for _, dir := range []string{repo, filepath.Join(repo, simulatorDistro)} {
		if jars, err := filepath.Glob(filepath.Join(dir, simulatorJar)); err != nil || len(jars) == 0 {
			continue
		}
		if _, err := os.Stat(simulatorZone(dir, zone)); err != nil {
			return "", fmt.Errorf("%w: the build has no zone %q", errkind.ErrNotFound, zone)
		}
		return dir, nil
	}
	return "", errkind.WithFix(fmt.Errorf("%w: no simulator build in %q", errkind.ErrNotFound, repo), "make one with 'mbx package --distro simulator'")
}

func simulatorZone(dir, zone string) string {
	return filepath.Join(dir, "setup", "dev", zone+".cfg")
}

func (c *Core) deploySimulator(ctx context.Context, options DeployOptions) (env state.Env, err error) {
	if err := options.check(); err != nil {
		return env, err
	}
	build, err := findSimulatorBuild(options.Repo, options.Zone)
	if err != nil {
		return env, err
	}
	id, err := randomID()
	if err != nil {
		return env, err
	}
	env = state.Env{Kind: "qa", Hypervisor: "simulator", Status: state.Deploying, Repo: options.Repo}
	env, err = c.store.Create(env, nil, func(env *state.Env) {
		env.Name = fmt.Sprintf("qa%d-%s-%s-sim", env.Slot, options.Name, id)
		for _, m := range options.machines(env.Name) {
			env.VMs = append(env.VMs, m.VM)
		}
	})
	if err != nil {
		return env, err
	}
	c.logf("Building environment %s", env.Name)
	defer func() { err = c.deployed(&env, err) }()

	// A copy, as a new build replaces the old one
	dir := c.store.Path(env.Name, "build")
	if err := c.stream(ctx, infra.Command{Name: "cp", Args: []string{"-a", "--reflink=auto", build, dir}}); err != nil {
		return env, errkind.AtStep(err, "copy the build")
	}
	zone, err := os.ReadFile(simulatorZone(build, options.Zone))
	if err != nil {
		return env, err
	}
	if err := os.WriteFile(c.store.Path(env.Name, "marvin.cfg"), zone, 0o664); err != nil {
		return env, err
	}
	name := env.VMs[0].Name
	// The ID of a management server is from its MAC address, which must not change later
	err = c.docker(ctx, "run", "-d", "--name", name, "--hostname", name, "--label", envLabel+"="+env.Name,
		"--mac-address", fmt.Sprintf("02:6d:62:78:00:%02x", env.Slot), "-v", dir+":/artifacts:ro",
		"-e", "DEPLOY_ZONE=false", simulatorImage)
	if err != nil {
		return env, errkind.AtStep(err, "start the container")
	}
	_, err = c.waitForSimulator(ctx, env.VMs[0])
	return env, errkind.AtStep(err, "start the management server")
}

// waitForSimulator waits for the API, and fails at once when the container stops.
func (c *Core) waitForSimulator(ctx context.Context, vm state.VM) (VM, error) {
	status := VM{Name: vm.Name}
	containers, err := c.containers(ctx)
	if err != nil {
		return status, err
	}
	if status = c.vmStatus(ctx, vm, containers); status.IP == "" {
		return status, fmt.Errorf("%s is not running, its log is in 'docker logs %[1]s'", vm.Name)
	}
	c.logf("Waiting for the management server of %s", vm.Name)
	waiting, cancel := context.WithCancelCause(ctx)
	done := make(chan struct{})
	defer func() { cancel(nil); <-done }()
	go func() {
		defer close(done)
		if _, err := c.runner.Output(waiting, "docker", "wait", vm.Name); err == nil {
			cancel(fmt.Errorf("%s stopped, its log is in 'docker logs %[1]s'", vm.Name))
		}
	}()
	if err := c.newZoneMaker("http://"+status.IP+":8096/client/api").WaitForAPI(waiting, 10*time.Minute); err != nil {
		if cause := context.Cause(waiting); cause != nil {
			return status, cause
		}
		return status, err
	}
	c.logf("%s is ready at %s", vm.Name, status.URL)
	return status, nil
}

func (c *Core) launchSimulator(ctx context.Context, env state.Env) (VM, error) {
	if env.Status == state.Launched {
		return VM{}, fmt.Errorf("%w: environment %s has a zone already", errkind.ErrConflict, env.Name)
	}
	server, err := c.waitForSimulator(ctx, env.VMs[0])
	if err != nil {
		return server, err
	}
	if err := c.docker(ctx, "cp", c.store.Path(env.Name, "marvin.cfg"), server.Name+":/root/marvin.cfg"); err != nil {
		return server, err
	}
	// Marvin logs to the directory that it runs in
	err = c.docker(ctx, "exec", "-w", "/root", server.Name, "python3", "-m", "marvin.deployDataCenter", "-i", "/root/marvin.cfg")
	if err != nil {
		return server, errkind.AtStep(err, "create the zone")
	}
	env.Status = state.Launched
	return server, c.store.Save(env)
}

// containers returns the containers of all environments, and whether they run.
func (c *Core) containers(ctx context.Context) (map[string]bool, error) {
	out, err := c.runner.Output(ctx, "docker", "ps", "-a", "--filter", "label="+envLabel, "--format", "{{.Names}} {{.State}}")
	if err != nil {
		return nil, err
	}
	containers := map[string]bool{}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if name, status, ok := strings.Cut(line, " "); ok {
			containers[name] = status == "running"
		}
	}
	return containers, nil
}

// vms returns what exists of the VMs and containers of environments, and whether they
// run. It asks libvirt and docker only when an environment needs them.
func (c *Core) vms(ctx context.Context, envs ...state.Env) (map[string]bool, error) {
	all := map[string]bool{}
	var inVMs, inContainers bool
	for _, env := range envs {
		for _, vm := range env.VMs {
			inVMs = inVMs || !vm.Container
			inContainers = inContainers || vm.Container
		}
	}
	for _, source := range []struct {
		needed bool
		get    func(context.Context) (map[string]bool, error)
	}{{inVMs, c.libvirt.VMs}, {inContainers, c.containers}} {
		if !source.needed {
			continue
		}
		found, err := source.get(ctx)
		if err != nil {
			return nil, err
		}
		for name, running := range found {
			all[name] = running
		}
	}
	return all, nil
}

func (c *Core) addressOf(ctx context.Context, vm state.VM) string {
	if !vm.Container {
		return c.libvirt.IP(ctx, vm.Name)
	}
	out, err := c.runner.Output(ctx, "docker", "inspect", "-f", "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}", vm.Name)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

func (c *Core) startVM(ctx context.Context, vm state.VM) error {
	c.logf("Starting %s", vm.Name)
	if vm.Container {
		return c.docker(ctx, "start", vm.Name)
	}
	return c.libvirt.StartVM(ctx, vm.Name)
}

func (c *Core) stopVM(ctx context.Context, vm state.VM) error {
	c.logf("Stopping %s", vm.Name)
	if vm.Container {
		return c.docker(ctx, "stop", vm.Name)
	}
	return c.libvirt.StopVM(ctx, vm.Name)
}

func (c *Core) removeVM(ctx context.Context, vm state.VM, running bool) error {
	c.logf("Removing %s", vm.Name)
	if vm.Container {
		return c.docker(ctx, "rm", "-f", "-v", vm.Name)
	}
	if running {
		if err := c.libvirt.StopVM(ctx, vm.Name); err != nil {
			return err
		}
	}
	return c.libvirt.UndefineVM(ctx, vm.Name)
}

// simulatorPackages checks a simulator build, and returns the names of its jars.
func simulatorPackages(dir string) ([]string, error) {
	jars, err := filepath.Glob(filepath.Join(dir, simulatorJar))
	if err != nil {
		return nil, err
	}
	if len(jars) == 0 {
		return nil, errors.New("the build finished but made no management server")
	}
	for i := range jars {
		jars[i] = filepath.Base(jars[i])
	}
	return jars, nil
}
