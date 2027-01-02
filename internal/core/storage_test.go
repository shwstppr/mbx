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
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/shapeblue/mbx/internal/errkind"
	"github.com/shapeblue/mbx/internal/state"
)

// fakeExtension answers from files, and keeps the requests. It has all that one can have.
const fakeExtension = `#!/bin/bash
dir=$(dirname "$0")
cat >> "$dir/requests.log"
echo >> "$dir/requests.log"
if [[ -e "$dir/broken-$1" ]]; then echo '{"error": "it is broken", "fix": "repair it"}'; exit 1; fi
case $1 in
info) echo '{"format": 1, "description": "fake", "guests": ["el8"], "host_disk": true, "size": {"description": "for each host", "default_gb": 7},
  "create": [{"name": "size", "default": "5"}], "connect": [{"name": "key", "secret": true, "required": true}]}';;
create) echo '{"memory_gb": 3, "disk_gb": 9, "data": {"a": 1}, "script": "make-the-server", "variables": {"KEY": "s3cret"}}';;
connect) echo '{"data": {"b": 2}}';;
env) if grep -q '"created":true' "$dir/requests.log"; then script=make-the-pool; fi
  echo "{\"data\": {\"pool\": \"p\"}, \"script\": \"$script\"}";;
host) echo '{"script": "prepare-the-host"}';;
pools) echo '{"pools": [{"name": "Fake1", "url": "rbd://u:s3cret@x/p", "provider": "Fake", "scope": "zone", "details": {"group": "g"}}]}';;
destroy) echo '{"script": "remove-the-pool"}';;
*) echo '{}';;
esac
`

func storageCore(t *testing.T) (*Core, *deployRunner, string) {
	t.Helper()
	core, runner := deployCore(t)
	dir := t.TempDir()
	core.extensionDirs = []string{dir}
	if err := os.WriteFile(filepath.Join(dir, "fake"), []byte(fakeExtension), 0o755); err != nil {
		t.Fatal(err)
	}
	return core, runner, dir
}

