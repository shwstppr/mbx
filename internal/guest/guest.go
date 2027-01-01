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

// Package guest has the scripts that set up CloudStack on each guest OS. They run as
// root on the VM, with their variables in the environment.
package guest

import _ "embed"

// System is a guest OS.
type System struct {
	// Name is also the name of the directory with its packages in a build.
	Name string
	// Prepare sets the identity of the VM and where packages come from.
	// Variables: VM_NAME, VM_IP, REPO (empty for none).
	Prepare string
	// Management installs the management server and its database. Variables: VM_IP.
	Management string
	// Storage makes the VM an NFS server. Variables: STORAGE_DIR.
	Storage string
	// KVMHost installs the KVM agent. Variables: RESERVED_MB.
	KVMHost string
	// DevHost installs what an agent needs that is copied from a source tree.
	// Variables: RESERVED_MB.
	DevHost string
	// Marvin installs Marvin on the management server.
	Marvin string
}

// EL is AlmaLinux, Rocky Linux and the like.
var EL = System{Name: "el8", Prepare: elPrepare, Management: elManagement, Storage: elStorage, KVMHost: elKVMHost, DevHost: elDevHost, Marvin: elMarvin}

var (
	//go:embed el-prepare.sh
	elPrepare string
	//go:embed el-management.sh
	elManagement string
	//go:embed el-storage.sh
	elStorage string
	//go:embed el-kvm-host.sh
	elKVMHost string
	//go:embed el-dev-host.sh
	elDevHost string
	//go:embed el-marvin.sh
	elMarvin string
)
