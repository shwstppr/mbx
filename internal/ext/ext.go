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

// Package ext calls extensions. An extension is a program that says in JSON what to do for
// a kind of storage, and mbx does it. docs/extensions.md describes this for who writes one.
package ext

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/shapeblue/mbx/internal/errkind"
)

// Format is the version of the requests and answers.
const Format = 1

// Actions of extensions.
const (
	ActionInfo    = "info"
	ActionCreate  = "create"
	ActionConnect = "connect"
	ActionCheck   = "check"
	ActionEnv     = "env"
	ActionHost    = "host"
	ActionPools   = "pools"
	ActionDestroy = "destroy"
)

// Extension is an installed one.
type Extension struct {
	Name string
	Path string
}

// Option is one for 'create' or 'connect'.
type Option struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Default     string `json:"default,omitempty"`
	Required    bool   `json:"required,omitempty"`
	// Secret is for one that people give as the name of a file that has it.
	Secret bool `json:"secret,omitempty"`
}

// Info describes an extension. Create and Connect are nil when it cannot do that.
type Info struct {
	Format      int       `json:"format"`
	Description string    `json:"description"`
	Create      *[]Option `json:"create,omitempty"`
	Connect     *[]Option `json:"connect,omitempty"`
	// Guests are the systems that its KVM hosts can have, el8 and debian.
	Guests []string `json:"guests"`
	// Size is what people can choose for an environment. Without it, they cannot.
	Size *Size `json:"size,omitempty"`
	// HostDisk gives each host an extra disk of that size.
	HostDisk bool `json:"host_disk,omitempty"`
}

// Size is how much storage an environment gets.
type Size struct {
	// Description says what it is for, such as each host.
	Description string `json:"description"`
	// DefaultGB can be 0 for no limit, when it is not for a disk.
	DefaultGB int `json:"default_gb,omitempty"`
}

// Server is the one that an action is about.
type Server struct {
	Name    string `json:"name"`
	Address string `json:"address"`
	// Created is set when mbx made it, and can run scripts on it.
	Created bool            `json:"created"`
	Data    json.RawMessage `json:"data,omitempty"`
}

// Env is the environment that an action is about.
type Env struct {
	Name  string `json:"name"`
	Hosts []Host `json:"hosts,omitempty"`
	// SizeGB is how much storage it gets, or 0 for no limit.
	SizeGB int             `json:"size_gb,omitempty"`
	Data   json.RawMessage `json:"data,omitempty"`
}

// Host is a KVM host of an environment.
type Host struct {
	Name    string `json:"name"`
	Address string `json:"address"`
	OS      string `json:"os"`
	// Disk is the device of the extra disk.
	Disk string `json:"disk,omitempty"`
}

// Request goes to the stdin of an extension.
type Request struct {
	Format  int               `json:"format"`
	Action  string            `json:"action"`
	Options map[string]string `json:"options,omitempty"`
	Server  *Server           `json:"server,omitempty"`
	Env     *Env              `json:"env,omitempty"`
	Host    *Host             `json:"host,omitempty"`
}

// Pool is a primary storage for CloudStack.
type Pool struct {
	Name     string            `json:"name"`
	URL      string            `json:"url"`
	Provider string            `json:"provider,omitempty"`
	Scope    string            `json:"scope,omitempty"`
	Tags     string            `json:"tags,omitempty"`
	Details  map[string]string `json:"details,omitempty"`
}

// Answer comes from its stdout.
type Answer struct {
	Error string `json:"error,omitempty"`
	Fix   string `json:"fix,omitempty"`
	// Data is kept, and is in later requests about the same server or environment.
	Data json.RawMessage `json:"data,omitempty"`
	// Script runs as root on the host for ActionHost, and else on the server.
	Script    string            `json:"script,omitempty"`
	Variables map[string]string `json:"variables,omitempty"`
	// MemoryGB, DiskGB and Template are for a new server.
	MemoryGB int    `json:"memory_gb,omitempty"`
	DiskGB   int    `json:"disk_gb,omitempty"`
	Template string `json:"template,omitempty"`
	Pools    []Pool `json:"pools,omitempty"`
}

// ValidName matches the names of extensions and servers.
var ValidName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,30}[a-z0-9]$`)

// Find returns the extensions in some directories. The first one with a name counts.
func Find(dirs ...string) []Extension {
	found := []Extension{}
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue // most machines do not have all of them
		}
		for _, entry := range entries {
			path := filepath.Join(dir, entry.Name())
			info, err := os.Stat(path)
			if err != nil || !info.Mode().IsRegular() || info.Mode()&0o111 == 0 || !ValidName.MatchString(entry.Name()) ||
				slices.ContainsFunc(found, func(e Extension) bool { return e.Name == entry.Name() }) {
				continue
			}
			found = append(found, Extension{entry.Name(), path})
		}
	}
	slices.SortFunc(found, func(a, b Extension) int { return strings.Compare(a.Name, b.Name) })
	return found
}

// Info asks an extension what it can do.
func (e Extension) Info(ctx context.Context) (Info, error) {
	var info Info
	if err := e.call(ctx, io.Discard, Request{Action: ActionInfo}, &info); err != nil {
		return info, err
	}
	if info.Format != Format {
		return info, fmt.Errorf("extension %s has format %d, and this mbx needs %d", e.Name, info.Format, Format)
	}
	if info.HostDisk && (info.Size == nil || info.Size.DefaultGB < 1) {
		return info, fmt.Errorf("extension %s does not say how large the disks of hosts are", e.Name)
	}
	return info, nil
}

// Ask sends a request. What the extension writes to stderr goes to progress.
func (e Extension) Ask(ctx context.Context, progress io.Writer, request Request) (Answer, error) {
	var answer Answer
	err := e.call(ctx, progress, request, &answer)
	if answer.Error != "" {
		return answer, errkind.WithFix(fmt.Errorf("%s: %s", e.Name, answer.Error), answer.Fix)
	}
	return answer, err
}

func (e Extension) call(ctx context.Context, progress io.Writer, request Request, answer any) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	request.Format = Format
	input, err := json.Marshal(request)
	if err != nil {
		return err
	}
	var output bytes.Buffer
	cmd := exec.CommandContext(ctx, e.Path, request.Action)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = bytes.NewReader(input), &output, progress
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 5 * time.Second
	err = cmd.Run()
	if errors.Is(err, syscall.EPIPE) {
		err = nil // it did not read the request, which info need not do
	}
	if ctx.Err() != nil {
		return fmt.Errorf("extension %s: %w", e.Name, ctx.Err())
	}
	// It can fail and still say why
	if decodeErr := json.Unmarshal(output.Bytes(), answer); decodeErr != nil && err == nil {
		err = fmt.Errorf("its answer is no JSON: %w", decodeErr)
	}
	if err != nil {
		return fmt.Errorf("extension %s, action %s: %w", e.Name, request.Action, err)
	}
	return nil
}

// Merge adds the fields of a JSON object to another one. Both can be empty.
func Merge(into, from json.RawMessage) (json.RawMessage, error) {
	all := map[string]json.RawMessage{}
	for _, data := range []json.RawMessage{into, from} {
		if len(bytes.TrimSpace(data)) == 0 {
			continue
		}
		if err := json.Unmarshal(data, &all); err != nil {
			return nil, fmt.Errorf("data must be a JSON object: %w", err)
		}
	}
	return json.Marshal(all)
}
