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

# Services that are still starting can hold the yum lock or change the network
for _ in $(seq 60); do
  state=$(systemctl is-system-running || true)
  [[ "$state" == initializing || "$state" == starting ]] || break
  sleep 2
done

hostnamectl set-hostname "$VM_NAME"
sed -i "/ $VM_NAME\$/d" /etc/hosts
echo "$VM_IP $VM_NAME" >> /etc/hosts

if [[ -n "$REPO" ]]; then
  cat > /etc/yum.repos.d/cloudstack.repo <<EOF
[cloudstack]
name=cloudstack
baseurl=$REPO
enabled=1
gpgcheck=0
EOF
  yum clean all
fi
# AlmaLinux 8 changed its key after the templates were made
rpm --import https://repo.almalinux.org/almalinux/RPM-GPG-KEY-AlmaLinux-8 || true
