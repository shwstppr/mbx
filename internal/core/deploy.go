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
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/shapeblue/mbx/internal/errkind"
	"github.com/shapeblue/mbx/internal/ext"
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
	// Repo is the URL of a package repository, or the directory of a local build. Empty
	// is the default of the OS of each VM.
	Repo string
	// HostRepo is another one for hosts, which a host with another OS can need.
	HostRepo string
	Hosts    int
	// Servers is the number of management servers, which share the database of the first.
	Servers int
	// Lifetime is how long to keep it. Without it, that is for ever for people, and the
	// limit for agents, which Forever is an error for.
	Lifetime time.Duration
	Forever  bool
	// Storage is the storage server for the primary storage. Without it that is NFS.
	Storage string
	// StorageGB is how much of it the environment gets. 0 is the default of the extension.
	StorageGB int
	// Zone is the name of the one that a simulator environment gets.
	Zone string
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

// systemOf returns the OS of a template.
func systemOf(template string) guest.System {
	if strings.HasPrefix(template, templatePrefix+"kvm-ubuntu") {
		return guest.Ubuntu
	}
	return guest.EL
}

func (o DeployOptions) check() error {
	switch {
	case !envName.MatchString(o.Name):
		return fmt.Errorf("%w: name %q must have only letters, digits and dashes, 32 at most", errkind.ErrUsage, o.Name)
	case o.Type != Standard && o.Type != AllInOne && o.Type != Dev && o.Type != Simulator:
		return fmt.Errorf("%w: unknown environment type %q", errkind.ErrUsage, o.Type)
	case o.Type != Standard && o.Hosts != 1:
		return fmt.Errorf("%w: %s environments have one host", errkind.ErrUsage, o.Type)
	case o.Hosts < 1 || o.Hosts > 2:
		return fmt.Errorf("%w: only 1 or 2 hosts are supported", errkind.ErrUsage)
	case o.Servers < 1 || o.Servers > 3:
		return fmt.Errorf("%w: only 1 to 3 management servers are supported", errkind.ErrUsage)
	case o.Type != Standard && o.Servers != 1:
		return fmt.Errorf("%w: only standard environments can have more management servers", errkind.ErrUsage)
	case o.StorageGB < 0 || o.StorageGB > maxDiskGB:
		return fmt.Errorf("%w: the storage size must be 1 to %d GB", errkind.ErrUsage, maxDiskGB)
	case o.StorageGB > 0 && o.Storage == "":
		return fmt.Errorf("%w: NFS has no storage size, it uses the disk of this machine", errkind.ErrUsage)
	case o.Type == Simulator && o.Storage != "":
		return fmt.Errorf("%w: a simulator has no real storage", errkind.ErrUsage)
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
	source   packageSource
	// diskGB is the size of an extra disk, or 0
	diskGB int
}

// machines lists the VMs of the environment called env.
func (o DeployOptions) machines(env string) []machine {
	make := func(name, template string, memoryGB int, roles ...state.Role) machine {
		return machine{VM: state.VM{Name: env + name, Roles: roles, OS: systemOf(template).Name}, template: template, memoryGB: memoryGB}
	}
	if o.Type == Simulator {
		m := make("-sim1", simulatorImage, 4, state.Management)
		m.OS, m.Container = "", true
		return []machine{m}
	}
	if o.Type == AllInOne {
		return []machine{make("-box1", o.HostTemplate, 12, state.Management, state.Storage, state.Host)}
	}
	list := []machine{}
	for i := range o.Servers {
		if o.Type == Standard {
			list = append(list, make(fmt.Sprintf("-mgmt%d", i+1), o.MgmtTemplate, 4, state.Management))
		}
	}
	for i := range o.Hosts {
		list = append(list, make(fmt.Sprintf("-host%d", i+1), o.HostTemplate, 8, state.Host))
	}
	return list
}

// Plan is what Deploy would make.
type Plan struct {
	VMs []PlannedVM `json:"vms"`
	// MemoryGB is for all VMs.
	MemoryGB int        `json:"memory_gb"`
	Expires  *time.Time `json:"expires,omitempty"`
}

// PlannedVM is a VM of a Plan. The name lacks the parts that are chosen later.
type PlannedVM struct {
	Name     string       `json:"name"`
	Roles    []state.Role `json:"roles"`
	Template string       `json:"template"`
	MemoryGB int          `json:"memory_gb"`
	// Repo is empty for dev environments.
	Repo string `json:"repo,omitempty"`
}

// PlanDeploy checks the same as Deploy does before it starts, and changes nothing.
func (c *Core) PlanDeploy(ctx context.Context, options DeployOptions) (Plan, error) {
	plan := Plan{VMs: []PlannedVM{}}
	repos := map[string]packageSource{}
	var err error
	if options.Type == Simulator {
		if err = options.check(); err == nil {
			var build string
			build, err = findSimulatorBuild(options.Repo, options.Zone)
			repos["-sim1"] = packageSource{repo: build}
		}
	} else {
		repos, _, _, err = c.prepareDeploy(ctx, options)
	}
	if err != nil {
		return plan, err
	}
	return c.plan(options, repos)
}

// plan lists the VMs, and checks the expiry and limits.
func (c *Core) plan(options DeployOptions, repos map[string]packageSource) (plan Plan, err error) {
	plan.VMs = []PlannedVM{}
	for _, m := range options.machines("") {
		plan.VMs = append(plan.VMs, PlannedVM{options.Name + m.Name, m.Roles, m.template, m.memoryGB, repos[m.Name].repo})
		plan.MemoryGB += m.memoryGB
	}
	if plan.Expires, err = c.expiryOf(options); err != nil {
		return plan, err
	}
	others, err := c.store.List()
	if err != nil {
		return plan, err
	}
	return plan, c.checkLimits(others, options.Name, plan.MemoryGB)
}

// prepareDeploy checks everything that Deploy needs. The packages are by the name of a
// VM without its environment.
func (c *Core) prepareDeploy(ctx context.Context, options DeployOptions) (sources map[string]packageSource, gateway netip.Addr, defined map[string]bool, err error) {
	if err = options.check(); err != nil {
		return
	}
	if options.Storage != "" {
		if _, err = c.storageFor(ctx, options); err != nil {
			return
		}
	}
	sources = map[string]packageSource{}
	for _, m := range options.machines("") {
		if options.Type == Dev {
			break // has no packages
		}
		system, repo := systemOf(m.template), options.Repo
		if !m.Has(state.Management) && options.HostRepo != "" {
			repo = options.HostRepo
		}
		if repo == "" {
			repo = system.Repo
		}
		if sources[m.Name], err = findPackages(repo, system); err != nil {
			return
		}
	}
	gateway, err = c.libvirt.Gateway(ctx)
	if err != nil {
		return
	}
	// A VM can get any address of this part of the network
	if err = c.CheckRoute(ctx, gateway.Next().String()); err != nil {
		return
	}
	defined, err = c.libvirt.VMs(ctx)
	if err != nil {
		return
	}
	for _, m := range options.machines("") {
		if err = checkTemplate(defined, m.template); err != nil {
			return
		}
	}
	return
}

// checkTemplate returns an error when no VM can be made from a template.
func checkTemplate(defined map[string]bool, template string) error {
	running, ok := defined[template]
	switch {
	case !ok:
		return errkind.WithFix(fmt.Errorf("%w: template %q", errkind.ErrNotFound, template), "see the templates with 'mbx list', and get one with 'mbx init "+template+"'")
	case running:
		return errkind.WithFix(fmt.Errorf("%w: template %s is running", errkind.ErrConflict, template), "stop it first")
	}
	return nil
}

func now() *time.Time {
	now := time.Now().UTC().Truncate(time.Second)
	return &now
}

func randomID() (string, error) {
	random := make([]byte, 4)
	_, err := rand.Read(random)
	return hex.EncodeToString(random), err
}

// deployed saves how a deploy ended.
func (c *Core) deployed(env *state.Env, err error) error {
	env.Status = state.Deployed
	if err != nil {
		env.Status = state.Failed
		err = errkind.WithFix(err, fmt.Sprintf("environment %s was kept to see what is wrong, remove it with 'mbx destroy %[1]s'", env.Name))
	}
	return errors.Join(err, c.store.Update(env.Name, func(saved *state.Env) {
		saved.Status = env.Status
		*env = *saved
	}))
}

// Deploy makes an environment and installs CloudStack on it. After a failure the
// environment is kept, to see what is wrong, and must be destroyed.
func (c *Core) Deploy(ctx context.Context, options DeployOptions) (env state.Env, err error) {
	if options.Type == Simulator {
		return c.deploySimulator(ctx, options)
	}
	sources, gateway, defined, err := c.prepareDeploy(ctx, options)
	if err != nil {
		return env, err
	}
	expires, err := c.expiryOf(options)
	if err != nil {
		return env, err
	}
	id, err := randomID()
	if err != nil {
		return env, err
	}
	var shared *storageServer
	if options.Storage != "" {
		if shared, err = c.readyStorage(ctx, options); err != nil {
			return env, errkind.AtStep(err, "check the storage server")
		}
	}
	var machines []machine
	env = state.Env{Kind: "qa", Hypervisor: "kvm", Storage: options.Storage, Status: state.Deploying, Repo: options.Repo, HostRepo: options.HostRepo}
	if options.Type == Dev {
		env.Kind, env.Repo, env.HostRepo = "dev", "", ""
	}
	env, err = c.store.Create(env, slotsOf(defined), func(env *state.Env, others []state.Env) error {
		env.Name = fmt.Sprintf("%s%d-%s-%s-kvm", env.Kind, env.Slot, options.Name, id)
		machines = options.machines(env.Name)
		for i, m := range machines {
			machines[i].source = sources[strings.TrimPrefix(m.Name, env.Name)]
			env.VMs = append(env.VMs, m.VM)
			if shared != nil && shared.info.HostDisk && m.Has(state.Host) {
				machines[i].diskGB = shared.sizeGB
			}
		}
		if shared != nil {
			// It can have been removed since it was checked
			if _, err := c.storageFor(ctx, options); err != nil {
				return err
			}
		}
		env.Owner, env.Created, env.Expires = c.owner, now(), expires
		for _, m := range options.machines(env.Name) {
			env.MemoryGB += m.memoryGB
		}
		return c.checkLimits(others, options.Name, env.MemoryGB)
	})
	if err != nil {
		return env, err
	}
	release, err := c.store.Use(env.Name, false)
	if err != nil {
		return env, err
	}
	defer release()
	c.logf("Building environment %s", env.Name)
	defer func() { err = c.deployed(&env, err) }()

	c.warnAboutMemory(machines)
	c.warnAboutDisks(machines)
	if len(env.With(state.Storage)) == 0 {
		for _, dir := range []string{"primary1", "primary2", "secondary"} {
			if err := os.MkdirAll(filepath.Join(c.nfsDir, env.Name, dir), 0o775); err != nil {
				return env, err
			}
		}
	}
	addresses := make([]string, len(machines))
	err = inParallel(ctx, len(machines), func(ctx context.Context, i int) error {
		if err := c.createVM(ctx, env, machines[i]); err != nil {
			return errkind.AtStep(fmt.Errorf("%s: %w", machines[i].Name, err), "create VMs")
		}
		var err error
		addresses[i], err = c.waitForVM(ctx, machines[i].Name)
		return errkind.AtStep(err, "boot VMs")
	})
	if err != nil {
		return env, err
	}
	servers := []string{}
	for i, m := range machines {
		if m.Has(state.Management) {
			servers = append(servers, addresses[i])
		}
	}
	// The other management servers need the database that the first one makes
	firstReady := make(chan struct{})
	err = inParallel(ctx, len(machines), func(ctx context.Context, i int) error {
		setup := vmSetup{machine: machines[i], ip: addresses[i], servers: servers, firstReady: firstReady}
		if err := c.setUp(ctx, setup); err != nil {
			return errkind.AtStep(fmt.Errorf("setting up %s: %w", machines[i].Name, err), "install CloudStack")
		}
		c.logf("%s is ready", machines[i].Name)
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
	var pools []ext.Pool
	if shared != nil {
		kvmHosts := []ext.Host{}
		for i, m := range machines {
			if m.Has(state.Host) {
				host := ext.Host{Name: m.Name, Address: addresses[i], OS: m.OS}
				if m.diskGB > 0 {
					host.Disk = "/dev/vdb"
				}
				kvmHosts = append(kvmHosts, host)
			}
		}
		if pools, err = c.prepareStorage(ctx, shared, env.Name, kvmHosts); err != nil {
			return env, errkind.AtStep(err, "prepare the storage")
		}
	}
	return env, c.writeMarvinConfig(env, network{gateway: gateway, slot: env.Slot}, hosts, storage, pools)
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
	if err == nil && m.diskGB > 0 {
		err = c.libvirt.AddDisk(ctx, m.Name, c.store.Path(env.Name, m.Name+"-data.qcow2"), m.diskGB, false)
	}
	if err != nil {
		return err
	}
	return c.libvirt.StartVM(ctx, m.Name)
}

// vmSetup is what setUp needs to know.
type vmSetup struct {
	machine
	ip string
	// servers are the addresses of all management servers
	servers []string
	// firstReady is closed when the first management server works. It is not when that
	// is the only one.
	firstReady chan struct{}
}

// setUp installs what the roles of a VM need, in the order management server, storage, host.
func (c *Core) setUp(ctx context.Context, vm vmSetup) error {
	output := &prefixWriter{prefix: vm.Name + ": ", w: c.progress}
	system := systemOf(vm.template)
	if err := c.copyPackages(ctx, output, vm.ip, vm.source); err != nil {
		return err
	}
	variables := map[string]string{"VM_NAME": vm.Name, "VM_IP": vm.ip, "REPO": vm.source.url, "STORAGE_DIR": storageDir, "RESERVED_MB": "512"}
	run := func(script string) error { return c.runScript(ctx, output, vm.ip, script, variables) }
	if err := run(system.Prepare); err != nil {
		return err
	}
	if vm.Has(state.Management) {
		variables["RESERVED_MB"] = "5120" // what the management server and database can use
		variables["SERVERS"], variables["DATABASE"] = strings.Join(vm.servers, ","), vm.servers[0]
		if err := run(system.ManagementPackages); err != nil {
			return err
		}
		if vm.ip == vm.servers[0] {
			if err := run(guest.Management); err != nil {
				return err
			}
			if len(vm.servers) > 1 {
				if err := c.waitForManagement(ctx, vm.ip); err != nil {
					return err
				}
				close(vm.firstReady)
			}
		} else {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-vm.firstReady:
			}
			if err := run(guest.ManagementJoin); err != nil {
				return err
			}
			if err := c.waitForManagement(ctx, vm.ip); err != nil {
				return err
			}
		}
	}
	if vm.Has(state.Storage) {
		if err := run(system.Storage); err != nil {
			return err
		}
	}
	if !vm.Has(state.Host) {
		return nil
	}
	if vm.source.url == "" {
		return run(system.DevHost)
	}
	return run(system.KVMHost)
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
	// repo is what was asked for, and url where a VM finds it
	repo, url string
	// dir is where the files go
	dir string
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
		return packageSource{repo: repo, url: repo}, nil
	}
	for _, dir := range []string{repo, filepath.Join(repo, system.Name)} {
		if _, err := os.Stat(filepath.Join(dir, system.Index)); err != nil {
			continue
		}
		source := packageSource{repo: dir, url: "file://" + packageDir, dir: packageDir}
		for _, pattern := range system.Packages {
			files, err := filepath.Glob(filepath.Join(dir, pattern))
			if err != nil {
				return packageSource{}, err
			}
			source.files = append(source.files, files...)
		}
		return source, nil
	}
	return packageSource{}, fmt.Errorf("%w: no %s packages in %q, which must be a repo URL or the directory of a build", errkind.ErrNotFound, system.Name, repo)
}

func (c *Core) copyPackages(ctx context.Context, output io.Writer, host string, source packageSource) error {
	if len(source.files) == 0 {
		return nil
	}
	mkdir := infra.SSH(host, "rm -rf "+source.dir+" && mkdir -p "+source.dir)
	mkdir.Output = output
	if err := c.runner.Run(ctx, mkdir); err != nil {
		return err
	}
	scp := infra.SCP(host, source.dir, append([]string{"-r"}, source.files...)...)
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
		ip := c.libvirt.IP(waiting, name)
		if err := c.CheckRoute(waiting, ip); err != nil {
			return "", err
		}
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
