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
	// Repo has the packages that are used when no others are asked for.
	Repo string
	// Index is the file that a directory with packages has if it is a repository.
	Index string
	// Packages are the patterns of the files that a repository has.
	Packages []string
	// Prepare sets the identity of the VM and where packages come from.
	// Variables: VM_NAME, VM_IP, REPO (empty for none).
	Prepare string
	// ManagementPackages installs the management server. Management or ManagementJoin
	// go after it.
	ManagementPackages string
	// Storage makes the VM an NFS server. Variables: STORAGE_DIR.
	Storage string
	// KVMHost installs the KVM agent. Variables: RESERVED_MB.
	KVMHost string
	// DevHost installs what an agent needs that is copied from a source tree.
	// Variables: RESERVED_MB.
	DevHost string
	// Marvin installs Marvin on the management server.
	Marvin string
	// UpgradeCheck prints what is installed and available. Variables: REPO (can be empty).
	UpgradeCheck string
	// UpgradePrepare makes a restore point and downloads packages. Variables: POINT, REPO.
	UpgradePrepare string
	// Upgrade installs the packages and leaves CloudStack stopped. Variables: POINT, REPO.
	Upgrade string
	// Rollback goes back to a restore point and leaves CloudStack stopped. Variables: POINT.
	Rollback string
}

// EL is AlmaLinux, Rocky Linux and the like.
var EL = System{
	Name: "el8", Repo: "http://packages.shapeblue.com/cloudstack/upstream/el8/4.22",
	Index: "repodata/repomd.xml", Packages: []string{"*.rpm", "repodata"}, Prepare: elPrepare, ManagementPackages: elManagementPackages + jarOrder, Storage: elStorage, KVMHost: elKVMHost,
	DevHost: elDevHost, Marvin: elMarvin + marvin, UpgradeCheck: elUpgradeCheck, UpgradePrepare: elUpgradePrepare,
	Upgrade: upgradeCommon + elUpgrade + jarOrder, Rollback: elRollback + jarOrder + restoreDatabases,
}

// Ubuntu is 24.04.
var Ubuntu = System{
	Name: "debian", Repo: "http://packages.shapeblue.com/cloudstack/upstream/debian/4.22",
	Index: "Packages", Packages: []string{"*.deb", "Packages*", "Release"}, Prepare: ubuntuPrepare, ManagementPackages: ubuntuManagementPackages + jarOrder, Storage: ubuntuStorage,
	KVMHost: ubuntuKVMHost, DevHost: ubuntuKVMHost, Marvin: ubuntuMarvin + marvin,
	UpgradeCheck: ubuntuUpgradeCheck, UpgradePrepare: ubuntuUpgradePrepare,
	Upgrade: upgradeCommon + ubuntuUpgrade + jarOrder, Rollback: ubuntuRollback + jarOrder + restoreDatabases,
}

// Named returns the system with a name. Without one it is EL.
func Named(name string) System {
	if name == Ubuntu.Name {
		return Ubuntu
	}
	return EL
}

// Scripts for all systems.
var (
	// Management sets up the first management server and its database. Variables:
	// VM_IP, SERVERS (the addresses of all servers, separated by commas).
	//
	//go:embed management.sh
	Management string
	// ManagementJoin sets up another server. Variables: VM_IP, DATABASE (the address of
	// the first one).
	//
	//go:embed management-join.sh
	ManagementJoin string
	// SaveDatabases adds the databases to a restore point, when CloudStack is stopped.
	// Variables: POINT, HOSTS and SERVERS (what is upgraded).
	SaveDatabases = upgradeCommon + "save_databases\n"
)

// UbuntuTemplate turns a VM of the cloud image into a template.
//
//go:embed ubuntu-template.sh
var UbuntuTemplate string

var (
	//go:embed ubuntu-prepare.sh
	ubuntuPrepare string
	//go:embed ubuntu-management-packages.sh
	ubuntuManagementPackages string
	//go:embed ubuntu-storage.sh
	ubuntuStorage string
	//go:embed ubuntu-kvm-host.sh
	ubuntuKVMHost string
	//go:embed ubuntu-marvin.sh
	ubuntuMarvin string
	//go:embed ubuntu-upgrade-check.sh
	ubuntuUpgradeCheck string
	//go:embed ubuntu-upgrade-prepare.sh
	ubuntuUpgradePrepare string
	//go:embed ubuntu-upgrade.sh
	ubuntuUpgrade string
	//go:embed ubuntu-rollback.sh
	ubuntuRollback string
	//go:embed jar-order.sh
	jarOrder string
	//go:embed marvin.sh
	marvin string
	//go:embed upgrade-common.sh
	upgradeCommon string
	//go:embed restore-databases.sh
	restoreDatabases string
	//go:embed el-prepare.sh
	elPrepare string
	//go:embed el-management-packages.sh
	elManagementPackages string
	//go:embed el-storage.sh
	elStorage string
	//go:embed el-kvm-host.sh
	elKVMHost string
	//go:embed el-dev-host.sh
	elDevHost string
	//go:embed el-marvin.sh
	elMarvin string
	//go:embed el-upgrade-check.sh
	elUpgradeCheck string
	//go:embed el-upgrade-prepare.sh
	elUpgradePrepare string
	//go:embed el-upgrade.sh
	elUpgrade string
	//go:embed el-rollback.sh
	elRollback string
)
