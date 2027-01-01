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

// Package host checks whether a machine can run mbx.
package host

import (
	"os"
	"path/filepath"
	"strings"
)

// system has what differs between operating systems. To support another one, add it to
// systems. The checks themselves are the same everywhere.
type system struct {
	name string
	// install is the command that installs packages
	install string
	// packages has the package of each program that mbx runs
	packages map[string]string
	// enableLibvirt starts libvirt, now and at boot
	enableLibvirt string
	// enableNFS does the same for the NFS server
	enableNFS string
	// qemuUser is the user that runs the VMs
	qemuUser string
}

// systems are found by ID and VERSION_ID of /etc/os-release.
var systems = map[string]system{
	"ubuntu 24.04": {
		name:    "Ubuntu 24.04",
		install: "sudo apt install",
		packages: map[string]string{
			"virsh": "libvirt-daemon-system libvirt-clients", "qemu-system-x86_64": "qemu-system-x86", "qemu-img": "qemu-utils",
			"virt-clone": "virtinst", "sshpass": "sshpass", "ssh": "openssh-client", "ping": "iputils-ping",
			"exportfs": "nfs-kernel-server", "docker": "docker.io",
		},
		enableLibvirt: "sudo systemctl enable --now libvirtd",
		enableNFS:     "sudo systemctl enable --now nfs-server",
		qemuUser:      "libvirt-qemu",
	},
}

// detect returns the system of this machine. For an unknown one it returns its name and
// false.
func detect(root string) (system, bool) {
	data, err := os.ReadFile(filepath.Join(root, "etc/os-release"))
	if err != nil {
		return system{name: "unknown"}, false
	}
	values := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		if key, value, ok := strings.Cut(line, "="); ok {
			values[key] = strings.Trim(value, `"'`)
		}
	}
	found, ok := systems[values["ID"]+" "+values["VERSION_ID"]]
	if !ok {
		return system{name: values["PRETTY_NAME"]}, false
	}
	return found, true
}

// installCommand returns the command that installs a program.
func (s system) installCommand(program string) string {
	if name := s.packages[program]; name != "" {
		return s.install + " " + name
	}
	return "install the package that has " + program
}
