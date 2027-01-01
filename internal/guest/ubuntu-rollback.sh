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

# Puts back the packages, settings and databases of before an upgrade
set -ex
export DEBIAN_FRONTEND=noninteractive
# The Marvin package runs pip, which Ubuntu does not let change the system. This puts only
# Marvin itself beside it. The one that runs tests has its own environment.
export PIP_BREAK_SYSTEM_PACKAGES=1 PIP_IGNORE_INSTALLED=1 PIP_NO_DEPS=1

point=/root/mbx-upgrades/$POINT
cp "$point/cloudstack.list" /etc/apt/sources.list.d/
apt-get update
packages=$(cat "$point/packages")
options=(-y --allow-downgrades --reinstall -o Dpkg::Options::=--force-confold)
# Downloaded first, so that CloudStack keeps running when that is not possible
apt-get "${options[@]}" install --download-only $packages

systemctl stop cloudstack-management cloudstack-usage cloudstack-agent 2>/dev/null || true
printf '#!/bin/sh\nexit 101\n' > /usr/sbin/policy-rc.d
chmod +x /usr/sbin/policy-rc.d
trap 'rm -f /usr/sbin/policy-rc.d' EXIT
apt-get "${options[@]}" install $packages
# A package can have replaced a file with a link to one of another package, which must not
# be written through
cp -a --remove-destination "$point/etc/." /etc/cloudstack/
systemctl daemon-reload
