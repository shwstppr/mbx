# Licensed to the Apache Software Foundation (ASF) under one
# or more contributor license agreements.  See the NOTICE file
# distributed with this work for additional information
# regarding copyright ownership.  The ASF licenses this file
# to you under the Apache License, Version 2.0 (the
# "License"); you may not use this file except in compliance
# with the License.  You may obtain a copy of the License at
#
#   http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing,
# software distributed under the License is distributed on an
# "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY
# KIND, either express or implied.  See the License for the
# specific language governing permissions and limitations
# under the License.

# Turns a VM of the Ubuntu cloud image into a template, with what CloudStack needs on a
# management server and KVM host already installed. It has no identity of its own.
set -ex
export DEBIAN_FRONTEND=noninteractive NEEDRESTART_SUSPEND=1

cloud-init status --wait || [[ $? == 2 ]] # 2 means that it had warnings
# These hold the apt lock at any time
systemctl disable --now unattended-upgrades apt-daily.timer apt-daily-upgrade.timer
systemctl stop apt-daily.service apt-daily-upgrade.service
echo 'DPkg::Lock::Timeout "300";' > /etc/apt/apt.conf.d/90mbx
apt-get update
apt-get purge -y snapd unattended-upgrades needrestart
apt-get -y full-upgrade
apt-get install -y --no-install-recommends \
  apparmor augeas-tools bridge-utils bzip2 chrony conntrack cpu-checker cryptsetup curl ebtables ethtool genisoimage ipmitool \
  ipset iptables libvirt-clients libvirt-daemon-driver-storage-rbd libvirt-daemon-system mysql-server net-tools \
  nfs-common nfs-kernel-server open-iscsi openjdk-17-jre-headless openssh-server ovmf python3-dev python3-dnspython \
  python3-libvirt python3-mysql.connector python3-netaddr python3-pip python3-setuptools qemu-guest-agent qemu-system-x86 \
  qemu-utils rng-tools-debian rsync swtpm swtpm-tools sysstat ufw unzip uuid-runtime vlan
for module in kvm_intel kvm_amd nfsd br_netfilter ebtables vxlan 8021q; do
  modinfo "$module" >/dev/null
done

# The same settings as the EL templates. The database is only for tests
cat > /etc/mysql/mysql.conf.d/mbx.cnf <<'CNF'
[mysqld]
server-id = 1
sql-mode = "STRICT_TRANS_TABLES,NO_ENGINE_SUBSTITUTION,ERROR_FOR_DIVISION_BY_ZERO,NO_ZERO_DATE,NO_ZERO_IN_DATE"
binlog-format = ROW
log-bin = mysql-bin
max_connections = 700
innodb_lock_wait_timeout = 600
innodb_rollback_on_timeout = 1
default_authentication_plugin = mysql_native_password
CNF
systemctl restart mysql
mysql -u root -e "ALTER USER 'root'@'localhost' IDENTIFIED WITH mysql_native_password BY '';"

# Services are started by the role of a VM
systemctl disable --now mysql nfs-server ufw open-iscsi
systemctl enable qemu-guest-agent || true

# All traffic goes through a bridge that CloudStack uses too. It has the MAC address of
# the network card, as the DHCP reservations and host names of libvirt depend on that.
rm -f /etc/netplan/*.yaml
cat > /etc/systemd/network/10-mbx-card.network <<'NET'
[Match]
Type=ether
Kind=!*

[Link]
RequiredForOnline=no

[Network]
Bridge=cloudbr0
LinkLocalAddressing=no
NET
cat > /etc/systemd/network/10-cloudbr0.netdev <<'NET'
[NetDev]
Name=cloudbr0
Kind=bridge
MACAddress=none

[Bridge]
STP=no
NET
cat > /etc/systemd/network/10-cloudbr0.link <<'NET'
[Match]
OriginalName=cloudbr0

[Link]
MACAddressPolicy=none
NET
cat > /etc/systemd/network/10-cloudbr0.network <<'NET'
[Match]
Name=cloudbr0

[Network]
DHCP=ipv4

[DHCPv4]
ClientIdentifier=mac
UseHostname=no
NET
systemctl enable systemd-networkd

cat > /etc/ssh/sshd_config.d/10-mbx.conf <<'SSH'
PermitRootLogin yes
PasswordAuthentication yes
UseDNS no
SSH
# Each VM makes its own keys
cat > /etc/systemd/system/mbx-first-boot.service <<'UNIT'
[Unit]
Description=Make the identity of this VM
Before=ssh.service ssh.socket iscsid.service
ConditionPathExists=!/etc/ssh/ssh_host_ed25519_key
DefaultDependencies=no
After=local-fs.target

[Service]
Type=oneshot
ExecStart=/usr/bin/ssh-keygen -A
ExecStart=/bin/sh -c 'echo "InitiatorName=$(/usr/sbin/iscsi-iname)" > /etc/iscsi/initiatorname.iscsi'

[Install]
WantedBy=multi-user.target
UNIT
systemctl enable mbx-first-boot

# Cleaned last: what makes a VM different from others, and what only takes space
apt-get purge -y cloud-init
apt-get autoremove --purge -y
apt-get clean
rm -rf /etc/cloud /var/lib/cloud /etc/ssh/ssh_host_* /etc/iscsi/initiatorname.iscsi /var/lib/mysql/auto.cnf \
  /var/lib/mysql/mysql-bin.* /var/lib/dbus/machine-id /var/lib/systemd/random-seed /root/.ssh /root/.bash_history
truncate -s 0 /etc/machine-id
echo mbx-template > /etc/hostname
journalctl --rotate && journalctl --vacuum-time=1s
fstrim -av || true
echo "The template is ready"
# After this session has ended, so that mbx knows that all went well
systemd-run --on-active=3 systemctl poweroff
