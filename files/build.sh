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

set -e

# Read now, as the git clean below removes them
source "$(dirname "$0")/build-version.sh"
source "$(dirname "$0")/apt-index.sh"
BUILD_TIME="${BUILD_TIME:-$(date -u +%Y%m%d%H%M%S)}"

if [[ $DISTRO == "debian" ]]; then
  locale-gen en_US.UTF-8
  update-locale
fi

# printenv

echo "Repo: $GIT_REPO"
echo "Tag: $GIT_TAG"
echo "PR ID: $PR_ID"
echo "ACS Branch: $ACS_BRANCH"
echo "Distro: $DISTRO"
echo "Flags: $FLAGS"
# mbx puts the GitHub token, if any, in ~/.netrc, which git and curl read by
# themselves. Never handle it here: this script is traced into the build log.

export ROOT=/jenkins
cd $ROOT
rm -fr deps/*jar deps/awsapi-lib deps/*.mar NONOSS

# Initialize git repository and fetch code
echo "Initializing git repository..."
if [ ! -d ".git" ]; then
  git init .
fi

# Add remote origin if it doesn't exist
if ! git remote get-url origin >/dev/null 2>&1; then
    echo "Adding remote origin: https://github.com/$GIT_REPO.git"
  git remote add origin "https://github.com/$GIT_REPO.git"
else
    echo "Setting remote origin URL: https://github.com/$GIT_REPO.git"
  git remote set-url origin "https://github.com/$GIT_REPO.git"
fi

# Fetch the repository
echo "Fetching repository from https://github.com/$GIT_REPO.git"
git reset --hard
git clean -fd
git fetch origin --depth=1 --progress

if [[ "${PR_ID}" != "" ]]; then
  # Find base branch
  # and the PR's own commit to identify the build, as the PR is merged locally below
  read -r BASE COMMIT <<< "$(curl -s --netrc-optional https://api.github.com/repos/$GIT_REPO/pulls/$PR_ID | jq -r '"\(.base.ref) \(.head.sha)"')"
  git checkout ${BASE}
else
  # For regular branches/tags
  echo "Fetching and checking out: $ACS_BRANCH"
  if git ls-remote --heads origin "$ACS_BRANCH" | grep -q "$ACS_BRANCH"; then
      # It's a branch
    if [ "$(git rev-parse --abbrev-ref HEAD)" = "$ACS_BRANCH" ]; then
          echo "Already on branch $ACS_BRANCH, pulling latest changes with rebase..."
      git pull --rebase origin "$ACS_BRANCH"
      else
      git fetch origin "$ACS_BRANCH:$ACS_BRANCH" --depth=1 --progress
      git checkout "$ACS_BRANCH"
      fi
  elif git ls-remote --tags origin "$ACS_BRANCH" | grep -q "$ACS_BRANCH"; then
      # It's a tag
    git fetch origin "refs/tags/$ACS_BRANCH:refs/tags/$ACS_BRANCH" --depth=1 --progress
    git checkout "refs/tags/$ACS_BRANCH"
  else
      # Try to fetch as commit SHA
    git checkout "$ACS_BRANCH"
  fi
  COMMIT=$(git rev-parse HEAD)
fi

# Add github remote
git remote add gh https://github.com/$GIT_REPO.git || true

# Apply PR
if [[ "${PR_ID}" != "" ]]; then
  git config --global user.email "you@example.com"
  git config --global user.name "Your Name"

  # Unshallow before merging the PR ref, otherwise git-pr's merge fails with
  # "refusing to merge unrelated histories" since the shallow clone has no
  # common ancestor with the fully-fetched PR history.
  if [ -f .git/shallow ]; then
    echo "Repository is shallow, unshallowing before merging PR..."
    git fetch origin --unshallow --progress
  fi

  sed -i 's/^repoName=.*/repoName=cloudstack/g' tools/git/git-pr
  bash tools/git/git-pr $PR_ID --force
fi

export PATH="$HOME/.jenv/bin:$PATH"
if [[ $DISTRO == "centos6" ]]; then
  export PATH=/opt/rh/maven30/root/usr/bin:/opt/rh/rh-java-common/root/usr/bin:$PATH
fi

eval "$(jenv init -)"
echo $0
cat .java-version || true
jenv shell $(cat .java-version) || true
pwd
whoami
echo $PATH
java -version
javac -version
mvn -version

BUILD_RELEASE=$(build_release "$BUILD_TIME" "$ACS_BRANCH" "$PR_ID" "$COMMIT")

