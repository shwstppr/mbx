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

# Goes before the upgrade script of each OS
set -ex
point=/root/mbx-upgrades/$POINT

schema() {
  # The SQL files that CloudStack runs when its version changes
  python3 - "$1" <<'PYTHON'
import glob, os, sys, zipfile
for jar in glob.glob("/usr/share/cloudstack-management/lib/cloud*.jar"):
    with zipfile.ZipFile(jar) as z:
        for name in z.namelist():
            if name.startswith("META-INF/db/") and name.endswith(".sql"):
                z.extract(name, sys.argv[1])
PYTHON
}

# Saves the databases, when all management servers are stopped
save_databases() {
  echo "$HOSTS" > "$point/hosts"
  echo "$SERVERS" > "$point/servers"
  # Without the routines, a restored database would miss its procedures
  (set -o pipefail; mysqldump -u root --single-transaction --routines --triggers --databases cloud cloud_usage | gzip > "$point/databases.sql.gz.part")
  mv "$point/databases.sql.gz.part" "$point/databases.sql.gz"
  mysql -u root -N -B -e "SELECT version FROM cloud.version ORDER BY id DESC LIMIT 1" > "$point/version"
  schema "$point/schema-old"
}

# Saves the changes of the SQL files
compare_schema() {
  schema "$point/schema-new"
  (cd "$point" && diff -ruN schema-old schema-new > schema.diff) || true
  rm -rf "$point/schema-old" "$point/schema-new"
}

# Removes local builds that neither this version nor a rollback needs
remove_old_packages() {
  local dir
  for dir in /opt/mbx-packages*; do
    grep -qF "file://$dir " <(sed 's/$/ /' "$@") || rm -rf "$dir"
  done
}

