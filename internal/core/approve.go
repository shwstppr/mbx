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

package core

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/shapeblue/mbx/internal/config"
	"github.com/shapeblue/mbx/internal/errkind"
	"github.com/shapeblue/mbx/internal/infra"
	"github.com/shapeblue/mbx/internal/state"
)

// checkEnv returns an error when an agent may not change an environment. For those of
// people that depends on the config file. Final is for what cannot be undone, which
// agents can never do there without asking.
func (c *Core) checkEnv(env state.Env, final bool) error {
	denied := c.CheckOwner("environment "+env.Name, env.Owner)
	switch {
	case denied == nil:
		return nil
	case IsAgent(env.Owner):
		return denied
	case c.agentAccess == config.AccessAllow && !final:
		return nil
	case c.agentAccess == config.AccessAllow, c.agentAccess == config.AccessAsk:
		return c.askFor(env, final)
	}
	return denied
}

// askFor returns nil when a person has approved the command, and else makes a request.
func (c *Core) askFor(env state.Env, final bool) error {
	id, err := randomID()
	if err != nil {
		return err
	}
	var answer error
	err = c.store.UpdateRequests(func(all []state.Request) ([]state.Request, error) {
		for i, r := range all {
			if r.Agent != c.owner || r.Env != env.Name {
				continue
			}
			if r.Until != nil && !final {
				return all, nil
			}
			if r.Until != nil || !slices.Equal(r.Command, c.command) {
				continue
			}
			switch r.State {
			case state.Approved: // once
				return slices.Delete(all, i, i+1), nil
			case state.Denied:
				answer = fmt.Errorf("%w: a person has denied this, request %s", errkind.ErrDenied, r.ID)
				return all, nil
			}
			answer = needsApproval(r)
			return all, nil
		}
		request := state.Request{ID: id, Time: *now(), Agent: c.owner, Env: env.Name, Owner: env.Owner, Command: c.command, Final: final, State: state.Pending}
		answer = needsApproval(request)
		return append(all, request), nil
	})
	if err != nil {
		return err
	}
	return answer
}

func needsApproval(r state.Request) error {
	owner := r.Owner
	if owner == "" {
		owner = "a person"
	}
	return errkind.WithFix(fmt.Errorf("%w: environment %s belongs to %s, this is request %s", errkind.ErrApproval, r.Env, owner, r.ID),
		fmt.Sprintf("ask the person to run 'mbx approve %s' in a terminal, then run the same command again", r.ID))
}

// Requests returns what agents have asked for, and what is approved now.
func (c *Core) Requests() ([]state.Request, error) {
	return c.store.Requests()
}

// Answer approves or denies a request. With a lifetime it approves all changes of the
// agent to the environment for that long, but nothing that cannot be undone.
func (c *Core) Answer(id string, approve bool, lifetime time.Duration) (state.Request, error) {
	var answered state.Request
	if err := c.CheckPerson("mbx approve"); err != nil {
		return answered, err
	}
	err := c.store.UpdateRequests(func(all []state.Request) ([]state.Request, error) {
		i := slices.IndexFunc(all, func(r state.Request) bool { return r.ID == id })
		if i < 0 {
			return nil, errkind.WithFix(fmt.Errorf("%w: request %q", errkind.ErrNotFound, id), "see them with 'mbx approve'")
		}
		if lifetime > 0 && all[i].Final {
			return nil, fmt.Errorf("%w: this cannot be undone, so it can be approved only once, without --for", errkind.ErrUsage)
		}
		all[i].State, all[i].Until = state.Denied, nil
		if approve {
			all[i].State = state.Approved
			if lifetime > 0 {
				until := now().Add(lifetime)
				all[i].Until = &until
			} else {
				// The agent has a day from now to use it
				all[i].Time = *now()
			}
		}
		answered = all[i]
		return all, nil
	})
	return answered, err
}

// CommandLine returns a command as it can be typed, without anything that could hide
// a part of it on a terminal.
func CommandLine(command []string) string {
	words := []string{"mbx"}
	for _, word := range command {
		if plainWord.MatchString(word) {
			words = append(words, word)
		} else if quoted := infra.Quote(word); strings.ContainsFunc(word, notPrintable) {
			words = append(words, fmt.Sprintf("%+q", word))
		} else {
			words = append(words, quoted)
		}
	}
	return strings.Join(words, " ")
}