export VERSION=$(grep '<version>' pom.xml | head -2 | tail -1 | cut -d'>' -f2 |cut -d'<' -f1)
echo "Package version: $VERSION, build: $BUILD_RELEASE"
# For the build.json that mbx writes. Not in /jenkins, which is emptied at the end
printf '%s\n' "$COMMIT" "$VERSION" "$BUILD_RELEASE" > /output/build-info
export BASE_VERSION=$(echo $VERSION | awk -F . '{print $1"."$2}')
export ACS_BUILD_OPTS="-Dnoredist -Dnonoss"
export MAVEN_OPTS="-Xmx4096m"

if [[ $DISTRO == "simulator" ]]; then
  # The same build as in the CI of CloudStack, and what its PR preview needs of that
  if [[ -f /output/ci.zip ]]; then
    # What that CI built, which mbx downloaded
    unzip -p /output/ci.zip '*.tar.gz' -x 'm2-*' | tar -xz --no-same-owner
    rm /output/ci.zip
  else
    mvn -B -P developer,systemvm -Dsimulator clean install -DskipTests=true -T"$(nproc)" $FLAGS
  fi
  (cd ui && npm install && npm run build)
  rm -f client/target/original-cloud-client-ui-*.jar
  cp -r --parents client/target/cloud-client-ui-*.jar client/target/{lib,conf,utilities} developer/target/db \
    developer/developer-prefill.sql utils/conf tools/marvin/dist engine/schema/dist setup/dev ui/dist test/integration /output/
  printf '%s\ncommit %s\n' "$GIT_REPO ${PR_ID:+PR }${PR_ID:-$ACS_BRANCH}" "$COMMIT" > /output/PR_INFO
  exit 0
fi

LIBS=NONOSS
if [ ! -d "$LIBS/.git" ]; then
  git clone https://github.com/shapeblue/cloudstack-nonoss.git $LIBS --depth=1 --progress
else
  cd $LIBS
  git pull origin main
  cd $ROOT
fi
cd $LIBS
bash -x install-non-oss.sh
cd $ROOT
cp $LIBS/vhd-util scripts/vm/hypervisor/xenserver/
chmod +x scripts/vm/hypervisor/xenserver/vhd-util

# Debian stuff
if [[ $DISTRO == "debian" ]]; then
  export ACS_BUILD_OPTS="-Dnoredist -Dnonoss $FLAGS"
  rm -frv ../cloudstack*deb
  rm -frv ../cloudstack*.tar.gz
  rm -frv ../cloudstack*.dsc
  rm -frv ../cloudstack*.changes

  PACKAGE_VERSION="${VERSION}+${BUILD_RELEASE}"
  echo "cloudstack (${PACKAGE_VERSION}) unstable; urgency=low" > $ROOT/newchangelog
  echo "" >> $ROOT/newchangelog
  echo "  * Update the version to ${PACKAGE_VERSION}" >> $ROOT/newchangelog
  echo "" >> $ROOT/newchangelog
  echo " -- Apache CloudStack Dev <dev@cloudstack.apache.org>  $(date +'%a, %-d %b %Y %H:%m:%S +0530')" >> $ROOT/newchangelog
  echo "" >> $ROOT/newchangelog
  cat $ROOT/debian/changelog >> $ROOT/newchangelog
  mv $ROOT/newchangelog $ROOT/debian/changelog

  cd $ROOT

    dpkg-buildpackage -uc -us -b
  mv ../cloudstack-*.deb $ROOT
  for pkg in $(ls cloud*.deb);
  do
    cp $pkg /output
  done
  make_apt_index /output
else
  # Centos stuff
  cd $ROOT/packaging
  sed -i "s/DEFREL=.*$/DEFREL='-D_rel ${BUILD_RELEASE}'/g" package.sh

  case $DISTRO in
    el7)
      bash -x package.sh -p noredist -o rhel7 -d centos7 --release $BUILD_RELEASE
      ;;
    el8|el9|el10)  # CloudStack's el9 and el10 packaging are links to el8
      ln -sf /usr/bin/python2 /usr/bin/python
      bash -x package.sh -p noredist -o rhel8 -d centos8 --release $BUILD_RELEASE
      ;;
  esac

  cd $ROOT
  package_folder="dist/rpmbuild/RPMS/x86_64/"
  if [ ! -d $package_folder ];then
    package_folder="dist/rpmbuild/RPMS/noarch/"
  fi
  for pkg in $(ls $package_folder);
  do
    cp $package_folder/$pkg /output
  done
  for f in /etc/yum.repos.d/CentOS-*.repo; do
    [ -e "$f" ] || continue
    sed -i \
      -e 's|^mirrorlist=|#mirrorlist=|g' \
      -e 's|^#baseurl=http://mirror.centos.org|baseurl=https://vault.centos.org|g' \
      "$f"
  done
  dnf install createrepo -y || true
  createrepo /output
fi

rm -rf $ROOT/*

echo "=== BUILD COMPLETED SUCCESSFULLY ==="
