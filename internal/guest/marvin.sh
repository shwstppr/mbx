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

# Installs the Marvin of the CloudStack packages in its own environment. All systems use
# the same version of Python, as not every one works with the tests and their libraries.
# The test runner nose does not work with it, and pynose is the same program for newer
# versions. The script of a system goes before this and installs python3.12.
mkdir -p /marvin/log
rm -rf /marvin/venv
python3.12 -m venv /marvin/venv
work=$(mktemp -d)
tar xzf "$(ls /usr/share/cloudstack-marvin/*arvin*.tar.gz | head -1)" -C "$work"
# 4.20 and older ask for PyCrypt, which needs a compiler and is not what the tests use
sed -i -E 's/-SNAPSHOT//g; s/"nose[ >=.0-9]*"/"pynose"/; s/"PyCrypt"/"pycryptodome"/; /"ipmisim/d' "$work"/*arvin-*/setup.py
# CloudStack encodes ~ when it checks a signature, and Python has not since 3.7, so requests
# with one in a URL would be refused
sed -i 's/).replace("+", "%20")\]/).replace("+", "%20").replace("~", "%7e")]/' "$work"/*arvin-*/marvin/cloudstackConnection.py
/marvin/venv/bin/pip install "setuptools<81" wheel
# paramiko 5 cannot connect to the CentOS 5 template that 4.22 and older test with
/marvin/venv/bin/pip install "$work"/*arvin-*/ "paramiko<5"
# It asks for pycrypto, which is dead. Marvin has its replacement already
/marvin/venv/bin/pip install --no-deps ipmisim pyghmi
rm -rf "$work"
/marvin/venv/bin/python -c 'import nose, marvin.marvinPlugin, ipmisim.ipmisim'
ln -sfn /usr/share/cloudstack-integration-tests /marvin/tests
