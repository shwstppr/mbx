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

package state

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestListWithoutEnvironments(t *testing.T) {
	envs, err := Store{Dir: filepath.Join(t.TempDir(), "missing")}.List()
	if err != nil || len(envs) != 0 {
		t.Errorf("got %v, %v", envs, err)
	}
}

func TestListLegacy(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "boxes.list"), "qa12-my-test-2fcd26d4-kvm\ndev1-feature-xcp\n")
	write(t, filepath.Join(dir, "qa12-my-test-2fcd26d4-kvm", "list"), "a-mgmt1\na-host1\n")

	envs, err := Store{Dir: dir}.List()
	if err != nil {
		t.Fatal(err)
	}
	want := []Env{
		{Name: "qa12-my-test-2fcd26d4-kvm", Kind: "qa", Slot: 12, Hypervisor: "kvm", VMs: []string{"a-mgmt1", "a-host1"}},
		{Name: "dev1-feature-xcp", Kind: "dev", Slot: 1, Hypervisor: "xcp"},
	}
	if !reflect.DeepEqual(envs, want) {
		t.Errorf("got  %+v\nwant %+v", envs, want)
	}
}

func TestSaveAndLoad(t *testing.T) {
	store := Store{Dir: t.TempDir()}
	env := Env{Name: "anything", Kind: "qa", Slot: 3, Hypervisor: "kvm", VMs: []string{"vm1"}}
	if err := store.Save(env); err != nil {
		t.Fatal(err)
	}
	env.Version = Version
	got, err := store.Load("anything")
	if err != nil || !reflect.DeepEqual(got, env) {
		t.Errorf("got %+v, %v, want %+v", got, err, env)
	}
	files, _ := os.ReadDir(filepath.Join(store.Dir, "anything"))
	if len(files) != 1 {
		t.Errorf("temporary files were left behind: %v", files)
	}
}

func TestLoadErrors(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "newer", "env.json"), `{"version": 99, "name": "newer"}`)
	write(t, filepath.Join(dir, "broken", "env.json"), `{`)
	for name, want := range map[string]string{
		"newer":    "newer mbx",
		"broken":   "reading env.json",
		"unknown":  "known form",
		"../other": "invalid environment name",
		"":         "invalid environment name",
	} {
		if _, err := (Store{Dir: dir}).Load(name); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: got error %v, want %q", name, err, want)
		}
	}
}
