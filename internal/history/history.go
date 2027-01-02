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

// Package history is the log of what was done with mbx, and by whom.
//
// Each action adds a line when it starts and another one when it ends, so that one that
// was killed is in it too.
package history

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// Action is a command that changed something, or tried to.
type Action struct {
	ID      string    `json:"id"`
	Time    time.Time `json:"time"`
	Owner   string    `json:"owner,omitempty"`
	Command []string  `json:"command,omitempty"`
	// Env is the environment that it was about.
	Env string `json:"env,omitempty"`
	// Ended and ExitCode are not set while it runs, or when it was killed.
	Ended    *time.Time `json:"ended,omitempty"`
	ExitCode *int       `json:"exit_code,omitempty"`
	Error    string     `json:"error,omitempty"`
}

// Log is a file with actions.
type Log struct {
	Path string
}

// Start adds an action, which End must get.
func (l Log) Start(owner string, command []string) (Action, error) {
	random := make([]byte, 6)
	if _, err := rand.Read(random); err != nil {
		return Action{}, err
	}
	action := Action{ID: hex.EncodeToString(random), Time: now(), Owner: owner, Command: command}
	return action, l.add(action)
}

// End adds how an action ended.
func (l Log) End(action Action, env string, code int, err error) error {
	ended := now()
	action.Env, action.Ended, action.ExitCode = env, &ended, &code
	if err != nil {
		action.Error = err.Error()
	}
	return l.add(action)
}

func now() time.Time { return time.Now().UTC().Truncate(time.Second) }

func (l Log) add(action Action) error {
	line, err := json.Marshal(action)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(l.Path), 0o775); err != nil {
		return err
	}
	file, err := os.OpenFile(l.Path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o664)
	if err != nil {
		return err
	}
	// In one write, so that lines of two programs are not mixed
	_, err = file.Write(append(line, '\n'))
	return errors.Join(err, file.Close())
}

// Read returns the last actions that match, oldest first. All of them if last is 0.
func (l Log) Read(last int, match func(Action) bool) ([]Action, error) {
	file, err := os.Open(l.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return []Action{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	all, index := []Action{}, map[string]int{}
	lines := bufio.NewReader(file)
	for {
		line, err := lines.ReadBytes('\n')
		var action Action
		// A line can be cut off when the disk was full
		if json.Unmarshal(line, &action) == nil && action.ID != "" {
			if i, started := index[action.ID]; started {
				all[i] = action
			} else {
				index[action.ID] = len(all)
				all = append(all, action)
			}
		}
		if err != nil {
			break
		}
	}
	matching := []Action{}
	for _, action := range all {
		if match(action) {
			matching = append(matching, action)
		}
	}
	if last > 0 && len(matching) > last {
		matching = matching[len(matching)-last:]
	}
	return matching, nil
}
