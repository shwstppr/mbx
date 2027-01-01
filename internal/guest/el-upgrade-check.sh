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

# Finds out what is installed, and what the new repository has. Changes nothing.
set -e
fail() { echo "$*" >&2; exit 1; }

. /etc/os-release
rpm -q --quiet cloudstack-common || fail "CloudStack is not installed on this VM"
command -v curl >/dev/null || fail "curl is not installed"
dnf repoquery --help >/dev/null 2>&1 || dnf install -y -q dnf-plugins-core >/dev/null

installed=$(rpm -q --qf '%{VERSION}-%{RELEASE}' cloudstack-common)
echo "mbx:installed=$installed"
echo "mbx:management=$(rpm -q --quiet cloudstack-management && echo yes || true)"
if dnf -q --disablerepo='*' --enablerepo=cloudstack repoquery "cloudstack-common-$installed" 2>/dev/null | grep -q .; then
  echo "mbx:rollback=yes"
fi

if [[ -n "$REPO" ]]; then
  major=el${VERSION_ID%%.*}
  candidates=("$REPO")
  # el9 and el10 can use the packages of el8
  [[ "$REPO" =~ /el[0-9]+$ ]] || candidates+=("$REPO/$major" "$REPO/el8")
  for url in "${candidates[@]}"; do
    if curl -sfL -m 60 -o /dev/null "$url/repodata/repomd.xml"; then
      available=$(dnf -q --repofrompath "mbx-new,$url" --disablerepo='*' --enablerepo=mbx-new --setopt=mbx-new.metadata_expire=0 \
        repoquery --latest-limit 1 --qf '%{version}-%{release}' cloudstack-common | tail -1)
      [[ -n "$available" ]] || fail "$url has no CloudStack packages"
      echo "mbx:repo=$url"
      echo "mbx:available=$available"
      break
    fi
  done
  [[ -n "$available" ]] || fail "no package repository at ${candidates[*]}"
fi

if systemctl is-active -q mysqld && rpm -q --quiet cloudstack-management; then
  echo "mbx:hosts=$(mysql -u root -N -B -e "SELECT private_ip_address FROM cloud.host WHERE type='Routing' AND hypervisor_type='KVM' AND removed IS NULL" | xargs)"
  echo "mbx:servers=$(mysql -u root -N -B -e "SELECT service_ip FROM cloud.mshost WHERE removed IS NULL AND state='Up'" | xargs)"
fi
