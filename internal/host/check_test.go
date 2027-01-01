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

package host

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/shapeblue/mbx/internal/config"
	"github.com/shapeblue/mbx/internal/infra"
)

type libvirt struct{ err error }

func (l libvirt) Output(context.Context, string, ...string) (string, error) { return "", l.err }
func (l libvirt) Run(context.Context, infra.Command) error                  { return l.err }

// machine returns a checker for a machine with files.
func machine(t *testing.T, files map[string]string, missing ...string) Checker {
	t.Helper()
	root := t.TempDir()
	for name, content := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	nfs := filepath.Join(root, "export", "testing")
	if err := os.MkdirAll(nfs, 0o755); err != nil {
		t.Fatal(err)
	}
	return Checker{
		Config: &config.Config{BoxesDir: filepath.Join(root, "boxes"), TemplatesDir: filepath.Join(root, "x", "templates"),
			NFSDir: nfs, LibvirtURI: "test:///"},
		Runner: libvirt{}, Root: root,
		LookPath: func(program string) (string, error) {
			if slices.Contains(missing, program) {
				return "", errors.New("not found")
			}
			return "/usr/bin/" + program, nil
		},
	}
}

func find(t *testing.T, results []Result, name string) Result {
	t.Helper()
	for _, result := range results {
		if result.Name == name {
			return result
		}
	}
	t.Fatalf("there is no check %s", name)
	return Result{}
}

const ubuntu = "PRETTY_NAME=\"Ubuntu 24.04.3 LTS\"\nID=ubuntu\nVERSION_ID=\"24.04\"\n"

func TestGoodMachine(t *testing.T) {
	c := machine(t, map[string]string{
		"etc/os-release": ubuntu, "dev/kvm": "", "sys/module/kvm_amd/parameters/nested": "1\n",
		"proc/meminfo": "MemTotal:       32000000 kB\n",
	})
	exports := filepath.Dir(c.Config.NFSDir) + " *(rw)\n"
	if err := os.WriteFile(filepath.Join(c.Root, "etc/exports"), []byte("# comment\n"+exports), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, result := range c.Run(context.Background()) {
		// The space and the directories above the temporary one depend on this machine
		if result.Status != OK && !strings.Contains(result.Name, "directory") {
			t.Errorf("got %+v", result)
		}
		if result.Status == Problem {
			t.Errorf("got %+v", result)
		}
	}
}

func TestBadMachine(t *testing.T) {
	c := machine(t, map[string]string{
		"etc/os-release": ubuntu, "sys/module/kvm_intel/parameters/nested": "N\n", "proc/meminfo": "MemTotal: 8000000 kB\n",
	}, "virt-clone", "sshpass", "exportfs", "docker")
	c.Runner = libvirt{errors.New("permission denied")}
	c.Config.BoxesDir = "/proc/boxes"
	results := c.Run(context.Background())
	for _, test := range []struct {
		name   string
		status Status
		fix    string
	}{
		{"operating system", OK, ""},
		{"programs", Problem, "sudo apt install virtinst\nsudo apt install sshpass"},
		{"KVM", Problem, "BIOS"},
		{"nested KVM", Problem, "kvm_intel nested=1"},
		{"libvirt", Problem, "usermod -aG libvirt"},
		{"memory", Warning, "16 GB"},
		{"environments directory", Problem, "boxes_dir"},
		{"NFS storage", Warning, "nfs-kernel-server"},
		{"docker", Warning, "docker.io"},
	} {
		if got := find(t, results, test.name); got.Status != test.status || !strings.Contains(got.Fix, test.fix) {
			t.Errorf("got %+v, want %s with %q", got, test.status, test.fix)
		}
	}
}

func TestUnknownSystem(t *testing.T) {
	c := machine(t, map[string]string{"etc/os-release": "PRETTY_NAME=\"Plan 9\"\nID=plan9\n"}, "sshpass")
	results := c.Run(context.Background())
	if got := find(t, results, "operating system"); got.Status != Warning || !strings.Contains(got.Detail, "Plan 9") {
		t.Errorf("got %+v", got)
	}
	if got := find(t, results, "programs"); got.Fix != "install the package that has sshpass" {
		t.Errorf("got %+v", got)
	}
}

func TestNFSNotExported(t *testing.T) {
	c := machine(t, map[string]string{"etc/os-release": ubuntu, "etc/exports": "/exp *(rw)\n"})
	c.Config.NFSDir = "/export/testing"
	if got := find(t, c.Run(context.Background()), "NFS storage"); got.Status != Warning || !strings.Contains(got.Fix, "/etc/exports.d/mbx.exports") {
		t.Errorf("got %+v", got)
	}
}
