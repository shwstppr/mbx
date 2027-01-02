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
	"encoding/json"
	"errors"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shapeblue/mbx/internal/errkind"
	"github.com/shapeblue/mbx/internal/infra"
	"github.com/shapeblue/mbx/internal/state"
)

// deployRunner plays a host where all VMs boot at once. It keeps the scripts that
// run on each VM.
type deployRunner struct {
	mu       sync.Mutex
	commands []string
	scripts  map[string]string
	fail     string
	cloning  atomic.Int32
	running  string
	metadata string
	// results are what scripts on a server give back
	results string
}

func (r *deployRunner) Output(_ context.Context, name string, args ...string) (string, error) {
	if name == "virt-clone" {
		if r.cloning.Add(1) > 1 {
			return "", errors.New("virt-clone fails when another one is running")
		}
		time.Sleep(10 * time.Millisecond)
		r.cloning.Add(-1)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	command := strings.Join(append([]string{name}, args...), " ")
	switch {
	case strings.HasSuffix(command, "list --name --all"):
		return "mbxt-kvm-el8\nmbxt-kvm-el9\nmbxt-kvm-ubuntu24\nqa1-other-kvm-host1\n" + r.running + "\n", nil
	case strings.HasSuffix(command, "list --name --state-running"):
		return "mbxt-kvm-el9\n" + r.running + "\n", nil
	case strings.Contains(command, "net-dumpxml"):
		return "<network><ip address='10.5.0.1' netmask='255.255.0.0'></ip></network>", nil
	case name == "ping":
		return "", errors.New("no answer")
	case strings.Contains(command, "domiflist"):
		return " vnet0  network  monkeynet  virtio  52:54:00:aa:bb:cc\n", nil
	case name == "getent" && strings.Contains(command, serverPrefix):
		return "10.5.0.2 x", nil
	case name == "getent":
		if i := strings.LastIndex(command, "-mgmt"); i >= 0 {
			return "10.5.0.6" + string(command[i+5]-1) + " x", nil
		}
		return "10.5.0.7" + command[len(command)-1:] + " x", nil
	}
	r.commands = append(r.commands, command)
	return "", nil
}

func (r *deployRunner) Run(_ context.Context, command infra.Command) error {
	script := ""
	if command.Stdin != nil {
		buffer := new(strings.Builder)
		if _, err := io.Copy(buffer, command.Stdin); err != nil {
			return err
		}
		script = buffer.String()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	line := strings.Join(command.Args, " ")
	for _, arg := range command.Args {
		if host, ok := strings.CutPrefix(arg, "root@"); ok {
			r.scripts[strings.Split(host, ":")[0]] += line + "\n" + script
		}
	}
	if strings.Contains(line, "cat /root/.mbx-result") {
		io.WriteString(command.Output, r.results)
	}
	if strings.HasSuffix(line, "metadata.ini") {
		io.WriteString(command.Output, r.metadata)
	}
	if r.fail != "" && strings.Contains(script, r.fail) {
		return errors.New("script failed")
	}
	return nil
}

func deployCore(t *testing.T) (*Core, *deployRunner) {
	t.Helper()
	runner := &deployRunner{scripts: map[string]string{}}
	core := newCore(t, nil, nil)
	core.root = "../.."
	core.runner, core.libvirt.Runner = runner, runner
	return core, runner
}

var standard = DeployOptions{Name: "a", Type: Standard, MgmtTemplate: "mbxt-kvm-el8", HostTemplate: "mbxt-kvm-el8", Repo: "http://repo/el8", Hosts: 2, Servers: 1}

func TestDeploy(t *testing.T) {
	core, runner := deployCore(t)
	env, err := core.Deploy(context.Background(), standard)
	if err != nil {
		t.Fatal(err)
	}
	// Slot 1 belongs to a VM of another installation
	if env.Slot != 2 || env.Status != state.Deployed || !strings.HasPrefix(env.Name, "qa2-a-") {
		t.Errorf("got %+v", env)
	}
	if saved, err := core.store.Get(env.Name); err != nil || saved.Status != state.Deployed || !reflect.DeepEqual(saved.VMs, env.VMs) {
		t.Errorf("saved %+v, %v", saved, err)
	}
	for ip, want := range map[string]struct{ has, hasNot string }{
		"10.5.0.60": {"cloudstack-setup-management", "yum install -y cloudstack-agent"},
		"10.5.0.71": {"yum install -y cloudstack-agent", "cloudstack-setup-management"},
		"10.5.0.72": {"yum install -y cloudstack-agent", "cloudstack-setup-management"},
	} {
		got := runner.scripts[ip]
		if !strings.Contains(got, want.has) || strings.Contains(got, want.hasNot) || !strings.Contains(got, "REPO='http://repo/el8'") {
			t.Errorf("%s ran: %s", ip, got)
		}
	}

	data, err := os.ReadFile(core.store.Path(env.Name, "marvin.cfg"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"http://10.5.0.71", "http://10.5.0.72", "10.5.2.1\"", "10.5.2.250", "200-299", "10.5.0.0/16", "nfs://10.5.0.1" + core.nfsDir + "/" + env.Name + "/primary1"} {
		if !strings.Contains(string(data), want) {
			t.Errorf("%s is not in marvin.cfg", want)
		}
	}
	if strings.Contains(string(data), "172.20") || strings.Contains(string(data), "${") {
		t.Errorf("marvin.cfg has values of the template:\n%s", data)
	}
}

func TestDeployDev(t *testing.T) {
	core, runner := deployCore(t)
	env, err := core.Deploy(context.Background(), DeployOptions{Name: "a", Type: Dev, HostTemplate: "mbxt-kvm-el8", Hosts: 1, Servers: 1})
	if err != nil {
		t.Fatal(err)
	}
	if env.Slot != 2 || env.Kind != "dev" || len(env.VMs) != 1 {
		t.Errorf("got %+v", env)
	}
	if got := runner.scripts["10.5.0.71"]; !strings.Contains(got, "java-17-openjdk") || strings.Contains(got, "cloudstack-agent\n") {
		t.Errorf("ran: %s", got)
	}
	data, _ := os.ReadFile(core.store.Path(env.Name, "marvin.cfg"))
	if strings.Count(string(data), `"url": "http://`) != 1 {
		t.Errorf("marvin.cfg must have one host:\n%s", data)
	}
}

func TestDeployAllInOne(t *testing.T) {
	core, runner := deployCore(t)
	options := standard
	options.Type, options.Hosts = AllInOne, 1
	env, err := core.Deploy(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}
	if len(env.VMs) != 1 || len(env.With(state.Management)) != 1 || len(env.With(state.Host)) != 1 {
		t.Errorf("got %+v", env)
	}
	if all := strings.Join(runner.commands, "\n"); !strings.Contains(all, "setmaxmem "+env.VMs[0].Name+" 12G") ||
		!strings.Contains(all, "setmem "+env.VMs[0].Name+" 12G") {
		t.Errorf("the VM does not get its memory:\n%s", all)
	}
	got := runner.scripts["10.5.0.71"]
	position := 0
	for _, want := range []string{"cloudstack-setup-management", "nfs-server", "yum install -y cloudstack-agent"} {
		i := strings.Index(got, want)
		if i < position {
			t.Errorf("%q is missing or in the wrong order", want)
		}
		position = i
	}
	if !strings.Contains(got, "RESERVED_MB='5120'") {
		t.Error("no memory is reserved for the management server")
	}
	data, _ := os.ReadFile(core.store.Path(env.Name, "marvin.cfg"))
	if strings.Count(string(data), "nfs://10.5.0.71/export/mbx/") != 3 || !strings.Contains(string(data), `"gateway": "10.5.0.1"`) {
		t.Errorf("got marvin.cfg:\n%s", data)
	}
	if files, _ := os.ReadDir(core.nfsDir); len(files) != 0 {
		t.Errorf("made storage on the machine: %v", files)
	}
}

func TestDeployLocalBuild(t *testing.T) {
	core, runner := deployCore(t)
	dir := t.TempDir()
	options := standard
	options.Repo = dir
	if _, err := core.Deploy(context.Background(), options); !errors.Is(err, errkind.ErrNotFound) {
		t.Errorf("got %v without packages", err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "el8", "repodata"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"el8/repodata/repomd.xml", "el8/a.rpm"} {
		if err := os.WriteFile(filepath.Join(dir, file), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := core.Deploy(context.Background(), options); err != nil {
		t.Fatal(err)
	}
	got := runner.scripts["10.5.0.60"]
	if !strings.Contains(got, filepath.Join(dir, "el8", "a.rpm")) || !strings.Contains(got, "REPO='file:///opt/mbx-packages'") {
		t.Errorf("ran: %s", got)
	}
}

func TestFailedDeployIsKept(t *testing.T) {
	core, runner := deployCore(t)
	runner.fail = "cloudstack-setup-databases"
	env, err := core.Deploy(context.Background(), standard)
	if err == nil || !strings.Contains(err.Error(), "-mgmt1: script failed") {
		t.Errorf("got %v", err)
	}
	if step, fix := errkind.Details(err); step != "install CloudStack" || !strings.Contains(fix, "mbx destroy "+env.Name) {
		t.Errorf("got step %q, fix %q", step, fix)
	}
	if saved, err := core.store.Get(env.Name); err != nil || saved.Status != state.Failed {
		t.Errorf("saved %+v, %v", saved, err)
	}
}

func TestDeployChecks(t *testing.T) {
	core, runner := deployCore(t)
	for _, test := range []struct {
		change func(*DeployOptions)
		want   error
	}{
		{func(o *DeployOptions) { o.Name = "not ok" }, errkind.ErrUsage},
		{func(o *DeployOptions) { o.Name = strings.Repeat("x", 33) }, errkind.ErrUsage},
		{func(o *DeployOptions) { o.Hosts = 3 }, errkind.ErrUsage},
		{func(o *DeployOptions) { o.Type = AllInOne }, errkind.ErrUsage}, // with two hosts
		{func(o *DeployOptions) { o.Type = "nope" }, errkind.ErrUsage},
		{func(o *DeployOptions) { o.HostTemplate = "mbxt-vmware8" }, errkind.ErrUsage},
		{func(o *DeployOptions) { o.MgmtTemplate = "mbxt-nope" }, errkind.ErrNotFound},
		{func(o *DeployOptions) { o.MgmtTemplate = "mbxt-kvm-el9" }, errkind.ErrConflict}, // it is running
	} {
		options := standard
		test.change(&options)
		if _, err := core.Deploy(context.Background(), options); !errors.Is(err, test.want) {
			t.Errorf("%+v: got %v", options, err)
		}
		if _, err := core.PlanDeploy(context.Background(), options); !errors.Is(err, test.want) {
			t.Errorf("%+v: the plan got %v", options, err)
		}
	}
	plan, err := core.PlanDeploy(context.Background(), standard)
	if err != nil || plan.MemoryGB != 20 || len(plan.VMs) != 3 || plan.VMs[0].Name != "a-mgmt1" || plan.VMs[2].Repo != "http://repo/el8" {
		t.Errorf("got plan %+v, %v", plan, err)
	}
	runner.commands = slices.DeleteFunc(runner.commands, func(command string) bool {
		return strings.HasPrefix(command, "ip -o route get") // only reads
	})
	if envs, _ := core.store.List(); len(envs) != 0 || len(runner.commands) != 0 {
		t.Errorf("changed something: %v, %v", envs, runner.commands)
	}
}

func TestMarvinConfigMatchesTheOldOne(t *testing.T) {
	template, err := os.ReadFile("../../marvin/kvm.cfg")
	if err != nil {
		t.Fatal(err)
	}
	net := network{gateway: netip.MustParseAddr("172.20.0.1"), slot: 3}
	got, err := marvinConfig(string(template), net, []string{"172.20.0.61", "172.20.0.62"}, nfsExport{"172.20.0.1", "/export/testing/x"})
	if err != nil {
		t.Fatal(err)
	}
	// What envsubst made of it in mbx-legacy
	old := strings.NewReplacer("${vlan}", "300-399", "${public_start}", "172.20.3.1", "${public_end}", "172.20.3.125",
		"${pod_start}", "172.20.3.126", "${pod_end}", "172.20.3.250", "${host1}", "172.20.0.61", "${host2}", "172.20.0.62",
		"${storage_path}", "/export/testing/x").Replace(string(template))
	var want map[string]any
	if err := json.Unmarshal([]byte(old), &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}
}

func TestPrefixWriter(t *testing.T) {
	var out strings.Builder
	w := &prefixWriter{prefix: "vm: ", w: &out}
	for _, part := range []string{"a", "b\nc\n", "d"} {
		if _, err := w.Write([]byte(part)); err != nil {
			t.Fatal(err)
		}
	}
	if out.String() != "vm: ab\nvm: c\n" {
		t.Errorf("got %q", out.String())
	}
}

func TestDeployUbuntu(t *testing.T) {
	core, runner := deployCore(t)
	dir := t.TempDir()
	for _, file := range []string{"el8/repodata/repomd.xml", "el8/a.rpm", "debian/Packages", "debian/Packages.gz", "debian/Release", "debian/a.deb"} {
		path := filepath.Join(dir, file)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, repo := range []string{"", dir} {
		runner.scripts = map[string]string{}
		options := standard
		options.HostTemplate, options.Hosts, options.Repo = UbuntuTemplate, 1, repo
		env, err := core.Deploy(context.Background(), options)
		if err != nil {
			t.Fatal(err)
		}
		if env.VMs[0].OS != "el8" || env.VMs[1].OS != "debian" {
			t.Errorf("got %+v", env.VMs)
		}
		server, host := runner.scripts["10.5.0.60"], runner.scripts["10.5.0.71"]
		if !strings.Contains(server, "yum install") || strings.Contains(server, "apt-get") || !strings.Contains(host, "apt-get install -y cloudstack-agent") || strings.Contains(host, "yum") {
			t.Errorf("the server ran: %s\nthe host ran: %s", server, host)
		}
		if repo == "" && (!strings.Contains(server, "/el8/4.22'") || !strings.Contains(host, "/debian/4.22'")) {
			t.Error("wrong default packages")
		}
		if repo != "" && (!strings.Contains(server, "/el8/a.rpm") || !strings.Contains(host, "/debian/a.deb") || !strings.Contains(host, "/debian/Packages.gz")) {
			t.Error("wrong packages of the build")
		}
	}
}

func TestDeployServers(t *testing.T) {
	core, runner := deployCore(t)
	options := standard
	options.Hosts, options.Servers = 1, 3
	env, err := core.Deploy(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}
	if len(env.With(state.Management)) != 3 {
		t.Errorf("got %+v", env.VMs)
	}
	first := runner.scripts["10.5.0.60"]
	if !strings.Contains(first, "--deploy-as") || !strings.Contains(first, "SERVERS='10.5.0.60,10.5.0.61,10.5.0.62'") {
		t.Errorf("the first server ran: %s", first)
	}
	for _, ip := range []string{"10.5.0.61", "10.5.0.62"} {
		got := runner.scripts[ip]
		if strings.Contains(got, "--deploy-as") || !strings.Contains(got, `cloud:cloud@"$DATABASE"`) || !strings.Contains(got, "DATABASE='10.5.0.60'") {
			t.Errorf("%s ran: %s", ip, got)
		}
	}

	// No other server may start without the database
	core, runner = deployCore(t)
	runner.fail = "--deploy-as"
	if _, err := core.Deploy(context.Background(), options); err == nil {
		t.Error("expected an error")
	}
	if strings.Contains(runner.scripts["10.5.0.61"], `"$DATABASE"`) {
		t.Error("another server was set up after the first one failed")
	}
}
