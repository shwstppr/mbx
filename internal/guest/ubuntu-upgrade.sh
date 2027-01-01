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

# Installs the new packages. The databases are saved already.
export DEBIAN_FRONTEND=noninteractive
# The Marvin package runs pip, which Ubuntu does not let change the system. This puts only
# Marvin itself beside it. The one that runs tests has its own environment.
export PIP_BREAK_SYSTEM_PACKAGES=1 PIP_IGNORE_INSTALLED=1 PIP_NO_DEPS=1

names=$(cut -d= -f1 "$point/packages")
systemctl stop cloudstack-management cloudstack-usage cloudstack-agent 2>/dev/null || true
# Keeps the packages from starting services
printf '#!/bin/sh\nexit 101\n' > /usr/sbin/policy-rc.d
chmod +x /usr/sbin/policy-rc.d
trap 'rm -f /usr/sbin/policy-rc.d' EXIT
options=(-y -o Dpkg::Options::=--force-confold -o Dir::Etc::sourceparts="$point/sources")
apt-get "${options[@]}" install $names
if dpkg-query -W -f '${Package}=${Version}\n' 'cloudstack-*' | grep -v '=$' | sort | cmp -s - "$point/packages"; then
  # A rebuild with the same version
  apt-get "${options[@]}" install --reinstall $names
fi
cp "$point/sources/cloudstack.list" /etc/apt/sources.list.d/
systemctl daemon-reload

if [[ -d "$point/schema-old" ]]; then
  compare_schema
fi
remove_old_packages /etc/apt/sources.list.d/cloudstack.list "$point/cloudstack.list"
