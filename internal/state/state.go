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

// Package state keeps what mbx knows about each environment.
//
// An environment is a directory in the boxes directory with an env.json file.
// Environments made by mbx-legacy have no env.json, so theirs is worked out from
// the files that script writes.
package state

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/shapeblue/mbx/internal/errkind"
)

// Version is the env.json format written by this mbx.
const Version = 1

const (
	envFile   = "env.json"
	indexFile = "boxes.list"
)

// Env describes an environment.
type Env struct {
	Version int    `json:"version"`
	Name    string `json:"name"`
	// Kind is "qa" or "dev".
	Kind string `json:"kind"`
	// Slot is the number that the environment's IP ranges and VLANs come from.
	Slot       int      `json:"slot"`
	Hypervisor string   `json:"hypervisor"`
	VMs        []string `json:"vms"`
}

// Store reads and writes the environments in a boxes directory.
type Store struct {
	Dir string
}

// List returns all environments, in the order they were made.
func (s Store) List() ([]Env, error) {
	names, err := readLines(filepath.Join(s.Dir, indexFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	envs := make([]Env, 0, len(names))
	for _, name := range names {
		env, err := s.Load(name)
		if err != nil {
			return nil, err
		}
		envs = append(envs, env)
	}
	return envs, nil
}

// Get returns an environment that List has, by its whole name.
func (s Store) Get(name string) (Env, error) {
	names, err := readLines(filepath.Join(s.Dir, indexFile))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return Env{}, err
	}
	if !slices.Contains(names, name) {
		return Env{}, fmt.Errorf("%w: environment %q, run 'mbx list' to see them", errkind.ErrNotFound, name)
	}
	return s.Load(name)
}

// Remove deletes the files of an environment, its VM disks too, and takes it off the list.
func (s Store) Remove(name string) error {
	if err := checkName(name); err != nil {
		return err
	}
	if err := os.RemoveAll(filepath.Join(s.Dir, name)); err != nil {
		return err
	}
	index := filepath.Join(s.Dir, indexFile)
	names, err := readLines(index)
	if err != nil {
		return err
	}
	names = slices.DeleteFunc(names, func(other string) bool { return other == name })
	content := ""
	for _, other := range names {
		content += other + "\n"
	}
	return writeFile(index, []byte(content))
}

// Load returns one environment.
func (s Store) Load(name string) (Env, error) {
	if err := checkName(name); err != nil {
		return Env{}, err
	}
	data, err := os.ReadFile(filepath.Join(s.Dir, name, envFile))
	if errors.Is(err, fs.ErrNotExist) {
		return s.loadLegacy(name)
	}
	if err != nil {
		return Env{}, err
	}
	var env Env
	if err := json.Unmarshal(data, &env); err != nil {
		return Env{}, fmt.Errorf("environment %s: reading %s: %w", name, envFile, err)
	}
	if env.Version > Version {
		return Env{}, fmt.Errorf("environment %s was made by a newer mbx, please update", name)
	}
	return env, nil
}

// Save writes env.json.
func (s Store) Save(env Env) error {
	if err := checkName(env.Name); err != nil {
		return err
	}
	env.Version = Version
	dir := filepath.Join(s.Dir, env.Name)
	if err := os.MkdirAll(dir, 0o775); err != nil {
		return err
	}
	return WriteJSON(filepath.Join(dir, envFile), env)
}

// WriteJSON writes a file in one step, so that a reader never sees half of it.
func WriteJSON(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return writeFile(path, append(data, '\n'))
}

func writeFile(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o664); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// legacyName matches names such as qa1-mytest-2fcd26d4-kvm and dev1-mytest-kvm.
var legacyName = regexp.MustCompile(`^(qa|dev)([0-9]+)-.*-([a-z]+)$`)

func (s Store) loadLegacy(name string) (Env, error) {
	match := legacyName.FindStringSubmatch(name)
	if match == nil {
		return Env{}, fmt.Errorf("environment %s has no %s and its name is not in a known form", name, envFile)
	}
	slot, err := strconv.Atoi(match[2])
	if err != nil {
		return Env{}, fmt.Errorf("environment %s: %w", name, err)
	}
	// The list is missing when a deploy stopped before its first VM
	vms, err := readLines(filepath.Join(s.Dir, name, "list"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return Env{}, err
	}
	return Env{Name: name, Kind: match[1], Slot: slot, Hypervisor: match[3], VMs: vms}, nil
}

// checkName keeps names from pointing outside the boxes directory.
func checkName(name string) error {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\x00") {
		return fmt.Errorf("invalid environment name %q", name)
	}
	return nil
}

func readLines(path string) ([]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return strings.Fields(string(data)), nil
}
