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
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"

	"github.com/shapeblue/mbx/internal/config"
	"github.com/shapeblue/mbx/internal/infra"
)

// Status is the outcome of a check.
type Status string

const (
	// OK means that there is nothing to do.
	OK Status = "ok"
	// Warning means that some things do not work or can go wrong.
	Warning Status = "warning"
	// Problem means that mbx does not work.
	Problem Status = "problem"
)

// Result is what a check found.
type Result struct {
	Name   string `json:"name"`
	Status Status `json:"status"`
	Detail string `json:"detail"`
	// Fix is a command or a text that says what to do.
	Fix string `json:"fix,omitempty"`
}

// Checker checks a machine.
type Checker struct {
	Config *config.Config
	Runner infra.Runner
	// Root is the directory that system files are in, / except in tests.
	Root     string
	LookPath func(program string) (string, error)
}

// New returns a Checker for this machine.
func New(cfg *config.Config, runner infra.Runner) Checker {
	return Checker{Config: cfg, Runner: runner, Root: "/", LookPath: exec.LookPath}
}

// Run runs all checks. It changes nothing.
func (c Checker) Run(ctx context.Context) []Result {
	sys, known := detect(c.Root)
	results := []Result{{"operating system", OK, sys.name, ""}}
	if !known {
		results[0].Status = Warning
		results[0].Detail += " has not been tried, and mbx cannot say how to install what is missing"
	}
	results = append(results, c.programs(sys), c.kvm(), c.nested(), c.libvirt(ctx, sys), c.memory())
	results = append(results, c.directories(sys)...)
	return append(results, c.nfs(sys), c.docker(sys))
}

func (c Checker) programs(sys system) Result {
	missing, fixes := []string{}, []string{}
	for _, program := range []string{"virsh", "qemu-system-x86_64", "qemu-img", "virt-clone", "sshpass", "ssh", "ping"} {
		if _, err := c.LookPath(program); err != nil {
			missing = append(missing, program)
			fixes = append(fixes, sys.installCommand(program))
		}
	}
	if len(missing) > 0 {
		return Result{"programs", Problem, "missing: " + strings.Join(missing, ", "), strings.Join(fixes, "\n")}
	}
	return Result{"programs", OK, "all found", ""}
}

func (c Checker) kvm() Result {
	if _, err := os.Stat(filepath.Join(c.Root, "dev/kvm")); err != nil {
		return Result{"KVM", Problem, "there is no /dev/kvm",
			"turn on virtualisation (Intel VT-x or AMD-V) in the BIOS, or for the VM if this is one"}
	}
	return Result{"KVM", OK, "available", ""}
}

// nested checks whether the VMs can run VMs, which CloudStack hosts do.
func (c Checker) nested() Result {
	for _, module := range []string{"kvm_intel", "kvm_amd"} {
		data, err := os.ReadFile(filepath.Join(c.Root, "sys/module", module, "parameters/nested"))
		if err != nil {
			continue
		}
		if value := strings.TrimSpace(string(data)); value == "Y" || value == "1" {
			return Result{"nested KVM", OK, "on", ""}
		}
		return Result{"nested KVM", Problem, "off, so the hosts cannot run VMs",
			fmt.Sprintf("echo 'options %s nested=1' | sudo tee /etc/modprobe.d/mbx.conf, then restart the machine", module)}
	}
	return Result{"nested KVM", Warning, "unknown, as no KVM module is loaded", ""}
}

func (c Checker) libvirt(ctx context.Context, sys system) Result {
	if _, err := c.LookPath("virsh"); err != nil {
		return Result{"libvirt", Problem, "not installed", sys.installCommand("virsh")}
	}
	if _, err := c.Runner.Output(ctx, "virsh", "-c", c.Config.LibvirtURI, "list", "--name"); err != nil {
		fix := "sudo usermod -aG libvirt $USER, then log in again"
		if sys.enableLibvirt != "" {
			fix = sys.enableLibvirt + "\n" + fix
		}
		return Result{"libvirt", Problem, "cannot connect to " + c.Config.LibvirtURI + ": " + err.Error(), fix}
	}
	return Result{"libvirt", OK, "connected to " + c.Config.LibvirtURI, ""}
}

// An all-in-one box uses 12 GB, and the machine needs some itself.
const memoryGB = 15

func (c Checker) memory() Result {
	data, _ := os.ReadFile(filepath.Join(c.Root, "proc/meminfo"))
	match := regexp.MustCompile(`MemTotal: +([0-9]+) kB`).FindSubmatch(data)
	if match == nil {
		return Result{"memory", Warning, "unknown", ""}
	}
	kb, _ := strconv.Atoi(string(match[1]))
	detail := fmt.Sprintf("%d GB", kb/1000/1000)
	if kb < memoryGB*1000*1000 {
		return Result{"memory", Warning, detail + " is little, as an all-in-one box alone uses 12 GB", "use a machine with at least 16 GB"}
	}
	return Result{"memory", OK, detail, ""}
}

