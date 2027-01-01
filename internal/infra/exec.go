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

// Package infra talks to the programs on the host that mbx works through.
package infra

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

// Command is a program to run with its output going somewhere.
type Command struct {
	Name   string
	Args   []string
	Env    []string // added to the environment
	Stdin  io.Reader
	Output io.Writer // stdout and stderr
	// Protected keeps Ctrl-C in the terminal from reaching it, for cleaning up.
	Protected bool
}

// Runner runs programs. Tests replace it.
type Runner interface {
	// Output returns what the program writes to stdout.
	Output(ctx context.Context, name string, args ...string) (string, error)
	Run(ctx context.Context, command Command) error
}

// Exec is the Runner that really runs programs.
type Exec struct{}

// Output implements Runner. The error holds what the program wrote to stderr.
func (Exec) Output(ctx context.Context, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	// Output is parsed, so it must not be translated
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return "", fmt.Errorf("%s: %w: %s", name, err, msg)
		}
		return "", fmt.Errorf("%s: %w", name, err)
	}
	return stdout.String(), nil
}

// Run implements Runner.
func (Exec) Run(ctx context.Context, command Command) error {
	cmd := exec.CommandContext(ctx, command.Name, command.Args...)
	cmd.Env = command.Environ()
	cmd.Stdin, cmd.Stdout, cmd.Stderr = command.Stdin, command.Output, command.Output
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: command.Protected}
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 10 * time.Second
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return fmt.Errorf("%s: %w", command.Name, err)
	}
	return nil
}
