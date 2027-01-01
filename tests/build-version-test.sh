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

# Checks the package versions made by files/build-version.sh. Version order is
# checked with the real rpm and dpkg rules where those tools are installed.

set -u
cd "$(dirname "$0")/.." || exit 1
source files/build-version.sh

failed=0
check() {
  if [[ "$2" == "$3" ]]; then
    echo "ok   - $1"
  else
    echo "FAIL - $1: expected '$3', got '$2'"
    failed=1
  fi
}

T1=20270101093000
T2=20270102080000
A=abcdef1234567890abcdef1234567890abcdef12
B=0000000134567890abcdef1234567890abcdef12

check "branch" "$(build_release $T1 4.22 "" $A)" "$T1.4.22.gabcdef12"
check "PR" "$(build_release $T1 main 123 $A)" "$T1.pr123.gabcdef12"
check "branch with unsafe characters" "$(build_release $T1 feature/a_b-c "" $A)" "$T1.feature.a.b.c.gabcdef12"
check "full SHA is not repeated" "$(build_release $T1 $A "" $A)" "$T1.gabcdef12"
check "short SHA is not repeated" "$(build_release $T1 abcdef1 "" $A)" "$T1.gabcdef12"
long=$(build_release $T1 "$(printf 'x%.0s' {1..200})" "" $A)
check "long branch is shortened" "${#long}" "65"
check "missing commit is refused" "$(build_release $T1 4.22 "" "" 2>/dev/null || echo refused)" "refused"
check "null commit is refused" "$(build_release $T1 4.22 "" null 2>/dev/null || echo refused)" "refused"
check "bad time is refused" "$(build_release now 4.22 "" $A 2>/dev/null || echo refused)" "refused"

old=$(build_release $T1 4.22 "" $A)
new=$(build_release $T2 4.22 "" $B)
new_pr=$(build_release $T2 main 123 $B)

if command -v rpm >/dev/null; then
  rpm_newer() { check "rpm: $1 > $2" "$(rpm --eval "%{lua:print(rpm.vercmp('$1', '$2'))}")" "1"; }
  rpm_newer "$new" "$old"
  rpm_newer "$new_pr" "$old"
  rpm_newer "$old" 1
  rpm_newer "$old" shapeblue123
else
  echo "skip - rpm is not installed"
fi

if command -v dpkg >/dev/null; then
  deb_newer() { check "dpkg: $1 > $2" "$(dpkg --compare-versions "$1" gt "$2" && echo yes)" "yes"; }
  deb_newer "4.22.1.1+$new" "4.22.1.1+$old"
  deb_newer "4.22.1.1+$new_pr" "4.22.1.1+$old"
  deb_newer "4.22.1.1+$old" 4.22.1.1
  deb_newer 4.22.2.0 "4.22.1.1+$new"
  deb_newer "24.0.0-SNAPSHOT+$new" "24.0.0-SNAPSHOT+$old"
else
  echo "skip - dpkg is not installed"
fi

exit $failed
