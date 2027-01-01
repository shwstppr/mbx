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

# Installs the Marvin of the CloudStack packages, to run the integration tests
pip3 uninstall -y Marvin || true
cd /usr/share/cloudstack-marvin
# Only the packaged version must be installed, not an older one that was unpacked here
if ls Marvin*.tar.gz >/dev/null 2>&1; then
  rm -rf Marvin-*/ archive-marvin.tar.gz
  tar zxf Marvin*.tar.gz
  mv Marvin*.tar.gz archive-marvin.tar.gz
fi
sed -i -E 's/-SNAPSHOT//g; s/mysql-connector-python[[:space:]]*>=[[:space:]]*8\.4\.0/mysql-connector-python <= 8.4.0/' Marvin-*/setup.py
pip3 install --ignore-installed Marvin-*/
pip3 install --ignore-installed mysql-connector-python==8.0.31 || true
ln -sfn /usr/share/cloudstack-integration-tests /marvin/tests
