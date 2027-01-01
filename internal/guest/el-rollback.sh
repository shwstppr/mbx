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

point=/root/mbx-upgrades/$POINT
cp "$point/cloudstack.repo" /etc/yum.repos.d/
dnf clean all
packages=$(cat "$point/packages")
rpm -qa --qf '%{NAME}-%{VERSION}-%{RELEASE}\n' 'cloudstack-*' | sort > /tmp/mbx-packages
action=
cmp -s /tmp/mbx-packages "$point/packages" && action=reinstall || action=install
# Downloaded first, so that CloudStack keeps running when that is not possible
dnf -y $action --downloadonly $packages

systemctl stop cloudstack-management cloudstack-usage cloudstack-agent 2>/dev/null || true
dnf -y $action $packages
# A package can have replaced a file with a link to one of another package, which must not
# be written through
cp -a --remove-destination "$point/etc/." /etc/cloudstack/
systemctl daemon-reload
