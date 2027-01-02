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

package state

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

const (
	serversFile = "servers.json"
	storageFile = "storage.json"
)

// Status of a storage server.
const (
	Creating = "creating"
	Ready    = "ready"
	Removing = "removing"
)

// Server is a storage server that environments share. An extension knows how to use it.
type Server struct {
	Name      string `json:"name"`
	Extension string `json:"extension"`
	// Status is Creating, Ready, Removing or Failed.
	Status string `json:"status"`
	// Address is empty for one that mbx made, as its reservation has it.
	Address string `json:"address,omitempty"`
	// VM is the name of the VM that mbx made for it.
	VM       string     `json:"vm,omitempty"`
	MemoryGB int        `json:"memory_gb,omitempty"`
	Owner    string     `json:"owner,omitempty"`
	Created  *time.Time `json:"created,omitempty"`
	// Data belongs to the extension. It can have secrets.
	Data json.RawMessage `json:"data,omitempty"`
	// Leftovers are environments that are gone, and still have something on it.
	Leftovers []Leftover `json:"leftovers,omitempty"`
}

// Leftover is what an extension needs to clean up after an environment.
type Leftover struct {
	Env  string          `json:"env"`
	Data json.RawMessage `json:"data,omitempty"`
}

// Servers returns the storage servers.
func (s Store) Servers() ([]Server, error) {
	servers := []Server{}
	err := readJSON(filepath.Join(s.Dir, serversFile), &servers)
	return servers, err
}

// UpdateServers saves what change returns. Others wait, and nothing is saved if it fails.
func (s Store) UpdateServers(change func([]Server) ([]Server, error)) error {
	if err := os.MkdirAll(s.Dir, 0o775); err != nil {
		return err
	}
	path := filepath.Join(s.Dir, serversFile)
	unlock, err := lock(path)
	if err != nil {
		return err
	}
	defer unlock()
	servers, err := s.Servers()
	if err != nil {
		return err
	}
	if servers, err = change(servers); err != nil {
		return err
	}
	return WriteSecret(path, servers)
}

// ServerPath returns the directory with the disks of a storage server.
func (s Store) ServerPath(vm string) string { return filepath.Join(s.Dir, "servers", vm) }

// StorageData returns what an extension keeps for an environment, or nil.
func (s Store) StorageData(env string) (json.RawMessage, error) {
	var data json.RawMessage
	err := readJSON(s.Path(env, storageFile), &data)
	return data, err
}

// StoragePath returns its file.
func (s Store) StoragePath(env string) string { return s.Path(env, storageFile) }

// SaveStorageData saves that.
func (s Store) SaveStorageData(env string, data json.RawMessage) error {
	return WriteSecret(s.Path(env, storageFile), data)
}

// readJSON leaves value as it is when there is no file.
func readJSON(path string, value any) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, value); err != nil {
		return fmt.Errorf("reading %s: %w", path, err)
	}
	return nil
}
