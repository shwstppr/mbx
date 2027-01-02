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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/shapeblue/mbx/internal/cloudstack"
	"github.com/shapeblue/mbx/internal/errkind"
	"github.com/shapeblue/mbx/internal/ext"
	"github.com/shapeblue/mbx/internal/guest"
	"github.com/shapeblue/mbx/internal/infra"
	"github.com/shapeblue/mbx/internal/state"
)

const (
	serverPrefix   = "mbxs-"
	serverTemplate = templatePrefix + "kvm-ubuntu24"
)

var (
	variableName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	// serverHost is an IP address or a name
	serverHost = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.:-]*[A-Za-z0-9])?$`)
)

// ExtensionStatus is an installed extension.
type ExtensionStatus struct {
	Name string `json:"name"`
	ext.Info
	// Error is why it cannot be used.
	Error string `json:"error,omitempty"`
}

// ServerStatus is a storage server as it is now, without its secrets.
type ServerStatus struct {
	Name      string     `json:"name"`
	Extension string     `json:"extension"`
	Status    string     `json:"status"`
	Address   string     `json:"address,omitempty"`
	VM        string     `json:"vm,omitempty"`
	State     string     `json:"state,omitempty"`
	MemoryGB  int        `json:"memory_gb,omitempty"`
	Owner     string     `json:"owner,omitempty"`
	Created   *time.Time `json:"created,omitempty"`
	// Envs use it.
	Envs []string `json:"envs"`
	// Leftovers are environments that are gone, and must still be cleaned up there.
	Leftovers []string `json:"leftovers"`
}

// StorageListing is the result of ListStorage.
type StorageListing struct {
	Extensions []ExtensionStatus `json:"extensions"`
	Servers    []ServerStatus    `json:"servers"`
}

// storageServer is a server with its extension.
type storageServer struct {
	state.Server
	ext  ext.Extension
	info ext.Info
	// sizeGB is what a new environment gets, or 0 for no limit
	sizeGB int
}

// ListStorage returns the extensions and the storage servers.
func (c *Core) ListStorage(ctx context.Context) (StorageListing, error) {
	listing := StorageListing{Extensions: []ExtensionStatus{}, Servers: []ServerStatus{}}
	for _, e := range ext.Find(c.extensionDirs...) {
		status := ExtensionStatus{Name: e.Name}
		var err error
		if status.Info, err = e.Info(ctx); err != nil {
			status.Error = err.Error()
		}
		listing.Extensions = append(listing.Extensions, status)
	}
	servers, err := c.store.Servers()
	if err != nil || len(servers) == 0 {
		return listing, err
	}
	defined, err := c.libvirt.VMs(ctx)
	if err != nil {
		return listing, err
	}
	for _, server := range servers {
		status, err := c.serverStatus(server, defined)
		if err != nil {
			return listing, err
		}
		listing.Servers = append(listing.Servers, status)
	}
	return listing, ctx.Err()
}

func (c *Core) serverStatus(server state.Server, defined map[string]bool) (ServerStatus, error) {
	status := ServerStatus{Name: server.Name, Extension: server.Extension, Status: server.Status, Address: c.serverAddress(server), VM: server.VM,
		MemoryGB: server.MemoryGB, Owner: server.Owner, Created: server.Created, Leftovers: []string{}}
	if server.VM != "" {
		status.State = Missing
		if running, ok := defined[server.VM]; ok {
			status.State = Stopped
			if running {
				status.State = Running
			}
		}
	}
	for _, leftover := range server.Leftovers {
		status.Leftovers = append(status.Leftovers, leftover.Env)
	}
	var err error
	status.Envs, err = c.envsWithStorage(server.Name)
	return status, err
}

func (c *Core) envsWithStorage(server string) ([]string, error) {
	names := []string{}
	envs, err := c.store.List()
	for _, env := range envs {
		if env.Storage == server {
			names = append(names, env.Name)
		}
	}
	return names, err
}

// serverAddress looks up the reservation of a VM, as that changes with the network.
func (c *Core) serverAddress(server state.Server) string {
	if server.VM == "" {
		return server.Address
	}
	reservations, err := c.store.Reservations()
	if err != nil {
		return ""
	}
	for _, r := range reservations {
		if r.Name == server.VM {
			return r.IP.String()
		}
	}
	return ""
}

func (c *Core) serverOfVM(nameOrIP string) (state.Server, bool) {
	servers, err := c.store.Servers()
	if err != nil || nameOrIP == "" {
		return state.Server{}, false
	}
	for _, server := range servers {
		if server.VM != "" && (server.VM == nameOrIP || c.serverAddress(server) == nameOrIP) {
			return server, true
		}
	}
	return state.Server{}, false
}

// HasExtension returns whether there is an extension with a name.
func (c *Core) HasExtension(name string) bool {
	_, err := c.extension(name)
	return err == nil
}

// ExtensionInfo returns what an extension can do.
func (c *Core) ExtensionInfo(ctx context.Context, name string) (ext.Info, error) {
	e, err := c.extension(name)
	if err != nil {
		return ext.Info{}, err
	}
	return e.Info(ctx)
}

func (c *Core) extension(name string) (ext.Extension, error) {
	for _, e := range ext.Find(c.extensionDirs...) {
		if e.Name == name {
			return e, nil
		}
	}
	return ext.Extension{}, errkind.WithFix(fmt.Errorf("%w: extension %q", errkind.ErrNotFound, name), "see the extensions with 'mbx ext list'")
}

func (c *Core) storageServer(ctx context.Context, name string) (*storageServer, error) {
	servers, err := c.store.Servers()
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(servers, func(s state.Server) bool { return s.Name == name })
	if i < 0 {
		err := fmt.Errorf("%w: storage server %q", errkind.ErrNotFound, name)
		if c.HasExtension(name) {
			return nil, errkind.WithFix(err, fmt.Sprintf("make it with 'mbx %s create', or connect one that exists with 'mbx %[1]s connect <address>'", name))
		}
		return nil, errkind.WithFix(err, "see the servers and extensions with 'mbx ext list'")
	}
	found := &storageServer{Server: servers[i]}
	if found.ext, err = c.extension(found.Extension); err != nil {
		return nil, err
	}
	found.info, err = found.ext.Info(ctx)
	return found, err
}

// storageFor returns the server for a new environment, if that can use it.
func (c *Core) storageFor(ctx context.Context, options DeployOptions) (*storageServer, error) {
	hosts := []state.VM{}
	for _, m := range options.machines("") {
		if m.Has(state.Host) {
			hosts = append(hosts, m.VM)
		}
	}
	return c.storageForHosts(ctx, options.Storage, options.StorageGB, hosts)
}

func (c *Core) storageForHosts(ctx context.Context, name string, sizeGB int, hosts []state.VM) (*storageServer, error) {
	server, err := c.storageServer(ctx, name)
	if err != nil {
		return nil, err
	}
	if server.Status != state.Ready {
		return nil, errkind.WithFix(fmt.Errorf("%w: storage server %s is %s", errkind.ErrConflict, server.Name, server.Status), "see it with 'mbx ext list'")
	}
	for _, host := range hosts {
		if system := guest.Named(host.OS).Name; !slices.Contains(server.info.Guests, system) {
			return nil, fmt.Errorf("%w: %s does not support %s hosts", errkind.ErrUsage, server.Extension, system)
		}
	}
	if size := server.info.Size; size != nil {
		if server.sizeGB = size.DefaultGB; sizeGB > 0 {
			server.sizeGB = sizeGB
		}
	} else if sizeGB > 0 {
		return nil, fmt.Errorf("%w: %s has no storage size", errkind.ErrUsage, server.Extension)
	}
	return server, nil
}

// AttachResult is what AttachStorage did.
type AttachResult struct {
	Env     string   `json:"env"`
	Storage string   `json:"storage"`
	Pools   []string `json:"pools"`
	// Added is false when CloudStack has no zone yet. Launching it then adds the pools.
	Added bool `json:"added"`
}

// AttachStorage gives an environment that exists primary storage on a server, beside what
// it has. After a failure what it has there is removed, so that it can be called again.
func (c *Core) AttachStorage(ctx context.Context, extension, name, envName string, sizeGB int) (result AttachResult, err error) {
	result = AttachResult{Env: envName, Storage: name, Pools: []string{}}
	env, release, err := c.use(envName)
	if err != nil {
		return result, err
	}
	defer release()
	switch {
	case env.Hypervisor != "kvm":
		return result, fmt.Errorf("%w: only KVM environments can have it", errkind.ErrUsage)
	case env.Storage != "":
		return result, fmt.Errorf("%w: %s uses storage server %s already", errkind.ErrConflict, envName, env.Storage)
	case env.Status == state.Deploying || env.Status == state.Failed:
		return result, fmt.Errorf("%w: environment %s is %s", errkind.ErrConflict, envName, env.Status)
	case sizeGB < 0 || sizeGB > maxDiskGB:
		return result, fmt.Errorf("%w: the storage size must be 1 to %d GB", errkind.ErrUsage, maxDiskGB)
	}
	if err := c.checkEnvNetwork(ctx, env); err != nil {
		return result, err
	}
	server, err := c.storageForHosts(ctx, name, sizeGB, env.With(state.Host))
	if err != nil {
		return result, err
	}
	if server.Extension != extension {
		return result, fmt.Errorf("%w: %s is a server of %s", errkind.ErrUsage, name, server.Extension)
	}
	defined, err := c.libvirt.VMs(ctx)
	if err != nil {
		return result, err
	}
	address, hosts, disks := "", []ext.Host{}, []machine{}
	for _, vm := range env.VMs {
		status := c.vmStatus(ctx, vm, defined)
		if status.IP == "" {
			return result, errkind.WithFix(fmt.Errorf("%w: %s is not running", errkind.ErrConflict, vm.Name), "run 'mbx start "+envName+"'")
		}
		if vm.Has(state.Management) && address == "" {
			address = status.IP
		}
		if vm.Has(state.Host) {
			hosts = append(hosts, ext.Host{Name: vm.Name, Address: status.IP, OS: guest.Named(vm.OS).Name})
			if server.info.HostDisk {
				disks = append(disks, machine{VM: vm, diskGB: server.sizeGB})
			}
		}
	}
	configFile := c.store.Path(envName, "marvin.cfg")
	var config map[string]any
	data, err := os.ReadFile(configFile)
	if err == nil {
		err = json.Unmarshal(data, &config)
	}
	if err != nil {
		return result, fmt.Errorf("reading the Marvin config: %w", err)
	}
	if err := c.makeReady(ctx, server); err != nil {
		return result, err
	}

	err = c.store.UpdateServers(func(all []state.Server) ([]state.Server, error) {
		if !slices.ContainsFunc(all, func(s state.Server) bool { return s.Name == name && s.Status == state.Ready }) {
			return nil, fmt.Errorf("%w: storage server %s was removed", errkind.ErrConflict, name)
		}
		return all, c.store.Update(envName, func(saved *state.Env) { saved.Storage = name })
	})
	if err != nil {
		return result, err
	}
	env.Storage = name
	defer func() {
		if err == nil {
			return
		}
		undo := context.WithoutCancel(ctx)
		if cleanErr := c.cleanStorage(undo, env); cleanErr != nil {
			c.logf("Warning: %v", cleanErr)
		}
		_ = os.Remove(c.store.StoragePath(envName))
		err = errors.Join(err, c.store.Update(envName, func(saved *state.Env) { saved.Storage = "" }))
	}()
	c.warnAboutDisks(disks)
	for i, m := range disks {
		hosts[i].Disk = "/dev/vdb"
		file := c.store.Path(envName, m.Name+"-data.qcow2")
		if exist([]string{file}) {
			continue // of an earlier try
		}
		c.logf("Adding a disk of %d GB to %s", m.diskGB, m.Name)
		if err := c.libvirt.AddDisk(ctx, m.Name, file, m.diskGB, true); err != nil {
			_ = os.Remove(file)
			return result, err
		}
	}
	pools, err := c.prepareStorage(ctx, server, envName, hosts)
	if err != nil {
		return result, err
	}
	stores := []cloudstack.Storage{}
	for _, pool := range pools {
		result.Pools = append(result.Pools, pool.Name)
		stores = append(stores, cloudstack.Storage{Name: pool.Name, URL: pool.URL, Provider: pool.Provider, Scope: pool.Scope, Tags: pool.Tags, Details: pool.Details})
	}
	if address != "" {
		zones := c.newZoneMaker("http://" + address + ":8096/client/api")
		if err := zones.WaitForAPI(ctx, 2*time.Minute); err != nil {
			return result, err
		}
		if result.Added, err = zones.AddPools(stores); err != nil {
			return result, err
		}
	}
	for _, zone := range children(config, "zones") {
		for _, pod := range children(zone, "pods") {
			for _, cluster := range children(pod, "clusters") {
				list, _ := cluster["primaryStorages"].([]any)
				for _, pool := range pools {
					list = append(list, pool)
				}
				cluster["primaryStorages"] = list
			}
		}
	}
	// CloudStack has it now, so this must not undo it
	if err := state.WriteSecret(configFile, config); err != nil {
		c.logf("Warning: could not add the storage to the Marvin config: %v", err)
	}
	return result, nil
}

// maxDiskGB is for mistakes.
const maxDiskGB = 64 * 1024

// warnAboutDisks tells when the extra disks can become larger than what is free here. They
// use only what is written to them.
func (c *Core) warnAboutDisks(machines []machine) {
	needed := 0
	for _, m := range machines {
		needed += m.diskGB
	}
	var disk syscall.Statfs_t
	if needed == 0 || syscall.Statfs(c.store.Dir, &disk) != nil {
		return
	}
	if free := int(disk.Bavail * uint64(disk.Bsize) >> 30); free < needed {
		c.logf("Warning: the extra disks can grow to %d GB, and %d GB is free", needed, free)
	}
}

// readyStorage does that too, and makes sure that the server works.
func (c *Core) readyStorage(ctx context.Context, options DeployOptions) (*storageServer, error) {
	server, err := c.storageFor(ctx, options)
	if err != nil {
		return nil, err
	}
	return server, c.makeReady(ctx, server)
}

// makeReady starts the VM of a server if needed, lets the extension check the server, and
// cleans up what could not be cleaned up before.
func (c *Core) makeReady(ctx context.Context, server *storageServer) error {
	if server.VM != "" {
		defined, err := c.libvirt.VMs(ctx)
		if err != nil {
			return err
		}
		running, ok := defined[server.VM]
		if !ok {
			return fmt.Errorf("%w: VM %s of storage server %s", errkind.ErrNotFound, server.VM, server.Name)
		}
		if !running {
			if err := c.startVM(ctx, state.VM{Name: server.VM}); err != nil {
				return err
			}
			if _, err := c.waitForVM(ctx, server.VM); err != nil {
				return err
			}
		}
	}
	if err := c.checkServer(ctx, server); err != nil {
		return fmt.Errorf("storage server %s does not work: %w", server.Name, err)
	}
	c.cleanServer(ctx, server)
	return nil
}

// startStorageOf makes the storage server of an environment ready, if it has one.
func (c *Core) startStorageOf(ctx context.Context, env state.Env) error {
	if env.Storage == "" {
		return nil
	}
	server, err := c.storageServer(ctx, env.Storage)
	if err != nil {
		return err
	}
	return c.makeReady(ctx, server)
}

// ask sends a request about a server.
func (c *Core) ask(ctx context.Context, server *storageServer, request ext.Request) (ext.Answer, error) {
	request.Server = &ext.Server{Name: server.Name, Address: c.serverAddress(server.Server), Created: server.VM != "", Data: server.Data}
	return server.ext.Ask(ctx, c.hostOutput(server.Name), request)
}

func (c *Core) checkServer(ctx context.Context, server *storageServer) error {
	answer, err := c.ask(ctx, server, ext.Request{Action: ext.ActionCheck})
	if err != nil {
		return err
	}
	_, err = c.onServer(ctx, server, answer)
	return err
}

// runAnswer runs the script of an answer, and returns its data with what the script adds.
func (c *Core) runAnswer(ctx context.Context, host string, answer ext.Answer) (json.RawMessage, error) {
	if answer.Script == "" {
		return answer.Data, nil
	}
	id, err := randomID()
	if err != nil {
		return nil, err
	}
	// In the script, and not in the arguments, which others can see
	result := "/root/.mbx-result-" + id
	script := "export MBX_RESULT=" + result + "\n"
	for name, value := range answer.Variables {
		if !variableName.MatchString(name) {
			return nil, fmt.Errorf("the extension has an invalid variable %q", name)
		}
		script += "export " + name + "=" + infra.Quote(value) + "\n"
	}
	if err := c.runScript(ctx, c.hostOutput(host), host, script+answer.Script, nil); err != nil {
		return nil, err
	}
	read := infra.SSH(host, fmt.Sprintf("if [ -e %s ]; then cat %[1]s && rm -f %[1]s; fi", result))
	var output bytes.Buffer
	read.Output = &output
	if err := c.runner.Run(ctx, read); err != nil {
		return nil, err
	}
	return ext.Merge(answer.Data, output.Bytes())
}

// onServer runs the script of an answer on a server, which mbx must have made.
func (c *Core) onServer(ctx context.Context, server *storageServer, answer ext.Answer) (json.RawMessage, error) {
	if answer.Script != "" && server.VM == "" {
		return nil, fmt.Errorf("extension %s wants to run a script on %s, which mbx did not make", server.Extension, server.Name)
	}
	return c.runAnswer(ctx, c.serverAddress(server.Server), answer)
}

// prepareStorage gives a new environment its part of a server, and returns the pools.
func (c *Core) prepareStorage(ctx context.Context, server *storageServer, name string, hosts []ext.Host) ([]ext.Pool, error) {
	env := &ext.Env{Name: name, Hosts: hosts, SizeGB: server.sizeGB}
	c.logf("Preparing storage server %s for %s", server.Name, name)
	answer, err := c.ask(ctx, server, ext.Request{Action: ext.ActionEnv, Env: env})
	if err != nil {
		return nil, err
	}
	// Also before the script, for when that fails halfway
	if err := c.store.SaveStorageData(name, orEmpty(answer.Data)); err != nil {
		return nil, err
	}
	if env.Data, err = c.onServer(ctx, server, answer); err != nil {
		return nil, err
	}
	if err := c.store.SaveStorageData(name, orEmpty(env.Data)); err != nil {
		return nil, err
	}
	err = inParallel(ctx, len(hosts), func(ctx context.Context, i int) error {
		answer, err := c.ask(ctx, server, ext.Request{Action: ext.ActionHost, Env: env, Host: &hosts[i]})
		if err != nil {
			return err
		}
		c.logf("Preparing %s for %s", hosts[i].Name, server.Name)
		_, err = c.runAnswer(ctx, hosts[i].Address, answer)
		return err
	})
	if err != nil {
		return nil, err
	}
	if answer, err = c.ask(ctx, server, ext.Request{Action: ext.ActionPools, Env: env}); err != nil {
		return nil, err
	}
	if len(answer.Pools) == 0 {
		return nil, fmt.Errorf("extension %s gave no primary storage", server.Extension)
	}
	return answer.Pools, nil
}

func orEmpty(data json.RawMessage) json.RawMessage {
	if len(data) == 0 {
		return json.RawMessage("{}")
	}
	return data
}

// cleanStorage removes what an environment has on its server. When that is not possible
// now, it is done later, as the environment must go anyway.
func (c *Core) cleanStorage(ctx context.Context, env state.Env) error {
	data, err := c.store.StorageData(env.Name)
	if err != nil {
		return err
	}
	if data == nil {
		return nil // it did not get that far
	}
	leftover := state.Leftover{Env: env.Name, Data: data}
	server, err := c.storageServer(ctx, env.Storage)
	if err == nil {
		err = c.cleanOne(ctx, server, leftover)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err == nil {
		return nil
	}
	c.logf("Warning: storage server %s still has what belongs to %s, which is cleaned up when it works again: %v", env.Storage, env.Name, err)
	return c.updateServer(env.Storage, func(s *state.Server) {
		if !slices.ContainsFunc(s.Leftovers, func(l state.Leftover) bool { return l.Env == leftover.Env }) {
			s.Leftovers = append(s.Leftovers, leftover)
		}
	})
}

func (c *Core) cleanOne(ctx context.Context, server *storageServer, leftover state.Leftover) error {
	if server.VM != "" {
		defined, err := c.libvirt.VMs(ctx)
		if err != nil {
			return err
		}
		if !defined[server.VM] {
			return fmt.Errorf("VM %s is not running", server.VM)
		}
	}
	c.logf("Removing what %s has on storage server %s", leftover.Env, server.Name)
	answer, err := c.ask(ctx, server, ext.Request{Action: ext.ActionDestroy, Env: &ext.Env{Name: leftover.Env, Data: leftover.Data}})
	if err != nil {
		return err
	}
	_, err = c.onServer(ctx, server, answer)
	return err
}

func (c *Core) cleanServer(ctx context.Context, server *storageServer) {
	for _, leftover := range server.Leftovers {
		if err := c.cleanOne(ctx, server, leftover); err != nil {
			c.logf("Warning: could not clean up %s on storage server %s: %v", leftover.Env, server.Name, err)
			continue
		}
		err := c.updateServer(server.Name, func(s *state.Server) {
			s.Leftovers = slices.DeleteFunc(s.Leftovers, func(l state.Leftover) bool { return l.Env == leftover.Env })
		})
		if err != nil {
			c.logf("Warning: %v", err)
		}
	}
}

// cleanLeftovers does that for all servers that run.
func (c *Core) cleanLeftovers(ctx context.Context) {
	servers, err := c.store.Servers()
	if err != nil {
		return
	}
	for _, server := range servers {
		if len(server.Leftovers) == 0 || server.Status != state.Ready {
			continue
		}
		if found, err := c.storageServer(ctx, server.Name); err == nil {
			c.cleanServer(ctx, found)
		}
	}
}

// updateServer changes what is saved of a server. One that is gone is no error.
func (c *Core) updateServer(name string, change func(*state.Server)) error {
	return c.store.UpdateServers(func(all []state.Server) ([]state.Server, error) {
		for i := range all {
			if all[i].Name == name {
				change(&all[i])
			}
		}
		return all, nil
	})
}

// fillOptions checks options and adds the defaults. Those that are secret are read from
// their files.
func fillOptions(known []ext.Option, given map[string]string) (map[string]string, error) {
	options := map[string]string{}
	for name := range given {
		if !slices.ContainsFunc(known, func(o ext.Option) bool { return o.Name == name }) {
			return nil, fmt.Errorf("%w: unknown option --%s", errkind.ErrUsage, name)
		}
	}
	for _, option := range known {
		value := given[option.Name]
		if value == "" {
			value = option.Default
		} else if option.Secret {
			data, err := os.ReadFile(value)
			if err != nil {
				return nil, fmt.Errorf("%w: --%s must be a file that has it: %w", errkind.ErrUsage, option.Name, err)
			}
			value = strings.TrimSpace(string(data))
		}
		if value == "" && option.Required {
			return nil, fmt.Errorf("%w: --%s is needed: %s", errkind.ErrUsage, option.Name, option.Description)
		}
		if value != "" {
			options[option.Name] = value
		}
	}
	return options, nil
}

// addServer puts a new server on the list.
func (c *Core) addServer(server state.Server) error {
	if !ext.ValidName.MatchString(server.Name) || server.Name == "nfs" {
		return fmt.Errorf("%w: name %q must have only lowercase letters, digits and dashes, 32 at most, and not be nfs", errkind.ErrUsage, server.Name)
	}
	return c.store.UpdateServers(func(all []state.Server) ([]state.Server, error) {
		if slices.ContainsFunc(all, func(s state.Server) bool { return s.Name == server.Name }) {
			return nil, errkind.WithFix(fmt.Errorf("%w: there is a storage server %s already", errkind.ErrConflict, server.Name), "use it, or give another --name")
		}
		if server.VM != "" {
			envs, err := c.store.List()
			if err != nil {
				return nil, err
			}
			if err := c.checkMemory(envs, all, server.MemoryGB); err != nil {
				return nil, err
			}
		}
		return append(all, server), nil
	})
}

// ConnectServer adds a storage server that exists. It is not changed.
func (c *Core) ConnectServer(ctx context.Context, extension, name, address string, given map[string]string) (ServerStatus, error) {
	e, err := c.extension(extension)
	if err != nil {
		return ServerStatus{}, err
	}
	info, err := e.Info(ctx)
	if err != nil {
		return ServerStatus{}, err
	}
	if info.Connect == nil {
		return ServerStatus{}, fmt.Errorf("%w: %s cannot connect a server", errkind.ErrUsage, extension)
	}
	if !serverHost.MatchString(address) {
		return ServerStatus{}, fmt.Errorf("%w: invalid address %q", errkind.ErrUsage, address)
	}
	options, err := fillOptions(*info.Connect, given)
	if err != nil {
		return ServerStatus{}, err
	}
	server := &storageServer{ext: e, info: info, Server: state.Server{Name: name, Extension: extension, Status: state.Ready, Address: address, Owner: c.owner, Created: now()}}
	answer, err := c.ask(ctx, server, ext.Request{Action: ext.ActionConnect, Options: options})
	if err != nil {
		return ServerStatus{}, err
	}
	server.Data = answer.Data
	if err := c.checkServer(ctx, server); err != nil {
		return ServerStatus{}, err
	}
	if err := c.addServer(server.Server); err != nil {
		return ServerStatus{}, err
	}
	return c.serverStatus(server.Server, nil)
}

// CreateServer makes a VM that is a storage server. After a failure it is kept, to see
// what is wrong, and must be removed.
func (c *Core) CreateServer(ctx context.Context, extension, name string, given map[string]string) (status ServerStatus, err error) {
	e, err := c.extension(extension)
	if err != nil {
		return status, err
	}
	info, err := e.Info(ctx)
	if err != nil {
		return status, err
	}
	if info.Create == nil {
		return status, fmt.Errorf("%w: %s cannot make a server, only connect one", errkind.ErrUsage, extension)
	}
	options, err := fillOptions(*info.Create, given)
	if err != nil {
		return status, err
	}
	server := &storageServer{ext: e, info: info, Server: state.Server{Name: name, Extension: extension, Status: state.Creating, VM: serverPrefix + name, Owner: c.owner, Created: now()}}
	answer, err := c.ask(ctx, server, ext.Request{Action: ext.ActionCreate, Options: options})
	if err != nil {
		return status, err
	}
	if answer.Template == "" {
		answer.Template = serverTemplate
	}
	if answer.MemoryGB < 1 || answer.DiskGB < 0 || answer.DiskGB > maxDiskGB || answer.Script == "" || !IsKVM(answer.Template) {
		return status, fmt.Errorf("extension %s did not say how to make its server", extension)
	}
	gateway, err := c.libvirt.Gateway(ctx)
	if err != nil {
		return status, err
	}
	if err := c.CheckRoute(ctx, gateway.Next().String()); err != nil {
		return status, err
	}
	defined, err := c.libvirt.VMs(ctx)
	if err != nil {
		return status, err
	}
	if err := checkTemplate(defined, answer.Template); err != nil {
		return status, err
	}
	if _, ok := defined[server.VM]; ok {
		return status, fmt.Errorf("%w: there is a VM %s already", errkind.ErrConflict, server.VM)
	}
	server.MemoryGB, server.Data = answer.MemoryGB, answer.Data
	if err := c.addServer(server.Server); err != nil {
		return status, err
	}
	c.warnAboutMemory([]machine{{memoryGB: answer.MemoryGB}})
	c.warnAboutDisks([]machine{{diskGB: answer.DiskGB}})
	err = c.makeServer(ctx, server, answer)
	server.Status = state.Ready
	if err != nil {
		server.Status = state.Failed
		err = errkind.WithFix(err, fmt.Sprintf("the server was kept to see what is wrong, remove it with 'mbx %s remove --name %s'", extension, name))
	}
	err = errors.Join(err, c.updateServer(name, func(s *state.Server) { s.Status, s.Data = server.Status, server.Data }))
	if err != nil {
		return status, err
	}
	return c.serverStatus(server.Server, map[string]bool{server.VM: true})
}

func (c *Core) makeServer(ctx context.Context, server *storageServer, answer ext.Answer) error {
	dir := c.store.ServerPath(server.VM)
	if err := os.MkdirAll(dir, 0o775); err != nil {
		return err
	}
	c.logf("Creating %s from %s", server.VM, answer.Template)
	if err := c.libvirt.CloneVM(ctx, answer.Template, server.VM, filepath.Join(dir, server.VM+".qcow2"), strconv.Itoa(answer.MemoryGB)+"G"); err != nil {
		return errkind.AtStep(err, "create the VM")
	}
	if answer.DiskGB > 0 {
		if err := c.libvirt.AddDisk(ctx, server.VM, filepath.Join(dir, server.VM+"-data.qcow2"), answer.DiskGB, false); err != nil {
			return errkind.AtStep(err, "create the VM")
		}
	}
	mac, err := c.libvirt.MAC(ctx, server.VM)
	if err != nil {
		return err
	}
	if _, err := c.ReserveIP(ctx, server.VM, "", mac); err != nil {
		return errkind.AtStep(err, "reserve an address")
	}
	if err := c.libvirt.StartVM(ctx, server.VM); err != nil {
		return errkind.AtStep(err, "boot the VM")
	}
	ip, err := c.waitForVM(ctx, server.VM)
	if err != nil {
		return errkind.AtStep(err, "boot the VM")
	}
	if address, err := netip.ParseAddr(c.serverAddress(server.Server)); err != nil || ip != address.String() {
		return fmt.Errorf("%s has address %s, and not the one that is reserved for it", server.VM, ip)
	}
	variables := map[string]string{"VM_NAME": server.VM, "VM_IP": ip, "REPO": ""}
	if err := c.runScript(ctx, c.hostOutput(server.VM), ip, systemOf(answer.Template).Prepare, variables); err != nil {
		return errkind.AtStep(err, "set up the server")
	}
	if server.Data, err = c.onServer(ctx, server, answer); err != nil {
		return errkind.AtStep(err, "set up the server")
	}
	if err := c.checkServer(ctx, server); err != nil {
		return errkind.AtStep(err, "check the server")
	}
	return nil
}

// changeServer returns a server that the caller may change.
func (c *Core) changeServer(extension, name string) (state.Server, error) {
	servers, err := c.store.Servers()
	if err != nil {
		return state.Server{}, err
	}
	for _, server := range servers {
		if server.Name == name && server.Extension == extension {
			return server, c.CheckOwner("storage server "+name, server.Owner)
		}
	}
	return state.Server{}, errkind.WithFix(fmt.Errorf("%w: %s server %q", errkind.ErrNotFound, extension, name), "see the servers with 'mbx ext list'")
}

// RemoveServer removes the VM of a server that mbx made, or forgets another one.
func (c *Core) RemoveServer(ctx context.Context, extension, name string) error {
	server, err := c.changeServer(extension, name)
	if err != nil {
		return err
	}
	err = c.store.UpdateServers(func(all []state.Server) ([]state.Server, error) {
		envs, err := c.envsWithStorage(name)
		if err != nil {
			return nil, err
		}
		if len(envs) > 0 {
			return nil, errkind.WithFix(fmt.Errorf("%w: environments use storage server %s: %s", errkind.ErrConflict, name, strings.Join(envs, ", ")), "destroy them first")
		}
		for i := range all {
			if all[i].Name == name {
				all[i].Status = state.Removing
			}
		}
		return all, nil
	})
	if err != nil {
		return err
	}
	if server.VM != "" {
		if err := c.removeServerVM(ctx, server.VM); err != nil {
			return err
		}
	} else if len(server.Leftovers) > 0 {
		c.logf("Warning: %s still has what belonged to %d environment(s)", server.Address, len(server.Leftovers))
	}
	return c.store.UpdateServers(func(all []state.Server) ([]state.Server, error) {
		return slices.DeleteFunc(all, func(s state.Server) bool { return s.Name == name }), nil
	})
}

func (c *Core) removeServerVM(ctx context.Context, vm string) error {
	defined, err := c.libvirt.VMs(ctx)
	if err != nil {
		return err
	}
	if running, ok := defined[vm]; ok {
		if err := c.removeVM(ctx, state.VM{Name: vm}, running); err != nil {
			return err
		}
	}
	// virt-clone names the pool after the directory
	if err := c.libvirt.RemovePool(ctx, vm); err != nil {
		return err
	}
	if _, err := c.ReleaseIP(ctx, vm); err != nil && !errors.Is(err, errkind.ErrNotFound) {
		return err
	}
	return os.RemoveAll(c.store.ServerPath(vm))
}

// StartServer starts a server if needed, and checks that it works.
func (c *Core) StartServer(ctx context.Context, extension, name string) error {
	if _, err := c.changeServer(extension, name); err != nil {
		return err
	}
	server, err := c.storageServer(ctx, name)
	if err != nil {
		return err
	}
	return c.makeReady(ctx, server)
}

// StopServer powers off the VM of a server. No running environment may use it.
func (c *Core) StopServer(ctx context.Context, extension, name string) error {
	server, err := c.changeServer(extension, name)
	if err != nil {
		return err
	}
	if server.VM == "" {
		return fmt.Errorf("%w: mbx did not make %s, and cannot stop it", errkind.ErrUsage, name)
	}
	envs, err := c.store.List()
	if err != nil {
		return err
	}
	defined, err := c.libvirt.VMs(ctx)
	if err != nil {
		return err
	}
	for _, env := range envs {
		if env.Storage == name && slices.ContainsFunc(env.VMs, func(vm state.VM) bool { return defined[vm.Name] }) {
			return errkind.WithFix(fmt.Errorf("%w: environment %s uses storage server %s", errkind.ErrConflict, env.Name, name), "stop it first with 'mbx stop "+env.Name+"'")
		}
	}
	if !defined[server.VM] {
		return nil
	}
	c.logf("Shutting down %s", server.VM)
	return c.libvirt.ShutDownVM(ctx, server.VM, 2*time.Minute)
}
