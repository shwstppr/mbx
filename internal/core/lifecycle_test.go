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
	"reflect"
	"strings"
	"testing"

	"github.com/shapeblue/mbx/internal/errkind"
	"github.com/shapeblue/mbx/internal/infra"
)

// recorder answers like its fakeRunner, and keeps the commands that change things.
type recorder struct {
	fakeRunner
	changes []string
	fail    string
}

func (r *recorder) Output(ctx context.Context, name string, args ...string) (string, error) {
	command := strings.Join(append([]string{name}, args...), " ")
	if out, err := r.fakeRunner.Output(ctx, name, args...); err == nil {
		return out, nil
	}
	r.changes = append(r.changes, strings.TrimPrefix(command, "virsh -c test:/// "))
	if r.fail != "" && strings.Contains(command, r.fail) {
		return "", errors.New("failed: " + command)
	}
	return "", nil
}

func (r *recorder) Run(ctx context.Context, command infra.Command) error {
	_, err := r.Output(ctx, command.Name, command.Args...)
	return err
}

// setup has two environments, one with a name that starts with the other's.
func setup(t *testing.T) (*Core, *recorder) {
	t.Helper()
	runner := &recorder{fakeRunner: fakeRunner{
		"virsh -c test:/// list --name --all":           "up\ndown\nother\n",
		"virsh -c test:/// list --name --state-running": "up\nother\n",
		"getent hosts up":                               "",
		"virsh -c test:/// domiflist up":                "",
		"virsh -c test:/// net-dhcp-leases":             "",
		"virsh -c test:/// pool-list --name":            "qa1-a-1-kvm\nqa1-a-1-kvm-2-kvm\n",
	}}
	core := newCore(t, runner.fakeRunner, map[string][]string{
		"qa1-a-1-kvm": {"up", "down", "gone"}, "qa1-a-1-kvm-2-kvm": {"other"},
	})
	core.runner, core.libvirt.Runner = runner, runner
	return core, runner
}

func TestStartAndStop(t *testing.T) {
	core, runner := setup(t)
	if err := core.Start(context.Background(), "qa1-a-1-kvm"); !errors.Is(err, errkind.ErrNotFound) {
		t.Errorf("a missing VM must be reported, got %v", err)
	}
	if err := core.Stop(context.Background(), "qa1-a-1-kvm"); err != nil {
		t.Error(err)
	}
	if want := []string{"start down", "destroy up"}; !reflect.DeepEqual(runner.changes, want) {
		t.Errorf("got %q, want %q", runner.changes, want)
	}
}

func TestUnknownEnvironment(t *testing.T) {
	core, runner := setup(t)
	for _, name := range []string{"", "qa1", "qa1-a-1", ".*", "..", "../x"} {
		for _, do := range []func(context.Context, string) error{core.Start, core.Stop, core.Destroy} {
			if err := do(context.Background(), name); !errors.Is(err, errkind.ErrNotFound) {
				t.Errorf("%q: got %v", name, err)
			}
		}
	}
	if len(runner.changes) != 0 {
		t.Errorf("changed something: %q", runner.changes)
	}
}

func TestDestroy(t *testing.T) {
	core, runner := setup(t)
	storage := filepath.Join(core.nfsDir, "qa1-a-1-kvm")
	// What cannot be deleted without sudo
	if err := os.MkdirAll(filepath.Join(storage, "primary1", "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(storage, "primary1"), 0o555); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(filepath.Join(storage, "primary1"), 0o755)

	plan, err := core.PlanDestroy(context.Background(), "qa1-a-1-kvm")
	if err != nil || len(plan.VMs) != 2 || plan.Storage != storage || len(runner.changes) != 0 {
		t.Errorf("got plan %+v, %v, changes %q", plan, err, runner.changes)
	}

	runner.fail = "undefine up"
	if err := core.Destroy(context.Background(), "qa1-a-1-kvm"); err == nil {
		t.Error("expected an error")
	}
	if _, err := core.store.Get("qa1-a-1-kvm"); err != nil {
		t.Errorf("must stay on the list after a failure: %v", err)
	}

	runner.fail, runner.changes = "", nil
	if err := core.Destroy(context.Background(), "qa1-a-1-kvm"); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"destroy up", "undefine up --nvram --snapshots-metadata", "undefine down --nvram --snapshots-metadata",
		"pool-destroy qa1-a-1-kvm", "pool-undefine qa1-a-1-kvm", "sudo -n rm -fr " + storage,
	}
	if !reflect.DeepEqual(runner.changes, want) {
		t.Errorf("got  %q\nwant %q", runner.changes, want)
	}
	if _, err := os.Stat(filepath.Join(core.store.Dir, "qa1-a-1-kvm")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("its directory was kept: %v", err)
	}
	// The old script removed every environment with a name like it from the list
	if envs, err := core.store.List(); err != nil || len(envs) != 1 || envs[0].Name != "qa1-a-1-kvm-2-kvm" {
		t.Errorf("got %v, %v", envs, err)
	}
}

// Files of root on the storage are deleted by a VM, as that needs no sudo here.
func TestDestroyStorageOfRoot(t *testing.T) {
	core, runner := deployCore(t)
	env, err := core.Deploy(context.Background(), standard)
	if err != nil {
		t.Fatal(err)
	}
	storage := filepath.Join(core.nfsDir, env.Name)
	if !canRemove(storage) {
		t.Error("a new environment must not need the VM")
	}
	locked := filepath.Join(storage, "primary1", "KVMHA")
	if err := os.MkdirAll(filepath.Join(locked, "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0o555); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(locked, 0o755)
	runner.running = env.Name + "-mgmt1\n" + env.Name + "-host1"
	runner.commands, runner.scripts = nil, map[string]string{}
	if err := core.Destroy(context.Background(), env.Name); err != nil {
		t.Fatal(err)
	}
	if got := runner.scripts["10.5.0.60"]; !strings.Contains(got, "STORAGE='10.5.0.1:"+storage+"'") {
		t.Errorf("the management server got %q", got)
	}
	if first := runner.commands[0]; !strings.HasSuffix(first, "destroy "+env.Name+"-host1") {
		t.Errorf("the host must stop first, got %q", runner.commands)
	}
}