func makeFake(t *testing.T, core *Core, runner *deployRunner) {
	t.Helper()
	runner.results = `{"from_script": "yes"}`
	status, err := core.CreateServer(context.Background(), "fake", "fake", nil)
	if err != nil {
		t.Fatal(err)
	}
	if status.Status != state.Ready || status.Address != "10.5.0.2" || status.MemoryGB != 3 || status.VM != "mbxs-fake" {
		t.Errorf("got %+v", status)
	}
	runner.running = "mbxs-fake"
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestStorageServer(t *testing.T) {
	ctx := context.Background()
	core, runner, dir := storageCore(t)
	makeFake(t, core, runner)
	got := runner.scripts["10.5.0.2"]
	for _, want := range []string{"hostnamectl", "export KEY='s3cret'\nmake-the-server"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in %s", want, got)
		}
	}
	if all := strings.Join(runner.commands, "\n"); !strings.Contains(all, "qemu-img create -q -f qcow2 "+core.store.ServerPath("mbxs-fake")+"/mbxs-fake-data.qcow2 9G") || strings.Contains(all, "s3cret") {
		t.Errorf("ran %s", all)
	}
	servers := filepath.Join(core.store.Dir, "servers.json")
	if info, err := os.Stat(servers); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("others can read the keys: %v, %v", info, err)
	}
	if text := read(t, servers); !strings.Contains(text, `"from_script": "yes"`) || !strings.Contains(text, `"a": 1`) {
		t.Errorf("saved %s", text)
	}
	if _, err := core.CreateServer(ctx, "fake", "fake", nil); !errors.Is(err, errkind.ErrConflict) {
		t.Errorf("a second one: %v", err)
	}

	options := standard
	options.Storage = "fake"
	env, err := core.Deploy(ctx, options)
	if err != nil {
		t.Fatal(err)
	}
	if env.Storage != "fake" || !strings.Contains(runner.scripts["10.5.0.2"], "make-the-pool") {
		t.Errorf("got %+v", env)
	}
	for _, ip := range []string{"10.5.0.71", "10.5.0.72"} {
		if !strings.Contains(runner.scripts[ip], "prepare-the-host") {
			t.Errorf("%s was not prepared", ip)
		}
	}
	if strings.Contains(runner.scripts["10.5.0.60"], "prepare-the-host") {
		t.Error("the management server is no host")
	}
	disks := 0
	for _, command := range runner.commands {
		if strings.HasPrefix(command, "qemu-img") && strings.HasSuffix(command, " 7G") {
			disks++
		}
	}
	if disks != 2 {
		t.Errorf("made %d disks for the hosts", disks)
	}
	marvin := core.store.Path(env.Name, "marvin.cfg")
	text := read(t, marvin)
	if info, _ := os.Stat(marvin); info.Mode().Perm() != 0o600 || strings.Contains(text, "primary1") || !strings.Contains(text, "secondary") ||
		!strings.Contains(text, `"group": "g"`) || !strings.Contains(text, "rbd://u:s3cret@x/p") {
		t.Errorf("mode %v: %s", info.Mode(), text)
	}
	requests := read(t, filepath.Join(dir, "requests.log"))
	for _, want := range []string{`"disk":"/dev/vdb"`, `"address":"10.5.0.71","os":"el8"`, `"from_script":"yes"`, `"size_gb":7`, `"options":{"size":"5"}`} {
		if !strings.Contains(requests, want) {
			t.Errorf("no %s in %s", want, requests)
		}
	}

	if err := core.RemoveServer(ctx, "fake", "fake"); !errors.Is(err, errkind.ErrConflict) {
		t.Errorf("removed while it is used: %v", err)
	}
	listing, err := core.ListStorage(ctx)
	if err != nil || len(listing.Extensions) != 1 || len(listing.Servers) != 1 || !slices.Equal(listing.Servers[0].Envs, []string{env.Name}) || listing.Servers[0].State != Running {
		t.Errorf("got %+v, %v", listing, err)
	}
	if err := core.Destroy(ctx, env.Name); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(runner.scripts["10.5.0.2"], "remove-the-pool") {
		t.Error("the pool was not removed")
	}
	if err := core.RemoveServer(ctx, "fake", "fake"); err != nil {
		t.Fatal(err)
	}
	reserved, _ := core.ReservedIPs()
	if servers, _ := core.store.Servers(); len(servers) != 0 || len(reserved) != 0 {
		t.Errorf("left %+v, %+v", servers, reserved)
	}
}

