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

# Runs the package command of mbx-legacy, or of the mbx given as argument, with docker and ssh replaced by stubs, to check what happens
# to the packages, containers and token when a build works, fails or is interrupted.

set -u
cd "$(dirname "$0")/.." || exit 1
MBX=${1:-$PWD/mbx-legacy}
T=$(mktemp -d)
[[ -n "${KEEP:-}" ]] || trap 'rm -rf "$T"' EXIT
mkdir -p "$T/bin" "$T/tmp"
export T PATH="$T/bin:$PATH" TMPDIR="$T/tmp"

cat > "$T/bin/docker" <<'EOF'
#!/bin/bash
echo "docker $*" >> "$T/calls"
case "$1 $2" in
  "run -d") echo "$*" | grep -oE '[^ ]+:/output' | sed 's#:/output##' > "$T/staging" ;;
  "run --rm") dir=$(echo "$*" | grep -oE '[^ ]+:/dir' | sed 's#:/dir##'); find "$dir" -mindepth 1 -delete ;;
  "inspect "*) echo 127.0.0.1 ;;
  "rm -f") [[ "$RESULT" != interrupt ]] || { kill -TERM $PPID; sleep 0.2; } ;; # interrupted again
esac
EOF
cat > "$T/bin/sshpass" <<'EOF'
#!/bin/bash
echo "ssh $*" >> "$T/calls"
staging=$(cat "$T/staging")
case "$*" in
  *.netrc*) cat > "$T/netrc" ;;
  *build.sh) [[ "$*" == *scp* ]] && exit 0
    case "$RESULT" in
      ok) echo new > "$staging/new.rpm" ;;
      empty) ;;
      fail) echo half > "$staging/half.rpm"; exit 7 ;;
      interrupt) echo half > "$staging/half.rpm"; kill -TERM $PPID; exit 1 ;;
    esac ;;
esac
EOF
printf '#!/bin/bash\n' > "$T/bin/nc"
printf '#!/bin/bash\ncat /proc/sys/kernel/random/uuid\n' > "$T/bin/uuid"
chmod +x "$T"/bin/*

failed=0
check() {
  if [[ "$2" == "$3" ]]; then echo "ok   - $1"; else echo "FAIL - $1: expected '$3', got '$2'"; failed=1; fi
}
# Prepares a previous good build, runs a new one and sets rc and files
run() {
  rm -rf "$T/out" "$T/calls" "$T/netrc"
  mkdir -p "$T/out/4.22/el8/repodata"
  echo old > "$T/out/4.22/el8/old.rpm"
  RESULT=$1 "$MBX" package --tag 4.22 --distro "${2:-el8}" --no-cache --output-dir "$T/out" --github-token dummy-secret > "$T/log" 2>&1
  rc=$?
  files=$(cd "$T/out" && find . -type f | sort | xargs)
  built=$(grep -c 'bash -x /jenkins/build.sh' "$T/calls")
  removed=$(grep -c 'docker rm -f builder-' "$T/calls")
  leftovers=$(find "$T/out" -maxdepth 2 -name '*.building-*' -o -maxdepth 2 -name '*.previous-*' | wc -l)
  leftovers=$((leftovers + $(find "$T/tmp" -mindepth 1 | wc -l)))
}

run ok
check "success: exit code" "$rc" 0
check "success: old packages are replaced" "$files" "./4.22/el8/new.rpm"
check "success: container is removed" "$removed" 1
check "success: nothing is left behind" "$leftovers" 0
check "token reaches the builder" "$(grep -c 'password dummy-secret' "$T/netrc")" 2
check "token is not on a command line" "$(grep -c dummy-secret "$T/calls")" 0
check "token is not in the log" "$(grep -c dummy-secret "$T/log")" 0

for result in fail empty interrupt; do
  run $result
  check "$result: build was started" "$built" 1
  check "$result: exit code is an error" "$([[ $rc -ne 0 ]] && echo yes)" yes
  check "$result: old packages are kept" "$files" "./4.22/el8/old.rpm"
  check "$result: container is removed" "$removed" 1
  check "$result: nothing is left behind" "$leftovers" 0
done

for distro in el9 el10; do
  run ok $distro
  check "$distro uses the EL8 builder" "$(grep -c 'run -d .*centos8-cloudstack-builder' "$T/calls")" 1
done

exit $failed
