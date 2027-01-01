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

# Saves what a rollback needs, and downloads the packages while CloudStack still runs
set -ex
export DEBIAN_FRONTEND=noninteractive

point=/root/mbx-upgrades/$POINT
mkdir -p "$point/sources"
chmod 700 /root/mbx-upgrades
dpkg-query -W -f '${Package}=${Version}\n' 'cloudstack-*' | grep -v '=$' | sort > "$point/packages"
cp /etc/apt/sources.list.d/cloudstack.list "$point/"
cp -a /etc/cloudstack "$point/etc"
for service in cloudstack-management cloudstack-usage cloudstack-agent; do
  if systemctl is-active -q $service; then echo $service; fi
done > "$point/services"

# The sources of the VM, with the new repository instead of the old one
cp /etc/apt/sources.list.d/* "$point/sources/"
echo "deb [trusted=yes] $REPO ./" > "$point/sources/cloudstack.list"
apt-get -o Dir::Etc::sourceparts="$point/sources" update
apt-get -o Dir::Etc::sourceparts="$point/sources" install -y --download-only $(cut -d= -f1 "$point/packages")
