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
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/shapeblue/mbx/internal/errkind"
	"github.com/shapeblue/mbx/internal/guest"
	"github.com/shapeblue/mbx/internal/infra"
	"github.com/shapeblue/mbx/internal/state"
)

// DeployOptions says what environment to make.
type DeployOptions struct {
	Name         string
	Type         DeployType
	MgmtTemplate string
	HostTemplate string
	// Repo is the URL of a package repository, or the directory of a local build.
	Repo  string
	Hosts int
}

// DeployType is the kind of environment to make.
type DeployType string

const (
	// Standard has a management server and hosts.
	Standard DeployType = "standard"
	// AllInOne has everything in one VM, its storage too.
	AllInOne DeployType = "all-in-one"
	// Dev has no management server, as that runs from source.
	Dev DeployType = "dev"
)

// envName is for a part of host names, which can have 63 characters.
var envName = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,30}[A-Za-z0-9])?$`)

// IsKVM returns whether Deploy can use a host template. mbx-legacy has the others.
func IsKVM(template string) bool {
	return strings.HasPrefix(template, templatePrefix+"kvm-") && !strings.HasSuffix(template, "-el7")
}

func (o DeployOptions) check() error {
	switch {
	case !envName.MatchString(o.Name):
		return fmt.Errorf("%w: name %q must have only letters, digits and dashes, 32 at most", errkind.ErrUsage, o.Name)
	case o.Type != Standard && o.Type != AllInOne && o.Type != Dev:
		return fmt.Errorf("%w: unknown environment type %q", errkind.ErrUsage, o.Type)
	case o.Type != Standard && o.Hosts != 1:
		return fmt.Errorf("%w: %s environments have one host", errkind.ErrUsage, o.Type)
	case o.Hosts < 1 || o.Hosts > 2:
		return fmt.Errorf("%w: only 1 or 2 hosts are supported", errkind.ErrUsage)
	case !IsKVM(o.HostTemplate):
		return fmt.Errorf("%w: template %q is not supported", errkind.ErrUsage, o.HostTemplate)
	}
	return nil
}

// machine is how to make a VM.
type machine struct {
	state.VM
	template string
	memoryGB int
}

// machines lists the VMs of the environment called env.
func (o DeployOptions) machines(env string) []machine {
	if o.Type == AllInOne {
		roles := []state.Role{state.Management, state.Storage, state.Host}
		return []machine{{state.VM{Name: env + "-box1", Roles: roles}, o.HostTemplate, 12}}
	}
	list := []machine{}
	if o.Type == Standard {
		list = append(list, machine{state.VM{Name: env + "-mgmt1", Roles: []state.Role{state.Management}}, o.MgmtTemplate, 4})
	}
	for i := range o.Hosts {
		list = append(list, machine{state.VM{Name: fmt.Sprintf("%s-host%d", env, i+1), Roles: []state.Role{state.Host}}, o.HostTemplate, 8})
	}
	return list
}

// Deploy makes an environment and installs CloudStack on it. After a failure the
// environment is kept, to see what is wrong, and must be destroyed.
func (c *Core) Deploy(ctx context.Context, options DeployOptions) (env state.Env, err error) {
	if err := options.check(); err != nil {
		return env, err
	}
	system := guest.EL
	var source packageSource
	if options.Type != Dev {
		if source, err = findPackages(options.Repo, system); err != nil {
			return env, err
		}
	}
	gateway, err := c.libvirt.Gateway(ctx)
	if err != nil {
		return env, err
	}
	defined, err := c.libvirt.VMs(ctx)
	if err != nil {
		return env, err
	}
	for _, m := range options.machines("") {
		if running, ok := defined[m.template]; !ok {
			return env, fmt.Errorf("%w: template %q, run 'mbx list' to see them", errkind.ErrNotFound, m.template)
		} else if running {
			return env, fmt.Errorf("%w: template %s is running, stop it first", errkind.ErrConflict, m.template)
		}
	}

	random := make([]byte, 4)
	if _, err := rand.Read(random); err != nil {
		return env, err
	}
	var machines []machine
	env = state.Env{Kind: "qa", Hypervisor: "kvm", Status: state.Deploying, Repo: options.Repo}
	if options.Type == Dev {
		env.Kind, env.Repo = "dev", ""
	}
	env, err = c.store.Create(env, slotsOf(defined), func(env *state.Env) {
		env.Name = fmt.Sprintf("%s%d-%s-%s-kvm", env.Kind, env.Slot, options.Name, hex.EncodeToString(random))
		machines = options.machines(env.Name)
		for _, m := range machines {
			env.VMs = append(env.VMs, m.VM)
		}
	})
	if err != nil {
		return env, err
	}
	c.logf("Building environment %s", env.Name)
	defer func() {
		env.Status = state.Deployed
		if err != nil {
			env.Status = state.Failed
			err = fmt.Errorf("%w (environment %s was kept, remove it with 'mbx destroy')", err, env.Name)
		}
		err = errors.Join(err, c.store.Save(env))
	}()

	c.warnAboutMemory(machines)
	if len(env.With(state.Storage)) == 0 {
		for _, dir := range []string{"primary1", "primary2", "secondary"} {
			if err := os.MkdirAll(filepath.Join(c.nfsDir, env.Name, dir), 0o775); err != nil {
				return env, err
			}
		}
	}
	addresses := make([]string, len(machines))
	err = inParallel(ctx, len(machines), func(ctx context.Context, i int) error {
		m := machines[i]
		if err := c.createVM(ctx, env, m); err != nil {
			return fmt.Errorf("%s: %w", m.Name, err)
		}
		var err error
		if addresses[i], err = c.waitForVM(ctx, m.Name); err != nil {
			return err
		}
		if err := c.setUp(ctx, m.VM, addresses[i], system, source); err != nil {
			return fmt.Errorf("setting up %s: %w", m.Name, err)
		}
		c.logf("%s is ready", m.Name)
		return nil
	})
	if err != nil {
		return env, err
	}

	hosts := []string{}
	storage := nfsExport{host: gateway.String(), dir: filepath.Join(c.nfsDir, env.Name)}
	for i, m := range machines {
		if m.Has(state.Storage) {
			storage = nfsExport{host: addresses[i], dir: storageDir}
		}
		if m.Has(state.Host) {
			hosts = append(hosts, addresses[i])
		}
	}
	return env, c.writeMarvinConfig(env, network{gateway: gateway, slot: env.Slot}, hosts, storage)
}

// EnvFile returns the path of a file of an environment.
func (c *Core) EnvFile(env, file string) string {
	return c.store.Path(env, file)
}

func (c *Core) createVM(ctx context.Context, env state.Env, m machine) error {
	c.logf("Creating %s from %s", m.Name, m.template)
	disk := c.store.Path(env.Name, m.Name+".qcow2")
	// virt-clone makes a storage pool for the directory, and fails if another one does too
	c.cloning.Lock()
	err := c.libvirt.CloneVM(ctx, m.template, m.Name, disk, strconv.Itoa(m.memoryGB)+"G")
	c.cloning.Unlock()
	if err != nil {
		return err
	}
	return c.libvirt.StartVM(ctx, m.Name)
}

// setUp installs what the roles of a VM need, in the order management server, storage, host.
func (c *Core) setUp(ctx context.Context, vm state.VM, ip string, system guest.System, source packageSource) error {
	output := &prefixWriter{prefix: vm.Name + ": ", w: c.progress}
	if err := c.copyPackages(ctx, output, ip, source); err != nil {
		return err
	}
	variables := map[string]string{"VM_NAME": vm.Name, "VM_IP": ip, "REPO": source.url, "STORAGE_DIR": storageDir, "RESERVED_MB": "512"}
	if vm.Has(state.Management) {
		variables["RESERVED_MB"] = "5120" // what the management server and database can use
	}
	scripts := []string{system.Prepare}
	if vm.Has(state.Management) {
		scripts = append(scripts, system.Management)
	}
	if vm.Has(state.Storage) {
		scripts = append(scripts, system.Storage)
	}
	if vm.Has(state.Host) {
		if source.url == "" {
			scripts = append(scripts, system.DevHost)
		} else {
			scripts = append(scripts, system.KVMHost)
		}
	}
	for _, script := range scripts {
		if err := c.runScript(ctx, output, ip, script, variables); err != nil {
			return err
		}
	}
	return nil
}

func (c *Core) runScript(ctx context.Context, output io.Writer, host, script string, variables map[string]string) error {
	args := []string{}
	for name, value := range variables {
		args = append(args, name+"="+infra.Quote(value))
	}
	ssh := infra.SSH(host, append(args, "bash -s")...)
	ssh.Stdin, ssh.Output = strings.NewReader(script), output
	return c.runner.Run(ctx, ssh)
}

// packageSource is where the VMs get their packages from.
type packageSource struct {
	url string
	// files are copied to the VM first, for a local build
	files []string
}

// storageDir is what a VM with the storage role exports.
const storageDir = "/export/mbx"

// packageDir is where the packages of a local build are on a VM.
const packageDir = "/opt/mbx-packages"

// findPackages checks the repo of an environment. A local build can be the directory
// of one distribution, or the one above it.
func findPackages(repo string, system guest.System) (packageSource, error) {
	if strings.Contains(repo, "://") {
		if strings.ContainsAny(repo, " \n") {
			return packageSource{}, fmt.Errorf("%w: invalid repo URL %q", errkind.ErrUsage, repo)
		}
		return packageSource{url: repo}, nil
	}
	for _, dir := range []string{repo, filepath.Join(repo, system.Name)} {
		if _, err := os.Stat(filepath.Join(dir, "repodata", "repomd.xml")); err != nil {
			continue
		}
		files, err := filepath.Glob(filepath.Join(dir, "*.rpm"))
		if err != nil {
			return packageSource{}, err
		}
		return packageSource{url: "file://" + packageDir, files: append(files, filepath.Join(dir, "repodata"))}, nil
	}
	return packageSource{}, fmt.Errorf("%w: no %s packages in %q, which must be a repo URL or the directory of a build", errkind.ErrNotFound, system.Name, repo)
}

func (c *Core) copyPackages(ctx context.Context, output io.Writer, host string, source packageSource) error {
	if len(source.files) == 0 {
		return nil
	}
	mkdir := infra.SSH(host, "rm -rf "+packageDir+" && mkdir -p "+packageDir)
	mkdir.Output = output
	if err := c.runner.Run(ctx, mkdir); err != nil {
		return err
	}
	scp := infra.SCP(host, packageDir, append([]string{"-r"}, source.files...)...)
	scp.Output = output
	return c.runner.Run(ctx, scp)
}

// waitForVM waits until a VM can be logged in to, and returns its IP address.
func (c *Core) waitForVM(ctx context.Context, name string) (string, error) {
	const limit = 10 * time.Minute
	c.logf("Waiting for %s to boot", name)
	waiting, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	for {
		ip := infra.LookupIP(waiting, c.runner, name)
		if ip != "" && c.runner.Run(waiting, infra.SSH(ip, "true")) == nil {
			c.logf("%s is up at %s", name, ip)
			return ip, nil
		}
		select {
		case <-waiting.Done():
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			return "", fmt.Errorf("%s did not boot in %v, its IP address is %q", name, limit, ip)
		case <-time.After(3 * time.Second):
		}
	}
}

var slotName = regexp.MustCompile(`^(?:qa|dev)([0-9]+)-`)

// slotsOf returns the slots that existing VMs use, as another installation of mbx on
// this machine can have made them.
func slotsOf(vms map[string]bool) []int {
	slots := []int{}
	for name := range vms {
		if match := slotName.FindStringSubmatch(name); match != nil {
			if slot, err := strconv.Atoi(match[1]); err == nil {
				slots = append(slots, slot)
			}
		}
	}
	return slots
}

func (c *Core) warnAboutMemory(machines []machine) {
	needed := 0
	for _, m := range machines {
		needed += m.memoryGB
	}
	data, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return
	}
	match := regexp.MustCompile(`MemAvailable: +([0-9]+) kB`).FindSubmatch(data)
	if match == nil {
		return
	}
	if kb, err := strconv.Atoi(string(match[1])); err == nil && kb/1024/1024 < needed {
		c.logf("Warning: the VMs can use %d GB of memory, and %d GB is available", needed, kb/1024/1024)
	}
}

// inParallel runs do for 0 to n-1 at the same time. The first failure stops the rest.
func inParallel(ctx context.Context, n int, do func(ctx context.Context, i int) error) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := do(ctx, i); err != nil {
				cancel(err) // only the first one counts
			}
		}()
	}
	wg.Wait()
	return context.Cause(ctx)
}
