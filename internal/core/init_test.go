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
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/shapeblue/mbx/internal/errkind"
)

// initRunner is a libvirt with or without the network and the template.
type initRunner struct {
	fakeRunner
	changes []string
	xml     string
	fail    string
}

func (r *initRunner) Output(ctx context.Context, name string, args ...string) (string, error) {
	command := strings.Join(args[2:], " ")
	if out, err := r.fakeRunner.Output(ctx, name, args...); err == nil {
		return out, nil
	}
	if r.fail != "" && strings.HasPrefix(command, r.fail) {
		return "", errors.New("libvirt failed")
	}
	if args[2] == "define" || args[2] == "net-define" {
		data, err := os.ReadFile(args[3])
		if err != nil {
			return "", err
		}
		r.xml += string(data)
		command = args[2]
	}
	r.changes = append(r.changes, command)
	return "", nil
}

func initCore(t *testing.T, answers fakeRunner) (*Core, *initRunner) {
	t.Helper()
	runner := &initRunner{fakeRunner: answers}
	core := newCore(t, nil, nil)
	core.root, core.templatesDir = "../..", t.TempDir()
	core.network = netip.MustParsePrefix("10.7.0.0/16")
	core.runner, core.libvirt.Runner = runner, runner
	return core, runner
}

func TestInitNetwork(t *testing.T) {
	empty := fakeRunner{"virsh -c test:/// net-list": "default\n"}
	core, runner := initCore(t, empty)
	if err := core.initNetwork(context.Background()); err != nil {
		t.Fatal(err)
	}
	if want := []string{"net-define", "net-start monkeynet", "net-autostart monkeynet"}; !slices.Equal(runner.changes, want) {
		t.Errorf("got %q, want %q", runner.changes, want)
	}
	for _, want := range []string{"address='10.7.0.1'", "start='10.7.0.50' end='10.7.0.254'", "<bridge stp="} {
		if !strings.Contains(runner.xml, want) {
			t.Errorf("%s is not in the network:\n%s", want, runner.xml)
		}
	}

	// It must not stay when it cannot start
	core, runner = initCore(t, empty)
	runner.fail = "net-start"
	if err := core.initNetwork(context.Background()); err == nil || !strings.Contains(err.Error(), "config file") {
		t.Errorf("got %v", err)
	}
	if want := []string{"net-define", "net-undefine monkeynet"}; !slices.Equal(runner.changes, want) {
		t.Errorf("got %q, want %q", runner.changes, want)
	}
}

func TestInitTemplate(t *testing.T) {
	core, runner := initCore(t, fakeRunner{"virsh -c test:/// list": "other\n"})
	disk := filepath.Join(core.templatesDir, "kvm-el8.qcow2")
	if err := os.WriteFile(disk, []byte("disk"), 0o644); err != nil {
		t.Fatal(err)
	}
	const md5OfDisk = "75688b0220ad16c4e02152b6c2b56424"
	if err := core.initTemplate(context.Background(), DefaultTemplate, md5OfDisk, ""); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(runner.changes, []string{"define"}) || !strings.Contains(runner.xml, "<source file='"+disk+"'/>") {
		t.Errorf("got %q:\n%s", runner.changes, runner.xml)
	}
}

// What exists is left alone, also the template of another installation.
func TestInitAgain(t *testing.T) {
	disk := filepath.Join(t.TempDir(), "kvm-el8.qcow2")
	if err := os.WriteFile(disk, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	core, runner := initCore(t, fakeRunner{
		"virsh -c test:/// net-list": "monkeynet\n",
		netXML:                       dumpXML("172.20"),
		"virsh -c test:/// list":     "mbxt-kvm-el8\n",
		"virsh -c test:/// domblklist mbxt-kvm-el8": " Target   Source\n-----------\n hda      " + disk + "\n\n",
	})
	if err := core.Init(context.Background(), []string{DefaultTemplate}, ""); err != nil {
		t.Fatal(err)
	}
	if len(runner.changes) != 0 {
		t.Errorf("changed something: %q", runner.changes)
	}
	if err := core.Init(context.Background(), []string{"mbxt-nope"}, ""); !errors.Is(err, errkind.ErrNotFound) {
		t.Errorf("got %v", err)
	}
}
