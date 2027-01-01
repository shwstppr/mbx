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

# Sourced by build.sh. Gives every build its own, increasing package version, so
# that a newer build of the same branch or PR installs as an upgrade.

# Turns a branch, tag or SHA into text allowed in RPM releases and Debian versions
version_slug() {
  printf '%s' "$1" | tr -c 'A-Za-z0-9' '.' | sed -E 's/\.+/./g; s/^\.//; s/\.$//' | cut -c1-40 | sed 's/\.$//'
}

# Prints <UTC build time>.<source>.g<commit>, e.g. 20270101093000.4.22.gabc12345
# or 20270101093000.pr123.gabc12345. The time comes first as it decides the order.
#   $1 build time (YYYYmmddHHMMSS)  $2 branch/tag/SHA  $3 PR number, if any  $4 commit
build_release() {
  local build_time=$1 ref=$2 pr=$3 commit=$4
  if ! [[ "$build_time" =~ ^[0-9]{14}$ ]]; then
    echo "Invalid build time: '$build_time'" >&2
    return 1
  fi
  if ! [[ "$commit" =~ ^[0-9a-f]{8,}$ ]]; then
    echo "Invalid commit: '$commit'" >&2
    return 1
  fi
  local short=${commit:0:8}
  local source
  if [[ -n "$pr" ]]; then
    source="pr$(version_slug "$pr")"
  elif [[ "$ref" =~ ^[0-9a-f]{7,40}$ && "$commit" == "$ref"* ]]; then
    source=""  # built from a SHA, which is in the version already
  else
    source=$(version_slug "$ref")
  fi
  echo "${build_time}${source:+.$source}.g${short}"
}