func TestLeftovers(t *testing.T) {
	ctx := context.Background()
	core, runner, dir := storageCore(t)
	makeFake(t, core, runner)
	options := standard
	options.Storage = "fake"
	env, err := core.Deploy(ctx, options)
	if err != nil {
		t.Fatal(err)
	}
	// The server is down, and the environment must go anyway
	runner.running = ""
	if err := core.Destroy(ctx, env.Name); err != nil {
		t.Fatal(err)
	}
	if servers, _ := core.store.Servers(); len(servers[0].Leftovers) != 1 || servers[0].Leftovers[0].Env != env.Name {
		t.Fatalf("got %+v", servers)
	}
	broken := filepath.Join(dir, "broken-destroy")
	if err := os.WriteFile(broken, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	runner.running = "mbxs-fake"
	if _, err := core.Cleanup(ctx, false); err != nil {
		t.Fatal(err)
	}
	if servers, _ := core.store.Servers(); len(servers[0].Leftovers) != 1 {
		t.Error("it was not cleaned up, and is forgotten")
	}
	os.Remove(broken)
	if err := core.StartServer(ctx, "fake", "fake"); err != nil {
		t.Fatal(err)
	}
	if servers, _ := core.store.Servers(); len(servers[0].Leftovers) != 0 || !strings.Contains(runner.scripts["10.5.0.2"], "remove-the-pool") {
		t.Errorf("got %+v", servers)
	}
}

func TestStorageFailures(t *testing.T) {
	ctx := context.Background()
	core, runner, dir := storageCore(t)
	options := standard
	options.Storage = "fake"
	_, err := core.Deploy(ctx, options)
	if _, fix := errkind.Details(err); !errors.Is(err, errkind.ErrNotFound) || !strings.Contains(fix, "mbx fake create") {
		t.Errorf("without a server: %v, %q", err, fix)
	}
	runner.fail = "make-the-server"
	if _, err := core.CreateServer(ctx, "fake", "fake", nil); err == nil {
		t.Error("expected an error")
	}
	runner.fail = ""
	if _, err := core.Deploy(ctx, options); !errors.Is(err, errkind.ErrConflict) {
		t.Errorf("with a server that failed: %v", err)
	}
	if err := core.RemoveServer(ctx, "fake", "fake"); err != nil {
		t.Fatal(err)
	}
	makeFake(t, core, runner)
	for name, test := range map[string]struct {
		change func(*DeployOptions)
		want   error
	}{
		"guest":     {func(o *DeployOptions) { o.HostTemplate = "mbxt-kvm-ubuntu24" }, errkind.ErrUsage},
		"simulator": {func(o *DeployOptions) { o.Type, o.Hosts = Simulator, 1 }, errkind.ErrUsage},
		"size":      {func(o *DeployOptions) { o.StorageGB = -1 }, errkind.ErrUsage},
		"nfs size":  {func(o *DeployOptions) { o.Storage, o.StorageGB = "", 9 }, errkind.ErrUsage},
		"other":     {func(o *DeployOptions) { o.Storage = "other" }, errkind.ErrNotFound},
	} {
		wrong := options
		test.change(&wrong)
		if _, err := core.PlanDeploy(ctx, wrong); !errors.Is(err, test.want) {
			t.Errorf("%s: got %v", name, err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "broken-check"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = core.Deploy(ctx, options)
	if _, fix := errkind.Details(err); err == nil || !strings.Contains(err.Error(), "it is broken") || fix != "repair it" {
		t.Errorf("got %v, %q", err, fix)
	}
	if envs, _ := core.store.List(); len(envs) != 0 {
		t.Errorf("made %v", envs)
	}
}

func TestStorageSize(t *testing.T) {
	core, runner, dir := storageCore(t)
	makeFake(t, core, runner)
	options := standard
	options.Storage, options.StorageGB, options.Hosts = "fake", 33, 1
	if _, err := core.Deploy(context.Background(), options); err != nil {
		t.Fatal(err)
	}
	if last := strings.Join(runner.commands, "\n"); !strings.Contains(last, "-data.qcow2 33G") || !strings.Contains(read(t, filepath.Join(dir, "requests.log")), `"size_gb":33`) {
		t.Errorf("ran %s", last)
	}
}

func TestAttachStorage(t *testing.T) {
	ctx := context.Background()
	core, runner, dir := storageCore(t)
	zones := &fakeZones{}
	core.newZoneMaker = func(string) zoneMaker { return zones }
	makeFake(t, core, runner)
	env, err := core.Deploy(ctx, standard)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := core.AttachStorage(ctx, "fake", "fake", env.Name, 0); !errors.Is(err, errkind.ErrConflict) {
		t.Errorf("with VMs that do not run: %v", err)
	}
	for _, vm := range env.VMs {
		runner.running += "\n" + vm.Name
	}
	// CloudStack does not take it
	zones.failPools = errors.New("no")
	if _, err := core.AttachStorage(ctx, "fake", "fake", env.Name, 11); err == nil {
		t.Error("expected an error")
	}
	if saved, _ := core.store.Get(env.Name); saved.Storage != "" || !strings.Contains(runner.scripts["10.5.0.2"], "remove-the-pool") {
		t.Errorf("it was not undone: %+v", saved)
	}
	zones.failPools, zones.pools = nil, nil
	result, err := core.AttachStorage(ctx, "fake", "fake", env.Name, 11)
	if err != nil || !result.Added || !slices.Equal(result.Pools, []string{"Fake1"}) || len(zones.pools) != 1 || zones.pools[0].Details["group"] != "g" {
		t.Fatalf("got %+v, %v, %+v", result, err, zones.pools)
	}
	if all := strings.Join(runner.commands, "\n"); !strings.Contains(all, "--config --live") || !strings.Contains(all, "-data.qcow2 11G") {
		t.Errorf("ran %s", all)
	}
	if text := read(t, core.store.Path(env.Name, "marvin.cfg")); !strings.Contains(text, "primary1") || strings.Count(text, "Fake1") != 1 {
		t.Errorf("config: %s", text)
	}
	if requests := read(t, filepath.Join(dir, "requests.log")); !strings.Contains(requests, `"disk":"/dev/vdb"`) {
		t.Error("the host does not know its disk")
	}
	if _, err := core.AttachStorage(ctx, "fake", "fake", env.Name, 0); !errors.Is(err, errkind.ErrConflict) {
		t.Errorf("a second time: %v", err)
	}
	if err := core.RemoveServer(ctx, "fake", "fake"); !errors.Is(err, errkind.ErrConflict) {
		t.Errorf("removed while it is used: %v", err)
	}
}

func TestConnectServer(t *testing.T) {
	ctx := context.Background()
	core, runner, _ := storageCore(t)
	key := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(key, []byte("s3cret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, options := range []map[string]string{nil, {"key": "/nowhere"}, {"key": key, "other": "x"}} {
		if _, err := core.ConnectServer(ctx, "fake", "fake", "10.1.1.1", options); !errors.Is(err, errkind.ErrUsage) {
			t.Errorf("%v: got %v", options, err)
		}
	}
	status, err := core.ConnectServer(ctx, "fake", "mine", "10.1.1.1", map[string]string{"key": key})
	if err != nil || status.VM != "" || status.Address != "10.1.1.1" {
		t.Fatalf("got %+v, %v", status, err)
	}
	options := standard
	options.Storage = "mine"
	env, err := core.Deploy(ctx, options)
	if err != nil {
		t.Fatal(err)
	}
	// Its destroy has a script, which cannot run on a server that is not ours
	if err := core.Destroy(ctx, env.Name); err != nil {
		t.Fatal(err)
	}
	if runner.scripts["10.1.1.1"] != "" {
		t.Errorf("ran %s", runner.scripts["10.1.1.1"])
	}
	if err := core.StopServer(ctx, "fake", "mine"); !errors.Is(err, errkind.ErrUsage) {
		t.Errorf("stop: got %v", err)
	}
	if err := core.RemoveServer(ctx, "fake", "mine"); err != nil {
		t.Error(err)
	}
}

func TestServersOfAgents(t *testing.T) {
	ctx := context.Background()
	core, runner, _ := storageCore(t)
	makeFake(t, core, runner)
	core.owner, core.agentMaxEnvs, core.agentMaxMemoryGB, core.agentExpiry = "agent/x", 2, 20, 3600e9
	for name, do := range map[string]func(context.Context, string, string) error{"remove": core.RemoveServer, "stop": core.StopServer} {
		if err := do(ctx, "fake", "fake"); !errors.Is(err, errkind.ErrDenied) {
			t.Errorf("%s: got %v", name, err)
		}
	}
	options := standard // has 20 GB
	options.Storage = "fake"
	if _, err := core.PlanDeploy(ctx, options); err != nil {
		t.Errorf("agents can use it: %v", err)
	}
	err := core.store.UpdateServers(func(all []state.Server) ([]state.Server, error) {
		all[0].Owner = "agent/y"
		return all, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := core.PlanDeploy(ctx, options); !errors.Is(err, errkind.ErrDenied) {
		t.Errorf("its memory counts: %v", err)
	}
}

// The example must work with what it gets, without its own server.
func TestExample(t *testing.T) {
	core, _, _ := storageCore(t)
	core.extensionDirs = []string{"../../examples/extensions"}
	listing, err := core.ListStorage(context.Background())
	if err != nil || len(listing.Extensions) != 1 || listing.Extensions[0].Error != "" || listing.Extensions[0].Create == nil {
		t.Fatalf("got %+v, %v", listing, err)
	}
	_, err = core.ConnectServer(context.Background(), "example-nfs", "x1", "127.0.0.2", map[string]string{"dir": "/x"})
	if err != nil && !strings.Contains(err.Error(), "no NFS server answers") {
		t.Error(err)
	}
}
