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

# Goes after the script that installs the packages. The large jar of CloudStack can contain
# an unsigned copy of BouncyCastle, older than the signed jars beside it. Java reads the
# jars in the order of the directory, which differs per disk and version, and CloudStack
# main does not start when the large one comes first. Then this puts the others before it.
fix_jar_order() {
  local lib=/usr/share/cloudstack-management/lib defaults=/etc/default/cloudstack-management
  local override=/etc/default/cloudstack-management-mbx dropin=/etc/systemd/system/cloudstack-management.service.d/mbx-jar-order.conf
  [[ -d $lib && -f $defaults ]] || return 0
  rm -f "$override" "$dropin"
  if python3 - "$lib" <<'EOF'
import os, re, sys, zipfile
lib = sys.argv[1]
jars = [e.name for e in os.scandir(lib) if e.name.endswith(".jar")]  # not sorted, as Java
large = [i for i, jar in enumerate(jars) if re.match(r"cloudstack-\d", jar)]
signed = [i for i, jar in enumerate(jars) if jar.startswith("bcp")]
wrong = large and signed and large[0] < max(signed)
sys.exit(0 if wrong and "org/bouncycastle/jce/provider/BouncyCastleProvider.class" in zipfile.ZipFile(os.path.join(lib, jars[large[0]])).namelist() else 1)
EOF
  then
    local first
    first=$(printf '%s:' "$lib"/bc*.jar)
    (. "$defaults"; echo "CLASSPATH=\"$first$CLASSPATH\"") > "$override"
    mkdir -p "${dropin%/*}"
    printf '[Service]\nEnvironmentFile=%s\n' "$override" > "$dropin"
    echo "Warning: CloudStack has two versions of BouncyCastle here, in an order that can keep it from starting. mbx changed the order in $dropin"
  fi
  systemctl daemon-reload
}
fix_jar_order