// A template and a few environments need this much.
const diskGB = 40

func (c Checker) directories(sys system) []Result {
	results := []Result{}
	for _, item := range []struct{ name, setting, path string }{
		{"environments directory", "boxes_dir", c.Config.BoxesDir},
		{"templates directory", "templates_dir", c.Config.TemplatesDir},
	} {
		results = append(results, c.directory(sys, item.name, item.setting, item.path))
	}
	return results
}

func (c Checker) directory(sys system, name, setting, path string) Result {
	// It is made when it is needed, so look at the closest one that exists
	existing := path
	for {
		if _, err := os.Stat(existing); err == nil || existing == "/" {
			break
		}
		existing = filepath.Dir(existing)
	}
	if err := syscall.Access(existing, 2|1); err != nil {
		return Result{name, Problem, "you cannot write to " + existing,
			fmt.Sprintf("use a user that can (the package lets the members of group libvirt), or set %s in the config file", setting)}
	}
	if user := sys.qemuUser; user != "" {
		for dir := existing; dir != "/"; dir = filepath.Dir(dir) {
			info, err := os.Stat(dir)
			if err != nil {
				return Result{name, Problem, err.Error(), ""}
			}
			if info.Mode().Perm()&1 == 0 && !c.hasACL(dir, user) {
				return Result{name, Warning, fmt.Sprintf("the VMs run as %s, which may not be able to enter %s", user, dir),
					fmt.Sprintf("sudo setfacl -m u:%s:x %s, or set %s in the config file", user, dir, setting)}
			}
		}
	}
	var disk syscall.Statfs_t
	if err := syscall.Statfs(existing, &disk); err != nil {
		return Result{name, Problem, err.Error(), ""}
	}
	free := disk.Bavail * uint64(disk.Bsize) / 1000 / 1000 / 1000
	detail := fmt.Sprintf("%s, %d GB free", path, free)
	if free < diskGB {
		return Result{name, Warning, detail + ", which is little", fmt.Sprintf("free some space, or set %s in the config file", setting)}
	}
	return Result{name, OK, detail, ""}
}

func (c Checker) hasACL(dir, user string) bool {
	out, err := c.Runner.Output(context.Background(), "getfacl", "-pc", dir)
	return err == nil && regexp.MustCompile(`(?m)^user:`+regexp.QuoteMeta(user)+`:..x`).MatchString(out)
}

// nfs is no problem when it is missing, as all-in-one boxes have their own storage.
func (c Checker) nfs(sys system) Result {
	dir := c.Config.NFSDir
	const only = "; only all-in-one environments work without it"
	if _, err := c.LookPath("exportfs"); err != nil {
		// It is in a directory that is not in everybody's PATH
		if _, err := os.Stat(filepath.Join(c.Root, "usr/sbin/exportfs")); err != nil {
			return Result{"NFS storage", Warning, "no NFS server" + only, sys.installCommand("exportfs")}
		}
	}
	files, _ := filepath.Glob(filepath.Join(c.Root, "etc/exports.d/*.exports"))
	for _, file := range append(files, filepath.Join(c.Root, "etc/exports")) {
		data, _ := os.ReadFile(file)
		for _, line := range bytes.Split(data, []byte("\n")) {
			fields := strings.Fields(string(line))
			if len(fields) < 2 || !strings.HasPrefix(fields[0], "/") {
				continue
			}
			if exported := strings.TrimSuffix(fields[0], "/"); dir == exported || strings.HasPrefix(dir, exported+"/") {
				if syscall.Access(dir, 2|1) != nil {
					return Result{"NFS storage", Warning, "you cannot write to " + dir + only,
						fmt.Sprintf("sudo install -d -o $USER %s", dir)}
				}
				return Result{"NFS storage", OK, dir + " is exported", ""}
			}
		}
	}
	fix := fmt.Sprintf("sudo install -d -o $USER %s\necho '%s *(rw,sync,no_root_squash,no_subtree_check)' | sudo tee /etc/exports.d/mbx.exports\nsudo exportfs -ra", dir, dir)
	if sys.enableNFS != "" {
		fix = sys.enableNFS + "\n" + fix
	}
	return Result{"NFS storage", Warning, dir + " is not exported" + only, fix}
}

func (c Checker) docker(sys system) Result {
	if _, err := c.LookPath("docker"); err != nil {
		return Result{"docker", Warning, "not found; only 'mbx package' needs it", sys.installCommand("docker")}
	}
	return Result{"docker", OK, "found", ""}
}
