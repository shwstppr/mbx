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

// Package cli is the command line of mbx.
package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"syscall"

	"github.com/shapeblue/mbx/internal/config"
	"github.com/shapeblue/mbx/internal/core"
	"github.com/shapeblue/mbx/internal/infra"
)

// Exit codes.
const (
	exitOK    = 0
	exitError = 1
	exitUsage = 2
)

const usage = `mbx builds, deploys and tests CloudStack environments.

Usage: mbx <command> [arguments]

Commands:
  init       initialise monkeynet and the VM templates
  package    build packages from a git repo and branch, tag, SHA or PR
  list       list environments and templates
  deploy     create a QA environment: a management server and one or two hosts
  launch     launch the zone of a QA environment
  test       show how to run the Marvin tests
  dev        create a dev environment with a single host
  agentscp   copy KVM agent changes to a dev environment and restart the agent
  upgrade    upgrade the CloudStack packages of a running environment
  ssh        ssh into a VM
  start      start all VMs of an environment
  stop       stop all VMs of an environment
  destroy    destroy an environment
  help       show this help
`

// legacyCommands are not ported to Go yet, so mbx-legacy runs them.
var legacyCommands = []string{
	"init", "package", "deploy", "launch", "test", "dev", "agentscp", "upgrade",
	"ssh", "start", "stop", "destroy",
}

// execLegacy replaces this process with mbx-legacy. It returns only on failure.
var execLegacy = func(root string, args []string) error {
	path := filepath.Join(root, "mbx-legacy")
	return fmt.Errorf("running %s: %w", path, syscall.Exec(path, append([]string{path}, args...), os.Environ()))
}

// Run runs a command and returns the exit code of the program.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stdout, usage)
		return exitOK
	}
	command, args := args[0], args[1:]
	switch command {
	case "help", "-h", "--help":
		fmt.Fprint(stdout, usage)
		return exitOK
	}

	cfg, err := config.Load()
	if err != nil {
		return fail(stderr, err)
	}
	switch {
	case command == "list":
		if len(args) > 0 {
			fmt.Fprintln(stderr, "Usage: mbx list")
			return exitUsage
		}
		err = list(ctx, core.New(cfg, infra.Exec{}), stdout)
	case slices.Contains(legacyCommands, command):
		err = execLegacy(cfg.Root, append([]string{command}, args...))
	default:
		fmt.Fprintf(stderr, "mbx: unknown command %q, run 'mbx help' to see the commands\n", command)
		return exitUsage
	}
	if err != nil {
		return fail(stderr, err)
	}
	return exitOK
}

func fail(stderr io.Writer, err error) int {
	fmt.Fprintln(stderr, "mbx:", err)
	return exitError
}
