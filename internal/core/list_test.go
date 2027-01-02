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
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/shapeblue/mbx/internal/config"
	"github.com/shapeblue/mbx/internal/infra"
	"github.com/shapeblue/mbx/internal/state"
)

// fakeRunner answers commands from a table. Commands not in it fail.
type fakeRunner map[string]string

func (f fakeRunner) Output(_ context.Context, name string, args ...string) (string, error) {
	command := strings.Join(append([]string{name}, args...), " ")
	for prefix, out := range f {
		if strings.HasPrefix(command, prefix) {
			return out, nil
		}
	}
	return "", errors.New("failed: " + command)
}

func (f fakeRunner) Run(ctx context.Context, command infra.Command) error {
	_, err := f.Output(ctx, command.Name, command.Args...)
	return err
}

func newCore(t *testing.T, runner fakeRunner, envs map[string][]string) *Core {
	t.Helper()
	dir := t.TempDir()
	index := ""
	for name, vms := range envs {
		index += name + "\n"
		if err := os.Mkdir(filepath.Join(dir, name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name, "list"), []byte(strings.Join(vms, "\n")), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "boxes.list"), []byte(index), 0o644); err != nil {
		t.Fatal(err)
	}
	return New(&config.Config{BoxesDir: dir, LibvirtURI: "test:///", NFSDir: t.TempDir(), JobsDir: t.TempDir()},
		Options{Runner: runner, Progress: io.Discard})
}

func TestListKVM(t *testing.T) {
	core := newCore(t, fakeRunner{
		"virsh -c test:/// list --name --all":           "mbxt-kvm-el9\nmbxt-kvm-el8\nqa1-a-mgmt1\nqa1-a-host1\nother\n\n",
		"virsh -c test:/// list --name --state-running": "qa1-a-mgmt1\n\n",
		"getent hosts qa1-a-mgmt1":                      "172.20.0.105    qa1-a-mgmt1\n",
	}, map[string][]string{"qa1-a-1234-kvm": {"qa1-a-mgmt1", "qa1-a-host1", "qa1-a-host2"}})

	listing, err := core.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []VM{
		{Name: "qa1-a-mgmt1", Roles: []state.Role{state.Management}, State: Running, IP: "172.20.0.105", URL: "http://172.20.0.105:8080/client"},
		{Name: "qa1-a-host1", Roles: []state.Role{state.Host}, State: Stopped},
		{Name: "qa1-a-host2", Roles: []state.Role{state.Host}, State: Missing},
	}
	if len(listing.Envs) != 1 || !reflect.DeepEqual(listing.Envs[0].VMs, want) {
		t.Errorf("got  %+v\nwant %+v", listing.Envs, want)
	}
	if want := []string{"mbxt-kvm-el8", "mbxt-kvm-el9"}; !reflect.DeepEqual(listing.Templates, want) {
		t.Errorf("templates: got %v, want %v", listing.Templates, want)
	}
}

func TestListVMware(t *testing.T) {
	runner := fakeRunner{
		"virsh -c test:/// list": "a-host1\n",
		"getent hosts a-host1":   "172.20.0.60 a-host1\n",
		"sshpass":                `   hostName = "vc", ` + "\n" + `   ipAddress = "172.20.0.61", ` + "\n" + `   ipAddress = "fe80::1",`,
	}
	envs := map[string][]string{"qa1-a-1234-vmw": {"a-host1"}}
	want := VM{Name: "qa1-a-1234-vmw-vcsvr", State: Running, IP: "172.20.0.61", URL: "https://172.20.0.61/"}

	for _, test := range []struct {
		name string
		want VM
	}{{"up", want}, {"unreachable", VM{Name: want.Name, State: Unknown}}} {
		if test.name == "unreachable" {
			delete(runner, "sshpass")
		}
		listing, err := newCore(t, runner, envs).List(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if vms := listing.Envs[0].VMs; len(vms) != 2 || !reflect.DeepEqual(vms[1], test.want) {
			t.Errorf("%s: got %+v, want %+v", test.name, vms, test.want)
		}
	}
}

func TestListLibvirtFails(t *testing.T) {
	if _, err := newCore(t, fakeRunner{}, nil).List(context.Background()); err == nil {
		t.Error("expected an error")
	}
}
