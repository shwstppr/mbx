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

set -ex
export DEBIAN_FRONTEND=noninteractive

# As the CloudStack installation guide says for Ubuntu. Migration needs libvirt to listen
sed -i '/^\(listen_tls\|listen_tcp\|tcp_port\|auth_tcp\|mdns_adv\) *=/d' /etc/libvirt/libvirtd.conf
printf '%s\n' 'listen_tls = 0' 'listen_tcp = 1' 'tcp_port = "16509"' 'auth_tcp = "none"' 'mdns_adv = 0' >> /etc/libvirt/libvirtd.conf
sed -i 's/^#* *LIBVIRTD_ARGS=.*/LIBVIRTD_ARGS="--listen"/' /etc/default/libvirtd
grep -q '^LIBVIRTD_ARGS=' /etc/default/libvirtd || echo 'LIBVIRTD_ARGS="--listen"' >> /etc/default/libvirtd
sed -i '/^vnc_listen *=/d' /etc/libvirt/qemu.conf
echo 'vnc_listen = "0.0.0.0"' >> /etc/libvirt/qemu.conf
systemctl stop libvirtd.service libvirtd.socket libvirtd-ro.socket libvirtd-admin.socket libvirtd-tls.socket libvirtd-tcp.socket || true
systemctl mask libvirtd.socket libvirtd-ro.socket libvirtd-admin.socket libvirtd-tls.socket libvirtd-tcp.socket
mkdir -p /etc/apparmor.d/disable
for profile in usr.sbin.libvirtd usr.lib.libvirt.virt-aa-helper; do
  ln -sf "/etc/apparmor.d/$profile" /etc/apparmor.d/disable/
  apparmor_parser -R "/etc/apparmor.d/$profile" || true
done
systemctl enable libvirtd
systemctl restart libvirtd

[[ -z "$REPO" ]] || apt-get install -y cloudstack-agent
mkdir -p /etc/cloudstack/agent
# Memory that CloudStack must leave for the rest of the VM
echo "host.reserved.mem.mb=$RESERVED_MB" >> /etc/cloudstack/agent/agent.properties
