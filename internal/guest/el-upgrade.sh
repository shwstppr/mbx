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
systemctl stop cloudstack-management cloudstack-usage cloudstack-agent 2>/dev/null || true
names=$(rpm -qa --qf '%{NAME}\n' 'cloudstack-*' | sort -u)
options=(-y --repofrompath "mbx-new,$REPO" --disablerepo=cloudstack --setopt=mbx-new.gpgcheck=0)
dnf "${options[@]}" distro-sync $names
if rpm -qa --qf '%{NAME}-%{VERSION}-%{RELEASE}\n' 'cloudstack-*' | sort | cmp -s - "$point/packages"; then
  # A rebuild with the same version
  dnf "${options[@]}" reinstall $names
fi
sed -i "s|^baseurl=.*|baseurl=$REPO|" /etc/yum.repos.d/cloudstack.repo
dnf clean all
systemctl daemon-reload

if [[ -d "$point/schema-old" ]]; then
  compare_schema
fi
remove_old_packages /etc/yum.repos.d/cloudstack.repo "$point/cloudstack.repo"
