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
	"syscall"
	"time"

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
	Slot       int    `json:"slot"`
	Hypervisor string `json:"hypervisor"`
	// Storage is the storage server of its primary storage. Without it that is NFS.
	Storage string `json:"storage,omitempty"`
	// Status is empty for environments made by mbx-legacy.
	Status string `json:"status,omitempty"`
	// Repo is where its packages came from.
	Repo string `json:"repo,omitempty"`
	// HostRepo is set when hosts got them from another place.
	HostRepo string `json:"host_repo,omitempty"`
	// Owner is who made it. Environments of older versions have none.
	Owner   string     `json:"owner,omitempty"`
	Created *time.Time `json:"created,omitempty"`
	// Expires is when it can be cleaned up. Without it, that is never.
	Expires *time.Time `json:"expires,omitempty"`
	// MemoryGB is what its VMs can use together.
	MemoryGB int  `json:"memory_gb,omitempty"`
	VMs      []VM `json:"vms"`
}

// Status of an environment.
const (
	Deploying = "deploying"
	Deployed  = "deployed"
	Failed    = "failed"
	// Launched environments have a zone.
	Launched = "launched"
)

// Role is what a VM does. One VM can have several.
type Role string

// Roles of VMs.
const (
	Management Role = "management"
	Host       Role = "host"
	// Storage is an NFS server. Without it an environment uses the one of the machine.
	Storage Role = "storage"
)

// VM is a VM of an environment.
type VM struct {
	Name  string `json:"name"`
	Roles []Role `json:"roles"`
	// OS is the name that package guest has for it. Older environments have EL8, and
	// no name.
	OS string `json:"os,omitempty"`
	// Container is for one that is a container, not a VM.
	Container bool `json:"container,omitempty"`
}

// Has returns whether the VM has a role.
func (v VM) Has(role Role) bool {
	return slices.Contains(v.Roles, role)
}

// With returns the VMs that have a role.
func (e Env) With(role Role) []VM {
	vms := []VM{}
	for _, vm := range e.VMs {
		if vm.Has(role) {
			vms = append(vms, vm)
		}
	}
	return vms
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
		return Env{}, errkind.WithFix(fmt.Errorf("%w: environment %q", errkind.ErrNotFound, name), "see the environments with 'mbx list'")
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
	unlock, err := lock(index)
	if err != nil {
		return err
	}
	defer unlock()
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

// Slots is the number of environments that can exist at a time.
const Slots = 20

// Create saves a new environment in the first free slot and puts it on the list.
// The slot is free if no environment and nothing in taken uses it. fill sets the
// values that depend on the slot, such as the name.
func (s Store) Create(env Env, taken []int, fill func(env *Env, others []Env) error) (Env, error) {
	if err := os.MkdirAll(s.Dir, 0o775); err != nil {
		return env, err
	}
	index := filepath.Join(s.Dir, indexFile)
	unlock, err := lock(index)
	if err != nil {
		return env, err
	}
	defer unlock()
	envs, err := s.List()
	if err != nil {
		return env, err
	}
	content := ""
	for _, other := range envs {
		taken = append(taken, other.Slot)
		content += other.Name + "\n"
	}
	env.Version, env.Slot = Version, 1
	for slices.Contains(taken, env.Slot) {
		env.Slot++
	}
	if env.Slot > Slots {
		return env, fmt.Errorf("%w: all %d environment slots are in use", errkind.ErrConflict, Slots)
	}
	if err := fill(&env, envs); err != nil {
		return Env{}, err
	}
	if err := s.Save(env); err != nil {
		return env, err
	}
	return env, writeFile(index, []byte(content+env.Name+"\n"))
}

// lock makes others that lock the same path wait until unlock is called.
func lock(path string) (unlock func(), err error) {
	file, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o664)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX); err != nil {
		file.Close()
		return nil, err
	}
	return func() { file.Close() }, nil
}

// Path returns the path of a file of an environment.
func (s Store) Path(env, file string) string {
	return filepath.Join(s.Dir, env, file)
}

// Update changes what is saved of an environment. Others that do it at the same time wait,
// so that no change is lost.
func (s Store) Update(name string, change func(*Env)) error {
	unlock, err := lock(filepath.Join(s.Dir, indexFile))
	if err != nil {
		return err
	}
	defer unlock()
	env, err := s.Get(name)
	if err != nil {
		return err
	}
	change(&env)
	return s.Save(env)
}

// Use marks an environment as in use until release is called, or the program ends. Any
// number of programs can do that at the same time. With alone it is only for one that
// finds nobody else using it, and fails with a conflict if not.
func (s Store) Use(name string, alone bool) (release func(), err error) {
	if err := checkName(name); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(s.Path(name, "in-use.lock"), os.O_CREATE|os.O_RDWR, 0o664)
	if errors.Is(err, fs.ErrNotExist) {
		return func() {}, nil // its files are gone, and it must be possible to destroy the rest
	}
	if err != nil {
		return nil, err
	}
	how := syscall.LOCK_SH
	if alone {
		how = syscall.LOCK_EX
	}
	err = syscall.Flock(int(file.Fd()), how|syscall.LOCK_NB)
	// InUse holds it for a moment
	for range 20 {
		if alone || !errors.Is(err, syscall.EWOULDBLOCK) {
			break
		}
		time.Sleep(50 * time.Millisecond)
		err = syscall.Flock(int(file.Fd()), how|syscall.LOCK_NB)
	}
	if errors.Is(err, syscall.EWOULDBLOCK) {
		err = fmt.Errorf("%w: environment %s is in use", errkind.ErrConflict, name)
		if !alone {
			err = fmt.Errorf("%w: environment %s is being cleaned up", errkind.ErrConflict, name)
		}
	}
	if err != nil {
		file.Close()
		return nil, err
	}
	return func() { file.Close() }, nil
}

// InUse returns whether a command uses an environment now.
func (s Store) InUse(name string) bool {
	release, err := s.Use(name, true)
	if err == nil {
		release()
	}
	return errors.Is(err, errkind.ErrConflict)
}

// Save writes env.json, and the files that mbx-legacy reads.
func (s Store) Save(env Env) error {
	if err := checkName(env.Name); err != nil {
		return err
	}
	env.Version = Version
	dir := filepath.Join(s.Dir, env.Name)
	if err := os.MkdirAll(dir, 0o775); err != nil {
		return err
	}
	list := ""
	for _, vm := range env.VMs {
		list += vm.Name + "\n"
	}
	if err := writeFile(filepath.Join(dir, "list"), []byte(list)); err != nil {
		return err
	}
	if err := writeFile(filepath.Join(dir, "hypervisor"), []byte(env.Hypervisor+"\n")); err != nil {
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

// WriteSecret does the same for a file that only its owner can read.
func WriteSecret(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return writeFileMode(path, append(data, '\n'), 0o600)
}

func writeFile(path string, data []byte) error { return writeFileMode(path, data, 0o664) }

func writeFileMode(path string, data []byte, mode fs.FileMode) error {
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
	if err := os.Chmod(tmp.Name(), mode); err != nil {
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
	names, err := readLines(filepath.Join(s.Dir, name, "list"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return Env{}, err
	}
	vms := []VM{}
	for _, vm := range names {
		role := Host
		if strings.Contains(vm, "-mgmt") {
			role = Management
		}
		vms = append(vms, VM{Name: vm, Roles: []Role{role}})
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
