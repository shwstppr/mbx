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
# Prints the newest version of cloudstack-common in a repository
newest() {
  local versions version best=
  versions=$(curl -sfL -m 60 "$1/Packages" || curl -sfL -m 60 "$1/Packages.gz" | gunzip 2>/dev/null) || true
  for version in $(awk '/^Package: /{p=$2} /^Version: /{if (p == "cloudstack-common") print $2}' <<< "$versions"); do
    if [[ -z "$best" ]] || dpkg --compare-versions "$version" gt "$best"; then best=$version; fi
    [[ "$version" != "${2:-}" ]] || { echo "$version"; return; }
  done
  [[ -n "${2:-}" ]] || echo "$best"
}

installed=$(dpkg-query -W -f '${Version}' cloudstack-common 2>/dev/null) || fail "CloudStack is not installed on this VM"
has_management=$(dpkg-query -W -f '${Version}' cloudstack-management 2>/dev/null || true)
echo "mbx:installed=$installed"
echo "mbx:management=${has_management:+yes}"
old=$(grep -oE '(http|https|file)://[^ ]+' /etc/apt/sources.list.d/cloudstack.list 2>/dev/null | head -1 || true)
if [[ -n "$old" && -n "$(newest "${old%/}" "$installed")" ]]; then
  echo "mbx:rollback=yes"
fi

if [[ -n "$REPO" ]]; then
  available=
  for url in "$REPO" "$REPO/debian"; do
    available=$(newest "$url")
    if [[ -n "$available" ]]; then
      echo "mbx:repo=$url"
      echo "mbx:available=$available"
      break
    fi
  done
  [[ -n "$available" ]] || fail "no package repository with CloudStack at $REPO or $REPO/debian"
fi

if [[ -n "$has_management" ]] && systemctl is-active -q mysql; then
  echo "mbx:hosts=$(mysql -u root -N -B -e "SELECT private_ip_address FROM cloud.host WHERE type='Routing' AND hypervisor_type='KVM' AND removed IS NULL" | xargs)"
  echo "mbx:servers=$(mysql -u root -N -B -e "SELECT service_ip FROM cloud.mshost WHERE removed IS NULL AND state='Up'" | xargs)"
fi
