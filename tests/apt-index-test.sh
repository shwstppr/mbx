#!/usr/bin/env bash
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

# Makes a repository with two builds of a package and checks that apt reads it and
# picks the newer one. Uses its own apt directories, so needs no root.

set -u
cd "$(dirname "$0")/.." || exit 1
source files/apt-index.sh
source files/build-version.sh

for tool in apt-ftparchive dpkg-deb apt-get apt-cache; do
  command -v $tool >/dev/null || { echo "skip - $tool is not installed"; exit 0; }
done

T=$(mktemp -d)
trap 'rm -rf "$T"' EXIT
failed=0
check() {
  if [[ "$2" == "$3" ]]; then echo "ok   - $1"; else echo "FAIL - $1: expected '$3', got '$2'"; failed=1; fi
}

commit=abcdef1234567890abcdef1234567890abcdef12
old="4.22.1.1+$(build_release 20270101093000 4.22 "" $commit)"
new="4.22.1.1+$(build_release 20270102093000 4.22 "" $commit)"
mkdir -p "$T/repo"
for version in "$new" "$old"; do
  rm -rf "$T/pkg"
  mkdir -p "$T/pkg/DEBIAN"
  printf 'Package: cloudstack-common\nVersion: %s\nArchitecture: all\nMaintainer: mbx\nDescription: test\n' "$version" > "$T/pkg/DEBIAN/control"
  dpkg-deb --build "$T/pkg" "$T/repo/cloudstack-common_${version}_all.deb" >/dev/null
done

make_apt_index "$T/repo"
check "index is made" "$?" 0
make_apt_index "$T/repo"
check "index can be made again" "$?" 0
check "Release does not list itself" "$(grep -c ' Release$' "$T/repo/Release")" 0

mkdir -p "$T"/apt/{etc/apt.conf.d,etc/preferences.d,etc/trusted.gpg.d,state/lists/partial,cache/archives/partial}
touch "$T/apt/status"
echo "deb [trusted=yes] file:$T/repo/ ./" > "$T/apt/etc/sources.list"
opts=(-o "Dir::Etc=$T/apt/etc" -o "Dir::State=$T/apt/state" -o "Dir::State::status=$T/apt/status" -o "Dir::Cache=$T/apt/cache" -o APT::Architecture=amd64)
apt-get "${opts[@]}" update > "$T/log" 2>&1
check "apt reads the index" "$?" 0
check "no apt warnings" "$(grep -cE '^(W|E):' "$T/log")" 0
check "apt picks the newer build" "$(apt-cache "${opts[@]}" policy cloudstack-common | awk '/Candidate/ {print $2}')" "$new"
[[ $failed -eq 0 ]] || cat "$T/log"

exit $failed
