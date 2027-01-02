# mbx 🐒📦

<img src="https://raw.githubusercontent.com/shapeblue/mbx/main/doc/images/box-start.png" style="width:500px;">

MonkeyBox `mbx` enables building CloudStack packages and deploying CloudStack
dev and qa environment using pre-built DHCP-enabled VM templates.

Table of Contents
=================

* [Architecture](#architecture)
    * [Storage](#storage)
    * [Networking](#networking)
    * [Deployment](#deployment)
* [Compatibility](#compatibility)
* [Installation and Setup](#installation-and-setup)
    * [Setup NFS Storage](#setup-nfs-storage)
    * [Setup KVM](#setup-kvm)
    * [Setup mbx](#setup-mbx)
* [Using mbx](#using-mbx)
* [Web pages](#web-pages)
* [CloudStack Development](#cloudstack-development)
    * [Install Development Tools](#install-development-tools)
    * [Setup MySQL Server](#setup-mysql-server)
    * [Setup NFS storage](#setup-nfs-storage-1)
    * [Dev: Build and Test CloudStack](#dev-build-and-test-cloudstack)
    * [Debugging CloudStack](#debugging-cloudstack)
* [Contributing](#contributing)
* [Troubleshooting](#troubleshooting)
    * [iptables](#iptables)

## Architecture

![mbx architecture](doc/images/arch.png)

An `mbx` environment consists of VMs that runs the CloudStack management server
and hypervisor hosts. These VMs are provisioned on a local host-only `monkeynet`
network which is a /16 nat-ed RFC1918 IPv4 network. The diagram above shows how
nested guest VMs and virtual router are plugged in nested-virtual networks that
run in a nested KVM host VM.

To learn more about CloudStack as a user, you may read:

https://github.com/shapeblue/hackerbook/blob/main/0-init.md

https://github.com/shapeblue/hackerbook/blob/main/1-user.md

### Storage

`mbx` requires NFS storage to be setup and exported for the base path
`/export/testing` for environment-specific primary and secondary storages.

A typical `mbx` environment upon deployment creates two primary storage
directories (`primary1` and `primary2`) and one secondary storage directory
(`secondary`). The secondary storage directory is seeded with supported
CloudStack version-specific `systemvmtemplates` if necessary when the env is
launched using `mbx launch`. The seeded `systemvmtemplate` is then used to
create system VMs such as the Secondary-Storage VM, Console-Proxy VM and Virtual
Router in an `mbx` environment.

### Networking

`mbx` requires a local 172.20.0.0/16 natted network such that the VMs on this
network are only accessible from the workstation/host but not by the outside
network. The `mbx init` command initialises this network.

    External Network
      .                     +-----------------+
      |              virbr1 | MonkeyBox VM1   |
      |                  +--| IP: 172.20.0.10 |
    +-----------------+  |  +-----------------+
    | Host x.x.x.x    |--+
    | IP: 172.20.0.1  |  |  +-----------------+
    +-----------------+  +--| MonkeyBox VM2   |
                            | IP: 172.20.x.y  |
                            +-----------------+

By default the 172.20.0.0/16 RFC1918 private network is used, as the other 192.168.x.x and
10.x.x.x CIDRs may already be in use by VPN, lab resources and office/home networks.

When something on your machine needs that range too, such as a VPN, give `mbx` another
/16 network:

    mbx network                               # shows the network
    mbx network set 172.30.0.0/16 --dry-run   # only checks
    mbx network set 172.30.0.0/16

Connect the VPN first, as only then `mbx` can see which ranges it uses. All VMs on the
network must be stopped. Existing environments are kept, but CloudStack has their
addresses in its database, so they only work on the network that they were made on.
`mbx start` refuses them until you set it back. Reserved IP addresses keep their last two
numbers. Other addresses in this document are for the default network.

To keep the setup simple, all MonkeyBox VMs have a single NIC which can be
used as a single physical network in CloudStack that has the public, private,
management/control and storage networks. A complex setup is possible by adding
multiple virtual networks and nics on them.

### Deployment

For QA env, `mbx` will deploy a single `mgmt` VM that runs the management
server, the usage server, MySQL server, marvin integration tests etc. and two
hypervisor host VMs.

For Dev env, `mbx` will deploy a single hypervisor host VM and the management
server, usage server, MySQL server etc. are all run from the workstation/host by
the developer.

For both QA and Dev environments, the environment-specific NFS storage are
generally directories under `/export/testing` which serve as both primary and
secondary storage.

The `mbx` templates are initialised and downloaded at
`/export/monkeybox/templates/`.

The `mbx` environments, their configurations and VM disks are hosted at
`/export/monkeybox/boxes/`.

## Compatibility

Host requirements:
- Ubuntu 22.04/24.04 LTS (Ubuntu Recommended) or EL8/9**
- Recommended 32GB RAM with Intel VT-x or AMD-V enabled 4+cores CPU
- Uninstall any other hypervisor software (such as VMware workstation, VirtualBox)

**Note: `mbx` has been tested and developed on Ubuntu 22.04 and 24.04 LTS; VMware environment require vmxnet3 which may not be supported on EL environments

Supported Management Server (Templates):
- EL7 (CentOS 7)
- EL8 (AlmaLinux 8)
- EL9 (AlmaLinux 9)

Supported Hypervisors (Templates):
- KVM: EL7, EL8, EL9
- VMware vSphere: 6.7u3, 7 (7.0u3), 8 (8.0, 8u3)
- XCP-ng: 8.2, 8.3
- XenServer: 7.1 LSTR, 8.4

Tested CloudStack versions: 4.16+

- MBX QA & Development supported with CloudStack version 4.16 and later.
- Smoketests supported CloudStack versions: 4.16 or later.

Note: legacy CloudStack releases older than v4.16 will not work.

Refer to https://docs.cloudstack.apache.org for CloudStack version-specific
hypervisor and distro compatibility matrix.

## Installation and Setup

### Package for Ubuntu 24.04

The quickest way to run KVM environments, such as an all-in-one box, on a new machine.
Build the package in a checkout of `mbx`, which needs Go, and copy it to the machine:

    files/mbx-deb.sh                      # prints the name of the package, in dist/

On the machine:

    sudo apt install ./mbx_<version>_amd64.deb
    sudo usermod -aG libvirt $USER        # then log in again
    mbx init                              # checks the machine, downloads the EL8 template
    mbx deploy mybox --type all-in-one
    mbx launch <name that deploy prints>

`mbx init` says what to fix when something is missing, and `mbx init --check` only checks.
An all-in-one box needs 12 GB of memory. Other environments also need NFS storage on the
machine, see below.

Environments and templates are in `/var/lib/mbx`. Settings are in `/etc/mbx/config.toml`,
such as `network` for when 172.20.0.0/16 is in use. The package does not have what still
needs the old script: `agentscp` and environments with VMware, XenServer or XCP-ng. Use a checkout for those, as the rest of this section describes.

Video: https://shapeblue-engineering-videos.s3.eu-west-1.amazonaws.com/mbx/mbx-installation.mp4

`mbx` requires:

- NFS storage
- (Baremetal) QEMU/KVM host for running nested VMs (Ubuntu and CentOS have been tested)
- Docker for building CloudStack packages: https://docs.docker.com/engine/install/ubuntu/

Additional notes:
- Default password for all `mbx` templates for the root user is `P@ssword123`.
- Default password for CloudStack `admin` user is `password`.

### Setup NFS Storage

On Ubuntu:

    apt-get install nfs-kernel-server quota sshpass wget jq bc
    echo "/export  *(rw,sync,no_root_squash,no_subtree_check)" > /etc/exports
    mkdir -p /export/testing
    exportfs -a
    sed -i -e 's/^RPCMOUNTDOPTS="--manage-gids"$/RPCMOUNTDOPTS="-p 892 --manage-gids"/g' /etc/default/nfs-kernel-server
    sed -i -e 's/^STATDOPTS=$/STATDOPTS="--port 662 --outgoing-port 2020"/g' /etc/default/nfs-common
    echo "NEED_STATD=yes" >> /etc/default/nfs-common
    sed -i -e 's/^RPCRQUOTADOPTS=$/RPCRQUOTADOPTS="-p 875"/g' /etc/default/quota
    service nfs-kernel-server restart

On EL8 (Rocky Linux 8):

    dnf install -y epel-release
    dnf install nfs-utils sshpass wget jq bc
    echo "/export  *(rw,sync,no_root_squash,no_subtree_check)" > /etc/exports
    mkdir -p /export/testing

    # Add the following to /etc/sysconfig/nfs
    LOCKD_TCPPORT=32803
    LOCKD_UDPPORT=32769
    MOUNTD_PORT=892
    RQUOTAD_PORT=875
    STATD_PORT=662
    STATD_OUTGOING_PORT=2020    

    # Start NFS and rpcbind
    systemctl enable --now rpcbind
    systemctl enable --now nfs-server

    # Disable/configure firewalld as necessary
    systemctl disable --now firewalld

### Setup KVM

On Ubuntu:

    apt-get install qemu-kvm libvirt-daemon libvirt-daemon-system libvirt-clients bridge-utils virtinst cpu-checker libnss-libvirt sysfsutils
    kvm-ok

On EL8 (Rocky Linux 8):

    yum install bridge-utils net-tools chrony qemu-kvm qemu-img libvirt libvirt-daemon libvirt-daemon-driver-qemu libvirt-nss virt-install

On Ubuntu, fixing permissions for libvirt-qemu (for non-root users):

    sudo getfacl -e /export
    sudo setfacl -m u:libvirt-qemu:rx /export

On EL8/Rocky Linux, add polkit rule to allow non-root users to use virsh (replace 'rohit' with your username):

    # cat /etc/polkit-1/rules.d/50-org.libvirt.unix.manage.rules
    polkit.addRule(function(action, subject) {
        if (action.id == "org.libvirt.unix.manage" &&
            subject.user == "rohit") {
                return polkit.Result.YES;
                polkit.log("action=" + action);
                polkit.log("subject=" + subject);
        }
    });

Note: mbx depends on Libvirt NSS for name resolution; replace `rohit` with your username on the host.

Next, add the `libvirt libvirt_guest` in the nss config file, following so that `grep -w 'hosts:' /etc/nsswitch.conf` returns: (note: ensure the same order as below)

    files libvirt libvirt_guest dns mymachines

For Ubuntu, allow non-root users to add tap interfaces to a bridge:

    sudo chmod u+s /usr/lib/qemu/qemu-bridge-helper
    sudo bash -c 'mkdir -p /etc/qemu && echo "allow virbr0" >>/etc/qemu/bridge.conf && echo "allow virbr1" >>/etc/qemu/bridge.conf'

For EL8/Rocky Linux, do this:

    sudo bash -c 'mkdir -p /etc/qemu-kvm && echo "allow virbr0" >> /etc/qemu-kvm/bridge.conf && echo "allow virbr1" >> /etc/qemu-kvm/bridge.conf'

Install `virt-manager`, the virtual machine manager graphical tool to manage VMs on your machine.

On Ubuntu:

    apt-get install virt-manager

On EL8 (Rocky Linux 8):

    yum install -y virt-manager

![VM Manager](doc/images/virt-manager.png)

### Setup `mbx`

    git clone https://github.com/shapeblue/mbx /export/monkeybox

    # Enable mbx under $PATH, for bash:
    echo export PATH="/export/monkeybox:$PATH" >> ~/.bashrc
    # Enable mbx under $PATH, for zsh:
    echo export PATH="/export/monkeybox:$PATH" >> ~/.zshrc

    # Initialise `mbx` by opening in another shell:
    mbx init

`mbx init` checks the machine, makes the `monkeynet` network and downloads the EL8
template. Name other KVM templates to get those, as in `mbx init mbxt-kvm-el9`. What
exists already is kept.

The Ubuntu 24.04 template is not downloaded but made on the machine, from the official
server cloud image. That image is downloaded too, unless you give one:

    mbx init mbxt-kvm-ubuntu24
    mbx init mbxt-kvm-ubuntu24 --image ~/ubuntu-24.04-server-cloudimg-amd64.img

`mbx init --all` gets the templates of all hypervisors, which VMware and XenServer/XCP-ng
environments need. It updates all templates and domain xmls, so ensure that no mbx VMs
are running.

The `mbx init` command initialises the `monkeynet` network. You can check and confirm the
network using:

    $ virsh net-list --all
    Name                 State      Autostart     Persistent
    ----------------------------------------------------------
    default              active     yes           yes
    monkeynet            active     yes           yes

Alternatively, you may open `virt-viewer` manager and click on:

    Edit -> Connection Details -> Virtual Networks

You may also manually add/configure a virtual network with NAT in 172.20.0.0/16
like below:

![VM Manager Virt Network](doc/images/virt-net.png)

This will create a virtual network with NAT and CIDR 172.20.0.0/16, the gateway
`172.20.0.1` is also the workstation/host's virtual bridge IP. The virtual network's
bridge name `virbrX` may be different and it does not matter as long as you've a
NAT-enabled virtual network in 172.20.0.0/16.

    Your workstation/host IP address is `172.20.0.1`.

### Go and the config file

`mbx` is being rewritten in Go, one command at a time. Install Go 1.23 or newer and
`mbx` builds itself when its sources change. Commands that are not rewritten yet are
passed on to `mbx-legacy`, the old script, which is also used when Go is missing.

Settings can be changed in `~/.config/mbx/config.toml`, or the file named in
`MBX_CONFIG`. These are the defaults, for a checkout in `/export/monkeybox`:

    boxes_dir = "/export/monkeybox/boxes"
    templates_dir = "/export/monkeybox/templates"
    jobs_dir = "/export/monkeybox/jobs"
    nfs_dir = "/export/testing"
    libvirt_uri = "qemu:///system"
    network = "172.20.0.0/16"          # change it with `mbx network set`
    agent_access = "deny"              # to your environments: deny, ask or allow
    agent_max_envs = 2                 # for all AI agents together
    agent_max_memory_gb = 24           # for all their environments together
    agent_expiry_hours = 24            # how long those are kept, unless extended

`mbx-legacy` does not read this file. Until all commands are rewritten, keep
`boxes_dir` and `nfs_dir` as they are if you use those commands.

### IP addresses for your own servers

Servers that tests share, such as Veeam, a LINSTOR controller or MinIO, can run as VMs
on `monkeynet`. Reserve an address for them in 172.20.0.2-49, which `mbx` never uses:

    mbx ip reserve minio                          # prints the address to set in the VM
    mbx ip reserve veeam --mac 52:54:00:12:34:56  # the VM gets it with DHCP
    mbx ip reserve veeam --mac 52:54:00:65:43:21  # a new VM gets the same address
    mbx ip list
    mbx ip release minio

### Scripts and agents

Add `--json` to any command, except `ssh` and `job logs`, to get one JSON document on
stdout. Progress goes to stderr. A failure is a document too, and the exit code says
what kind it is:

    {"error": {"kind": "not_found", "message": "..."}}

| Exit code | Kind | Meaning |
|---|---|---|
| 0 | | success |
| 1 | `failed` | the command failed |
| 2 | `usage` | the command was called in a wrong way |
| 3 | `not_found` | there is no such environment, job or other item |
| 4 | `conflict` | not possible in the current state |
| 5 | `denied` | an agent may not do this |
| 6 | `approval_needed` | an agent may do this only after a person approves it |
| 130 | `interrupted` | the command was interrupted |

Each document has the number of its format in `format`. An error has its `kind` and
`message`, and where known the failed `step` and a `fix`. `deploy`, `upgrade` and
`destroy` take `--dry-run` to only check and show what they would do.

Without `--json`, commands that `mbx-legacy` runs keep their old exit codes.

Long commands can run in the background, also after logging out:

    id=$(mbx package --tag 4.22 --background)
    mbx job status $id --json
    mbx job logs $id -f
    mbx job wait $id
    mbx job cancel $id

Background jobs cannot ask for a password, so a command that needs one fails instead
of waiting for it.

#### AI agents

An agent that sets `MBX_AGENT` to its name can change only the environments, jobs and
reserved addresses that it made itself, and not the network or the templates. Its
environments expire, and there are limits for their number and memory. See
[AGENTS.md](AGENTS.md), which is written for agents.

`agent_access` in the config file says what agents can do with the environments of people,
such as to log in to a management server or host, upgrade it or stop it:

| Value | Meaning |
|---|---|
| `deny` | nothing, which is the default |
| `ask` | what you approve |
| `allow` | everything, but they still ask to destroy one or to change its expiry |

    mbx approve                     # shows what agents ask for, with the whole command
    mbx approve <ID>                # this command, once
    mbx approve <ID> --for 2h       # all changes to that environment, but not to destroy it
    mbx approve <ID> --deny

Environments of other agents are never open to an agent. This prevents mistakes, it is no
security: what runs as your user can do all that you can.

#### Who did what, and for how long

`mbx list` shows who made an environment, and until when it is kept. `mbx history` shows
which commands changed something, who ran them and how they ended.

    mbx deploy mytest --expires 3d
    mbx expire <environment> 8h           # from now, or never
    mbx cleanup --dry-run
    mbx cleanup                           # destroys what has expired and is not in use

Nothing is destroyed until somebody runs `mbx cleanup`. To do that every 15 minutes, add
this with `crontab -e`:

    */15 * * * * /export/monkeybox/mbx cleanup >/dev/null

#### Tests of mbx

To work on `mbx` itself, run its tests with:

    go test ./...
    for t in tests/*-test.sh; do bash $t; done
    bash tests/package-test.sh $PWD/mbx

## Using `mbx`

Video: https://shapeblue-engineering-videos.s3.eu-west-1.amazonaws.com/mbx/mbx-usage-demo.mp4

The `mbx` tool can be used to build CloudStack packages, deploy dev or QA
environments with KVM, VMware, XenServer and XCP-ng hypervisors, and run
smoketests on them.

    $ mbx
    MonkeyBox 🐵 v0.3
    Available commands are:
      init: initialises monkeynet and mbx templates
      network: shows or changes the range of monkeynet
      package: builds packages from a git repo and sha/tag/branch
      list: lists available environments
      deploy: creates QA env with two monkeybox VMs and creates marvin cfg file
      launch: launches QA env zone using environment's marvin cfg file
      test: runs Marvin tests on a launched env and reports the results
      dev: creates dev env with a single monkeybox VM and creates marvin cfg file
      agentscp: updates KVM agent in dev environment using scp and restarts it
      ssh: ssh into a mbx VM
      stop: stop all env VMs
      start: start all env VMs
      destroy: destroy environment

0. On first run or when upgrading `mbx`, please run:

    mbx init

1. To list available environments and `mbx` templates (mbxts), run:

    mbx list

2. To build packages using `mbx`:

    mbx package --repo <repo, default: shapeblue/cloudstack> --tag <tag|branch|PR, default: main> --distro <distro - el7|el8|el9|el10|debian|simulator, default: el8> --output-dir <output directory, default: /export/testing/builds> --flags <maven build flags, default: ''> --github-token <github token, optional, falls back to GITHUB_TOKEN env var>

Downloaded Maven dependencies (jars, poms) are cached on the host per distro under
`/export/testing/maven-cache/<distro>` (override with `--maven-cache-dir` or the
`MBX_MAVEN_CACHE_DIR` env var) and reused by later builds. The cache is re-created
when it is older than 24 hours (`--cache-ttl <hours>`). To discard it and download
everything again pass `--refresh-cache`, or use `--no-cache` to build without it:

    mbx package --tag 4.20 --refresh-cache

Every build gets its own version made of the UTC build time, the branch or PR and
the commit, so a newer build of the same branch installs as an upgrade:

    cloudstack-management-4.22.1.1-20270101093000.4.22.gabc12345.noarch.rpm
    cloudstack-management-4.22.1.1-20270101093000.pr123.gabc12345.noarch.rpm
    cloudstack-management_4.22.1.1+20270101093000.4.22.gabc12345_all.deb

`build.json` in the output directory has the repo, commit, version and time of the build.

The output directory is a package repository, for yum or apt. To install from it
on Ubuntu or Debian when it is served over HTTP:

    echo "deb [trusted=yes] http://<server>/builds/4.22/debian/ ./" > /etc/apt/sources.list.d/cloudstack.list
    apt-get update

`trusted=yes` is needed as the repository is not signed.

Note: CloudStack upgrades its database only when the CloudStack version changes.
Schema changes in a rebuild of the same version are not applied by an upgrade.

2. To deploy an environment, run:

    mbx deploy <name> [options]   # 'mbx deploy --help' lists the options

Examples:

    mbx deploy 422-kenv                        # ACS 4.22, a management server and two KVM EL8 hosts
    mbx deploy 422-small --hostcount 1         # the same with one host
    mbx deploy 422-box --type all-in-one       # everything in one VM, its storage too

Examples with other packages, from a repository or from a local `mbx package` build:

    mbx deploy cs422-kvm --repo http://download.cloudstack.org/el/8/4.22/
    mbx deploy cs422-mine --build 4.22          # from 'mbx package --tag 4.22'
    mbx deploy cs422-mine --repo /export/testing/builds/4.22

An environment can have up to three management servers, which share the database of the
first one. The hosts are spread over them:

    mbx deploy 422-multi --mgmt-count 2 --hostcount 1

Examples with Ubuntu 24.04, which installs the Debian packages. `--build` finds the
packages for each OS when they were built for both:

    mbx deploy u24-box --type all-in-one --host-template mbxt-kvm-ubuntu24
    mbx deploy u24-host --hostcount 1 --host-template mbxt-kvm-ubuntu24 --build 4.22

A simulator environment needs no VMs or packages. It is a container that runs a build of
any branch or PR, with hosts that do not exist. It is good for work on the API, the UI
and business logic, but not for what needs real hosts, storage or networks:

    mbx package --tag 4.22 --distro simulator
    mbx deploy sim --type simulator --build 4.22
    mbx launch <name of the env>

`mbx package --pr 1234 --distro simulator --ci` is faster, as it takes what the CI of
CloudStack compiled for that PR. That exists only for recent commits of some branches.

The templates and the repository can also be given by position, which is how to
deploy VMware and XenServer/XCP-ng environments:

    mbx deploy 422-venv mbxt-kvm-el8 mbxt-vmware7 # deploys ACS 4.22 + VMware7(u3) env
    mbx deploy 422-xenv mbxt-kvm-el8 mbxt-xcpng82 # deploys ACS 4.22 + XCP-ng 8.2 env

3. Once `mbx` environment is deployed, to launch a zone run:

    mbx launch <name of the env, run `mbx list` for env name>

For KVM environments this creates the zone that `boxes/<name of the env>/marvin.cfg`
describes, which can be changed before, and waits until its system VMs are up.

4. To run Marvin tests, which are installed when the environment is launched, run:

    mbx test <environment> test_service_offerings test_vm_life_cycle
    mbx --background test <environment> --all   # all smoke tests, which takes many hours

`mbx test --help` lists the options. Results are also kept in
`boxes/<name of the env>/tests`, with the log of each file. Marvin has its own Python 3.12
in `/marvin/venv` on the management server, as the tests do not work with the Python of
EL8.

5. To upgrade CloudStack on a running environment with new packages, run:

    mbx upgrade <environment> <repo>   # 'mbx upgrade --help' lists the options

The repo is a URL or the directory of a local build, with the packages itself or
in a directory for the OS (e.g. `el8`). A management server that mbx did not make
can be given by its IP address:

    mbx upgrade qa1-mytest-2fcd26d4-kvm --build 4.22   # from 'mbx package --tag 4.22'
    mbx upgrade qa1-mytest-2fcd26d4-kvm /export/testing/builds/4.22
    mbx upgrade 172.20.1.10 http://192.168.1.50/files/builds/4.22.0-veeam-kvm-shapeblue02/

This checks all VMs and downloads the packages first. It then saves the databases,
upgrades the management server, waits for it to come up, upgrades the KVM hosts of
the environment and of the CloudStack database, and installs the new Marvin. Guest
VMs keep running.

CloudStack upgrades its database only when its version changes. If a rebuild of the
same version has schema changes, mbx warns and saves them as a diff on the management
server, to apply by hand.

To go back to the packages, settings and databases of before the last upgrade, run:

    mbx upgrade <environment> --rollback

What was changed in CloudStack after the upgrade is lost. This needs the repository of
the old packages to still have them. What a rollback needs is in `/root/mbx-upgrades`
on the VMs.

6. To destroy your mbx environment, run:

    mbx destroy <name of the env, see mbx list for env name>

Note: to use `qemu-ev` on EL7 KVM hosts, after deploying an environment you
can run the following on KVM hosts (before launching the zone):

    yum install centos-release-qemu-ev
    yum install qemu-kvm-ev

### All of it with one command

`mbx run` builds a branch or PR, deploys and launches an environment with it, runs Marvin
tests and writes a report. Then it destroys the environment, also when something failed:

    mbx run --pr 1234 test_vm_life_cycle test_service_offerings
    mbx --background run --tag 4.22 --type standard --template mbxt-kvm-ubuntu24 --all
    mbx run --build 4.22 test_regions --keep     # a build that exists, and keep the environment
    mbx run --reports                            # results of before

`--dry-run` only checks it. The report is in `runs` in the `jobs_dir` of the config file,
as `report.md` and `report.json`, with the output of the tests and the logs of all VMs. If
it was stopped before it ended, the logs of the VMs are not in it.

### Other primary storage

Environments use NFS of this machine as primary storage. Extensions add other storage, on a
server that environments share:

    mbx ext list                              # the extensions and servers
    mbx <extension> create                    # makes a server in a VM
    mbx <extension> connect <address>         # or uses one that you have
    mbx deploy mytest --storage <server>      # also for mbx run
    mbx <extension> attach <environment>      # for one that runs already

`mbx <extension> help` has the options, such as the disk size of a server, and
`--storage-size` how much an environment gets. Disks take only the space that is written to
them. Each environment gets its own part of the server, which `mbx destroy` removes. Secondary
storage stays on NFS. [docs/extensions.md](docs/extensions.md) tells how to write one.

### Web pages

`mbx-web` shows environments, builds, jobs with their live logs, reserved addresses and
the history in a browser, and can build, deploy, launch, test, upgrade, destroy and do whole runs. It is
optional and does all of it with the `mbx` command.

    mbx-web             # on port 8190, see 'mbx-web --help'
    mbx-web url         # prints the address to open

It can only be reached from this machine, and needs the access key that is in that
address. The key is in `~/.config/mbx/web-key`, delete it and restart `mbx-web` to get a
new one. To use it from elsewhere, forward the port: `ssh -L 8190:127.0.0.1:8190 <machine>`.

With the package for Ubuntu it can run as a service of your user:

    systemctl --user enable --now mbx-web
    loginctl enable-linger                     # also when you are not logged in

In a checkout, copy `files/mbx-web.service` to `~/.config/systemd/user/` and change its
path first.

What agents ask for is shown too, but only `mbx approve` in a terminal can approve it.

There is an API as well. It returns the JSON of the commands:

    key=$(cat ~/.config/mbx/web-key)
    curl -H "Authorization: Bearer $key" http://127.0.0.1:8190/api/envs
    curl -H "Authorization: Bearer $key" http://127.0.0.1:8190/api/jobs \
      -d '{"command": ["launch", "<environment>"]}'

| Path | Result |
|---|---|
| `/api/envs`, `builds`, `jobs`, `addresses`, `history`, `requests`, `network` | what the command for it shows |
| `/api/jobs/<id>`, `/api/jobs/<id>/log` | one job, and its log. `?follow=1` goes on until it ends |
| `/api/envs/<name>/reports` | test reports |
| `POST /api/jobs` | starts a command in the background |

### Accessing MBX Remotely

This section is only for mbx users who want to access their mbx environments remotely.
For this we suggest setting up wireguard VPN.

To setup wireguard on Ubuntu: (note replace `LIBVIRT_PRT` with the chain name that libvirt uses for NAT rules)

    sudo apt-get install wireguard resolvconf
    wg genkey | sudo tee /etc/wireguard/private.key
    sudo cat /etc/wireguard/private.key | wg pubkey | sudo tee /etc/wireguard/public.key

    # cat /etc/wireguard/wg0.conf
    [Interface]
    PrivateKey = <your base64_encoded_private_key_goes_here>
    Address = 10.6.0.1/24
    PostUp = iptables -I FORWARD -i wg0 -j ACCEPT; iptables -t nat -I LIBVIRT_PRT -o cloudbr0 -j MASQUERADE
    PostDown = iptables -D FORWARD -i wg0 -j ACCEPT; iptables -t nat -D LIBVIRT_PRT -o cloudbr0 -j MASQUERADE
    #MTU = 1420
    ListenPort = 51820
    SaveConfig = true

    [Peer]
    <... add rest of the peer config here...>

Note: you'll need to allow/enable port 51820/udp.

You may need forwarding enabled if you're connecting to a peer WireGuard server,
add the following to /etc/sysctl.conf:

    net.ipv4.ip_forward=1

And then run:

    sysctl -p

Finally enable the server:

    sudo systemctl enable wg-quick@wg0.service
    sudo systemctl start wg-quick@wg0.service
    sudo systemctl status wg-quick@wg0.service

## MBX CloudStack Development

Note: this is not for developers of 3rd party integration/feature that don't
require changes in CloudStack, such developers should use a QA environment. MBX
development usage is supported to work with CloudStack 4.16 and onwards.

This section covers how a CloudStack developer can run management server and
MySQL server locally to do development of CloudStack using `mbx` dev boxes along
side an IDE and other tools.

For developer env, it is recommended that you run your favourite IDE such as
IntelliJ IDEA, text-editors, your management server, MySQL server and NFS server
(secondary and primary storages) on your workstation (not in a VM) where these
services can be accessible to VMs, KVM hosts etc. at your host IP `172.20.0.1`.

To deploy a dev env, you can run `mbx dev <name of env> <hypervisor template>`.
For example:

    $ mbx dev some-feature mbxt-kvm-el8

The above will deploy a single hypervisor host and generate a marvin config file
that you can use to deploy a zone.

To ssh into deployed hypervisor VM (with NSS configured), you can login by
simply using:

    $ mbx ssh <name of the dev VM or IP>

Refer to hackerbook for up-to-date guidance on learning CloudStack development:
https://github.com/shapeblue/hackerbook

### Install Development Tools

Run this:

    $ sudo apt-get install openjdk-11-jdk maven python-mysql.connector libmysql-java mysql-server mysql-client bzip2 nfs-common uuid-runtime python-setuptools ipmitool genisoimage

Setup IntelliJ (recommended) or any IDE of your choice. Get IntelliJ IDEA
community edition from:

    https://www.jetbrains.com/idea/download/#section=linux

Install pyenv, jenv as well.

Setup `aliasrc` that defines some useful bash aliases, exports and utilities
such as `agentscp`. Run the following while in the directory root:

    $ echo "source $PWD/files/aliasrc" >> ~/.bashrc
    $ echo "source $PWD/files/aliasrc" >> ~/.zshrc

You may need to `source` your shell's rc/profile or relaunch shell/terminal
to use `agentscp`.

### Setup MySQL Server

After installing MySQL server, configure the following settings in its config
file such as at `/etc/mysql/mysql.conf.d/mysqld.cnf` and restart mysql-server:

    [mysqld]

    sql-mode="STRICT_TRANS_TABLES,NO_ENGINE_SUBSTITUTION,ERROR_FOR_DIVISION_BY_ZERO,NO_ZERO_DATE,NO_ZERO_IN_DATE,NO_ENGINE_SUBSTITUTION"
    server_id = 1
    innodb_rollback_on_timeout=1
    innodb_lock_wait_timeout=600
    max_connections=1000
    log-bin=mysql-bin
    binlog-format = 'ROW'

### Setup NFS storage

After installing nfs server, configure the exports:

    echo "/export  *(rw,async,no_root_squash,no_subtree_check)" > /etc/exports
    mkdir -p /export/testing/primary /export/testing/secondary

Beware: For Dev env, before deploying a zone on your monkeybox environment, make
sure to seed the correct systemvmtemplate applicable for your branch. In your
cloned CloudStack git repository you can use the `cloud-install-sys-tmplt` to
seed the systemvmtemplate. Also note this may or may not be necessary depending
on your development base branch.

The following is an example to setup `4.15` systemvmtemplate which you should
run after deploying the CloudStack db: (please use CloudStack branch/version specific
systemvmtemplate)

    cd /path/to/cloudstack/git/repo
    wget http://packages.shapeblue.com/systemvmtemplate/4.15/systemvmtemplate-4.15.1-kvm.qcow2.bz2
    ./scripts/storage/secondary/cloud-install-sys-tmplt \
          -m /export/testing/secondary -f systemvmtemplate-4.15.1-kvm.qcow2.bz2 \
          -h kvm -o localhost -r cloud -d cloud

### Dev: Build and Test CloudStack

It's assumed that the directory structure is something like:

        /
        ├── $HOME/lab/cloudstack
        └── /export/monkeybox

Fork the repository at: github.com/apache/cloudstack, or get the code:

    $ git clone https://github.com/apache/cloudstack.git

Noredist CloudStack builds requires additional jars that may be installed from:

    https://github.com/shapeblue/cloudstack-nonoss

Clone the above repository and run the install.sh script, you'll need to do
this only once or whenever the noredist jar dependencies are updated in the above
repository.

Build using:

    $ mvn clean install -Dnoredist -P developer,systemvm

Deploy database using:

    $ mvn -q -Pdeveloper -pl developer -Ddeploydb

Run management server using:

    $ mvn -pl :cloud-client-ui jetty:run  -Dnoredist -Djava.net.preferIPv4Stack=true

Install marvin:

    $ sudo pip install --upgrade tools/marvin/dist/Marvin*.tar.gz

While in CloudStack's repo's root/top directory, run the folllowing to copy
agent scripts, jars, configs to your KVM host:

    $ cd /path/to/git-repo/root
    $ mbx agentscp 172.20.1.10  # Use the appropriate KVM box IP

Deploy datacenter using:

    $ python tools/marvin/marvin/deployDataCenter.py -i ../monkeybox/adv-kvm.cfg

Example, to run a marvin test:

    $ nosetests --with-xunit --xunit-file=results.xml --with-marvin --marvin-config=../monkeybox/adv-kvm.cfg -s -a tags=advanced --zone=KVM-advzone1 --hypervisor=KVM test/integration/smoke/test_vm_life_cycle.py

Note: Use nosetests-2.7 to run a smoketest, if you've nose installed for both Python2.7 and Python3.x in your environment.

When you fix an issue, rebuild cloudstack and push new changes to your KVM host
using `agentscp` which will also restart the agent:

    $ agentscp 172.20.1.10

To push new changes to your Managment server use:

    $ mgmtscp 172.20.0.185

Using IDEA IDE:
- Import the `cloudstack` directory and select `Maven` as build system
- Go through the defaults, in the profiles page at least select noredist, vmware
  etc.
- Once IDEA builds the codebase cache you're good to go!

### Debugging CloudStack

Prior to starting CloudStack management server using mvn (or otherwise), export
this on your shell:

    export MAVEN_OPTS="$MAVEN_OPTS -Xdebug -Xrunjdwp:transport=dt_socket,address=8787,server=y,suspend=n"

To remote-debug the KVM agent, put the following in
`/etc/default/cloudstack-agent` in your monkeybox and restart cloudstack-agent:

    JAVA=/usr/bin/java -Xdebug -Xrunjdwp:transport=dt_socket,address=8787,server=y,suspend=n

The above will ensure that JVM will start with debugging enabled on port 8787.
In IntelliJ, or your IDE/editor you can attach a remote debugger to this
address:port and put breakpoints (and watches) as applicable.
