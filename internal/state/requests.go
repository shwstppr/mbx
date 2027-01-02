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

const requestsFile = "requests.json"

// States of a request.
const (
	Pending  = "pending"
	Approved = "approved"
	Denied   = "denied"
)

// Request is what an agent wants to do with an environment of a person.
type Request struct {
	ID    string    `json:"id"`
	Time  time.Time `json:"time"`
	Agent string    `json:"agent"`
	Env   string    `json:"env"`
	// Owner is the one of the environment.
	Owner   string   `json:"owner,omitempty"`
	Command []string `json:"command"`
	// Final is for what cannot be undone, which is approved only once at a time.
	Final bool   `json:"final,omitempty"`
	State string `json:"state"`
	// Until is set when all changes to the environment are approved up to then, and not
	// only this command, once.
	Until *time.Time `json:"until,omitempty"`
}

// requestLifetime is how long a request is kept, whatever became of it.
const requestLifetime = 24 * time.Hour

// Requests returns the requests that still count, oldest first.
func (s Store) Requests() ([]Request, error) {
	data, err := os.ReadFile(filepath.Join(s.Dir, requestsFile))
	if errors.Is(err, fs.ErrNotExist) {
		return []Request{}, nil
	}
	if err != nil {
		return nil, err
	}
	var all []Request
	if err := json.Unmarshal(data, &all); err != nil {
		return nil, fmt.Errorf("reading %s: %w", requestsFile, err)
	}
	current := []Request{}
	for _, request := range all {
		if request.Until != nil && time.Now().Before(*request.Until) ||
			request.Until == nil && time.Since(request.Time) < requestLifetime {
			current = append(current, request)
		}
	}
	return current, nil
}

// UpdateRequests saves what change returns, like UpdateReservations.
func (s Store) UpdateRequests(change func([]Request) ([]Request, error)) error {
	if err := os.MkdirAll(s.Dir, 0o775); err != nil {
		return err
	}
	unlock, err := lock(filepath.Join(s.Dir, requestsFile))
	if err != nil {
		return err
	}
	defer unlock()
	requests, err := s.Requests()
	if err != nil {
		return err
	}
	if requests, err = change(requests); err != nil {
		return err
	}
	return WriteJSON(filepath.Join(s.Dir, requestsFile), requests)
}
