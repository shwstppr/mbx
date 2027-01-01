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

package cli

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"

	"github.com/shapeblue/mbx/internal/errkind"
	"github.com/shapeblue/mbx/internal/infra"
)

func (a *app) start(ctx context.Context, args []string) error {
	return a.onEnv(ctx, "start", args, a.core.Start)
}

func (a *app) stop(ctx context.Context, args []string) error {
	return a.onEnv(ctx, "stop", args, a.core.Stop)
}

func (a *app) destroy(ctx context.Context, args []string) error {
	return a.onEnv(ctx, "destroy", args, a.core.Destroy)
}

func (a *app) onEnv(ctx context.Context, command string, args []string, do func(context.Context, string) error) error {
	if len(args) != 1 {
		return fmt.Errorf("%w: mbx %s <environment>, run 'mbx list' to see them", errkind.ErrUsage, command)
	}
	if err := do(ctx, args[0]); err != nil {
		return err
	}
	if a.json {
		return a.printJSON(map[string]string{"command": command, "result": "ok"})
	}
	return nil
}

// execProgram replaces this process. It returns only on failure.
var execProgram = func(command infra.Command) error {
	path, err := exec.LookPath(command.Name)
	if err != nil {
		return err
	}
	return syscall.Exec(path, append([]string{command.Name}, command.Args...), append(os.Environ(), command.Env...))
}

func (a *app) ssh(ctx context.Context, args []string) error {
	if a.json {
		return fmt.Errorf("%w: ssh has no JSON output", errkind.ErrUsage)
	}
	if len(args) == 0 || args[0] == "" || strings.HasPrefix(args[0], "-") {
		return fmt.Errorf("%w: mbx ssh <VM or IP address> [command]", errkind.ErrUsage)
	}
	return execProgram(infra.SSH(a.core.Address(ctx, args[0]), args[1:]...))
}
