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

# Builds the Debian packages of CloudStack. mbx makes this image on the machine itself,
# so there is no registry to keep up to date.
FROM ubuntu:24.04

ENV DEBIAN_FRONTEND=noninteractive
RUN apt-get update && apt-get install -y --no-install-recommends \
      apt-utils build-essential bzip2 ca-certificates curl debhelper devscripts equivs file genisoimage git iproute2 jq \
      libffi-dev locales lsb-release maven openjdk-17-jdk openssh-server \
      python3 python3-dev python3-mysql.connector python3-pip python3-setuptools rsync unzip wget xz-utils zip \
    && rm -rf /var/lib/apt/lists/*

# The version that the CI of CloudStack uses. Modules of the UI do not build with the newer
# one of Ubuntu
RUN cd /tmp && curl -fsSLO https://nodejs.org/dist/v16.20.2/node-v16.20.2-linux-x64.tar.xz \
    && echo "874463523f26ed528634580247f403d200ba17a31adf2de98a7b124c6eb33d87  node-v16.20.2-linux-x64.tar.xz" | sha256sum -c \
    && tar xJf node-v16.20.2-linux-x64.tar.xz -C /usr/local --strip-components=1 --no-same-owner && rm node-*

# The packages depend on Node, and those of CloudStack 4.20 and older on Python 2, which is
# not needed to build
RUN cd /tmp && printf '%s\n' 'Package: mbx-builder-dummy' 'Version: 1' \
      'Provides: nodejs (= 16.20.2), python2 (= 2.7.18), python-setuptools' 'Description: satisfies the build dependencies of CloudStack' > dummy \
    && equivs-build dummy && dpkg -i mbx-builder-dummy_*.deb && rm -f dummy mbx-builder-dummy_*

# mbx logs in to run the build. The sources are in a directory of another user
RUN echo 'root:P@ssword123' | chpasswd \
    && echo 'PermitRootLogin yes' > /etc/ssh/sshd_config.d/mbx.conf \
    && mkdir -p /run/sshd /root/.m2/repository \
    && git config --system --add safe.directory '*' \
    && ln -sf /usr/lib/jvm/java-17-openjdk-amd64 /usr/lib/jvm/default-java \
    && echo 'JAVA_HOME=/usr/lib/jvm/java-17-openjdk-amd64' >> /etc/environment
