// Licensed to the Apache Software Foundation (ASF) under one
// or more contributor license agreements.  See the NOTICE file
// distributed with this work for additional information
// regarding copyright ownership.  The ASF licenses this file
// to you under the Apache License, Version 2.0 (the
// "License"); you may not use this file except in compliance
// with the License.  You may obtain a copy of the License at
//
//   http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing,
// software distributed under the License is distributed on an
// "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY
// KIND, either express or implied.  See the License for the
// specific language governing permissions and limitations
// under the License.

package infra

import (
	"os"
	"strings"
)

// password is the root password of all templates and builder images.
const password = "P@ssword123"

var sshOptions = []string{
	"-o", "UserKnownHostsFile=/dev/null", "-o", "StrictHostKeyChecking=no", "-o", "LogLevel=ERROR",
	"-o", "ConnectTimeout=10", "-o", "ServerAliveInterval=15",
}

// SSH returns the command that runs args as root on a host, or a shell without args.
// The remote shell splits args again, so use Quote on those that need it.
func SSH(host string, args ...string) Command {
	return withPassword(append(append([]string{"ssh"}, sshOptions...), append([]string{"root@" + host}, args...)...))
}

// SCP returns the command that copies files to a directory on a host.
func SCP(host, dir string, files ...string) Command {
	return withPassword(append(append([]string{"scp"}, sshOptions...), append(files, "root@"+host+":"+dir)...))
}

func withPassword(args []string) Command {
	return Command{Name: "sshpass", Args: append([]string{"-e"}, args...), Env: []string{"SSHPASS=" + password}}
}

// Environ returns the whole environment of a command.
func (c Command) Environ() []string {
	return append(os.Environ(), c.Env...)
}

// Quote makes a value safe to use in a shell command.
func Quote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}
