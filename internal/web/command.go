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

package web

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

// Mbx runs commands of mbx. Tests replace it.
type Mbx interface {
	// JSON returns the result of a command, and a *Failure when it has failed.
	JSON(ctx context.Context, args ...string) ([]byte, error)
	// Stream writes the output of a command to w until it ends.
	Stream(ctx context.Context, w io.Writer, args ...string) error
}

// Failure is the error document of mbx.
type Failure struct {
	Kind    string `json:"kind"`
	Message string `json:"message"`
	Step    string `json:"step,omitempty"`
	Fix     string `json:"fix,omitempty"`
}

func (f *Failure) Error() string { return f.Message }

// Command is an Mbx that runs the program.
type Command struct {
	Path string
}

func (c Command) command(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, c.Path, args...)
	// It can have to clean up
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 10 * time.Second
	return cmd
}

// JSON runs a command with --json.
func (c Command) JSON(ctx context.Context, args ...string) ([]byte, error) {
	cmd := c.command(ctx, append([]string{"--json"}, args...)...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	runErr := cmd.Run()
	var document struct {
		Error json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &document); err != nil {
		if runErr == nil {
			runErr = err
		}
		return nil, fmt.Errorf("mbx %s: %w: %s", args[0], runErr, strings.TrimSpace(stderr.String()))
	}
	// A failed job has a field with that name too, but as text
	if bytes.HasPrefix(document.Error, []byte("{")) {
		failure := new(Failure)
		if err := json.Unmarshal(document.Error, failure); err != nil {
			return nil, err
		}
		return nil, failure
	}
	return stdout.Bytes(), nil
}

// Stream runs a command without --json.
func (c Command) Stream(ctx context.Context, w io.Writer, args ...string) error {
	cmd := c.command(ctx, args...)
	cmd.Stdout, cmd.Stderr = w, w
	return cmd.Run()
}
