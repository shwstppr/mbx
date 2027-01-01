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

# Sourced by build.sh. Turns a directory of .deb files into a repository that apt
# can install from, as createrepo does for the RPMs.
make_apt_index() {
  (
    cd "$1" || exit 1
    rm -f Packages Packages.gz Release
    apt-ftparchive packages . > Packages || exit 1
    gzip -9 < Packages > Packages.gz || exit 1
    # Written outside first, as Release must not list itself
    release=$(mktemp) || exit 1
    apt-ftparchive -o APT::FTPArchive::Release::Origin=mbx \
      -o APT::FTPArchive::Release::Label=CloudStack release . > "$release" || exit 1
    cat "$release" > Release
    rm -f "$release"
  )
}
