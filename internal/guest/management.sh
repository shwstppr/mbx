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

# Makes the database, on the first management server
set -ex

if systemctl cat mysql >/dev/null 2>&1; then
  # Ubuntu, where it would listen only on localhost
  sed -i 's/^bind-address.*/bind-address = 0.0.0.0/' /etc/mysql/mysql.conf.d/mysqld.cnf
  systemctl enable mysql
  systemctl restart mysql
else
  systemctl enable --now mysqld
fi
cloudstack-setup-databases cloud:cloud@localhost --deploy-as=root: -i "$VM_IP"
setting() {
  mysql -u root --execute="INSERT INTO cloud.configuration (category, instance, component, name, value) VALUES ('Advanced', 'DEFAULT', 'management-server', '$1', '$2');"
}
setting integration.api.port 8096
if [[ "$SERVERS" == *,* ]]; then
  # Hosts get this list of servers, and each starts with another one
  setting host "$SERVERS"
  setting indirect.agent.lb.algorithm roundrobin
fi
cloudstack-setup-management
