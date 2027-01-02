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

# Makes a Debian package of mbx itself, for Ubuntu 24.04. It has the static program and
# its data files, and asks for the packages that mbx needs. It does not have
# mbx-legacy, which keeps its data beside its code.
#
# Usage: files/mbx-deb.sh [output directory, default: dist]
set -euo pipefail

root="$(cd "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")/.." && pwd -P)"
out="$(mkdir -p "${1:-$root/dist}" && cd "${1:-$root/dist}" && pwd -P)"
cd "$root"

# The time makes a newer build an upgrade
version="0.$(date -u +%Y%m%d%H%M%S)"
if commit=$(git rev-parse --short=8 HEAD 2>/dev/null); then
  version+="+g$commit"
  [[ -z "$(git status --porcelain)" ]] || version+=".changed"
fi

tree=$(mktemp -d)
trap 'rm -rf "$tree"' EXIT
chmod 755 "$tree"
lib="$tree/usr/lib/mbx"
install -d "$lib/bin" "$lib/files" "$lib/marvin" "$lib/templates/xmls" "$tree/usr/bin" "$tree/etc/mbx" \
  "$tree/usr/share/doc/mbx" "$tree/DEBIAN"
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags '-s -w' -o "$lib/bin/mbx" ./cmd/mbx
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags '-s -w' -o "$lib/bin/mbx-web" ./cmd/mbx-web
chmod 755 "$lib"/bin/*
ln -s ../lib/mbx/bin/mbx "$tree/usr/bin/mbx"
ln -s ../lib/mbx/bin/mbx-web "$tree/usr/bin/mbx-web"
install -D -m 644 files/mbx-web.service "$tree/usr/lib/systemd/user/mbx-web.service"
install -m 644 monkeynet.xml "$lib/"
install -m 644 marvin/*.cfg "$lib/marvin/"
install -m 644 files/{build.sh,build-version.sh,apt-index.sh,smoketests.sh,result.py} "$lib/files/"
install -D -m 644 files/builders/debian/Dockerfile "$lib/files/builders/debian/Dockerfile"
install -m 644 templates/md5sum.txt "$lib/templates/"
install -m 644 templates/xmls/mbxt-kvm-*.xml "$lib/templates/xmls/"
install -m 644 README.md AGENTS.md "$tree/usr/share/doc/mbx/"

ln -s /etc/mbx/config.toml "$lib/config.toml"
cat > "$tree/etc/mbx/config.toml" <<'EOF'
# Settings of mbx for all users. ~/.config/mbx/config.toml can change them for one.
boxes_dir = "/var/lib/mbx/boxes"
templates_dir = "/var/lib/mbx/templates"
jobs_dir = "/var/lib/mbx/jobs"

# Storage of the environments, which all-in-one environments do not need
nfs_dir = "/export/testing"

# The network that 'mbx init' makes. Change it before that if it is in use here.
network = "172.20.0.0/16"
EOF
chmod 644 "$tree/etc/mbx/config.toml"
echo /etc/mbx/config.toml > "$tree/DEBIAN/conffiles"

cat > "$tree/DEBIAN/control" <<EOF
Package: mbx
Version: $version
Architecture: amd64
Maintainer: The mbx developers <noreply@example.com>
Installed-Size: $(du -sk "$tree/usr" | cut -f1)
Depends: libvirt-daemon-system, libvirt-clients, qemu-system-x86, qemu-utils, virtinst, sshpass, openssh-client, iputils-ping, ca-certificates
Suggests: nfs-kernel-server, docker.io, acl
Section: admin
Priority: optional
Homepage: https://github.com/shapeblue/mbx
Description: build, deploy and test CloudStack environments
 mbx makes CloudStack environments of KVM virtual machines, such as an
 all-in-one box. Run 'mbx init' after installing it.
EOF

cat > "$tree/DEBIAN/postinst" <<'EOF'
#!/bin/sh
set -e
if [ "$1" = configure ]; then
  # Who can use libvirt can use mbx, and files made here belong to that group too
  install -d -m 2775 -g libvirt /var/lib/mbx /var/lib/mbx/boxes /var/lib/mbx/templates /var/lib/mbx/jobs
  echo "mbx: run 'mbx init' as a user in group libvirt (sudo usermod -aG libvirt <user>, then log in again)"
fi
EOF
cat > "$tree/DEBIAN/postrm" <<'EOF'
#!/bin/sh
set -e
if [ "$1" = purge ] && [ -d /var/lib/mbx ]; then
  rmdir /var/lib/mbx/boxes /var/lib/mbx/templates /var/lib/mbx/jobs /var/lib/mbx 2>/dev/null || true
  [ ! -d /var/lib/mbx ] || echo "mbx: kept the environments and templates in /var/lib/mbx"
fi
EOF
chmod 755 "$tree"/DEBIAN/{postinst,postrm}
deb="$out/mbx_${version}_amd64.deb"
dpkg-deb --root-owner-group --build "$tree" "$deb" >&2
echo "$deb"
