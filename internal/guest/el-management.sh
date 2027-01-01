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

set -ex

systemctl enable --now mysqld
yum install -y python3-pip tar tzdata-java \
  cloudstack-management cloudstack-usage cloudstack-common cloudstack-integration-tests cloudstack-marvin
# For Marvin, which runs on this VM
pip3 install --upgrade pip && pip3 install --ignore-installed netaddr mysql-connector-python==8.0.31 || true

cloudstack-setup-databases cloud:cloud@localhost --deploy-as=root: -i "$VM_IP"
mysql -u root --execute="INSERT INTO cloud.configuration (category, instance, component, name, value) VALUES ('Advanced', 'DEFAULT', 'management-server', 'integration.api.port', '8096');"
cloudstack-setup-management
