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
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/shapeblue/mbx/internal/errkind"
	"github.com/shapeblue/mbx/internal/state"
)

const me = "agent/me"

// agentCore has an environment of a person, of another agent and of the agent itself.
func agentCore(t *testing.T) *Core {
	t.Helper()
	core, _ := deployCore(t)
	core.owner, core.agentMaxEnvs, core.agentMaxMemoryGB, core.agentExpiry = me, 2, 30, 24*time.Hour
	for _, owner := range []string{"", "person", "agent/other", me} {
		_, err := core.store.Create(state.Env{Kind: "qa", Hypervisor: "kvm", Status: state.Deployed}, nil, func(env *state.Env, _ []state.Env) error {
			env.Name, env.Owner, env.MemoryGB = map[string]string{"": "old", "person": "person", "agent/other": "other", me: "mine"}[owner], owner, 12
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return core
}

func TestAgentsChangeOnlyTheirOwn(t *testing.T) {
	core, ctx := agentCore(t), context.Background()
	for _, name := range []string{"old", "person", "other"} {
		for what, do := range map[string]func() error{
			"start":    func() error { return core.Start(ctx, name) },
			"stop":     func() error { return core.Stop(ctx, name) },
			"destroy":  func() error { return core.Destroy(ctx, name) },
			"launch":   func() error { _, err := core.Launch(ctx, name); return err },
			"test":     func() error { _, err := core.Test(ctx, name, TestOptions{All: true, Tags: "advanced"}); return err },
			"expire":   func() error { _, err := core.Expire(name, time.Hour); return err },
			"login":    func() error { return core.CheckVM(ctx, name) },
			"login ip": func() error { return core.CheckVM(ctx, "10.5.0.1") },
		} {
			if err := do(); !errors.Is(err, errkind.ErrDenied) {
				t.Errorf("%s of %s: got %v", what, name, err)
			}
		}
	}
	if err := core.Destroy(ctx, "mine"); err != nil {
		t.Error(err)
	}
	core.owner = "another person"
	for _, name := range []string{"old", "other"} {
		if err := core.Destroy(ctx, name); err != nil {
			t.Error(err)
		}
	}
}

func TestUpgradeByAgents(t *testing.T) {
	core := agentCore(t)
	for _, options := range []UpgradeOptions{{Target: "10.5.0.99", Repo: "http://x"}, {Target: "mine", Repo: "http://x", Hosts: []string{"10.5.0.1"}}} {
		if _, err := core.Upgrade(context.Background(), options); !errors.Is(err, errkind.ErrDenied) {
			t.Errorf("%+v: got %v", options, err)
		}
	}
}

func TestLimits(t *testing.T) {
	core := agentCore(t)
	others, _ := core.store.List()
	if err := core.checkLimits(others, "new", 1); !errors.Is(err, errkind.ErrDenied) {
		t.Errorf("number: got %v", err)
	}
	core.agentMaxEnvs = 3
	if err := core.checkLimits(others, "new", 6); err != nil {
		t.Error(err)
	}
	if err := core.checkLimits(others, "new", 7); !errors.Is(err, errkind.ErrDenied) {
		t.Errorf("memory: got %v", err)
	}
	others = append(others, state.Env{Name: "qa5-a-b-1a2b3c4d-kvm", Owner: me})
	if err := core.checkLimits(others, "a-b", 0); !errors.Is(err, errkind.ErrConflict) {
		t.Errorf("same name: got %v", err)
	}
	core.owner = "person"
	if err := core.checkLimits(others, "new", 100); err != nil {
		t.Error(err)
	}
}

func TestExpiry(t *testing.T) {
	core := agentCore(t)
	for _, test := range []struct {
		owner   string
		options DeployOptions
		want    time.Duration // 0 for never, -1 for an error
	}{
		{me, DeployOptions{}, 24 * time.Hour},
		{me, DeployOptions{Lifetime: time.Hour}, time.Hour},
		{me, DeployOptions{Lifetime: 25 * time.Hour}, -1},
		{me, DeployOptions{Forever: true}, -1},
		{"person", DeployOptions{}, 0},
		{"person", DeployOptions{Lifetime: 100 * time.Hour}, 100 * time.Hour},
	} {
		core.owner = test.owner
		expires, err := core.expiryOf(test.options)
		switch {
		case (err != nil) != (test.want < 0), (expires == nil) != (test.want <= 0):
			t.Errorf("%+v: got %v, %v", test, expires, err)
		case expires != nil && time.Until(expires.Add(2*time.Second)) < test.want:
			t.Errorf("%+v: got %v", test, expires)
		}
	}
}

func TestCleanup(t *testing.T) {
	core, ctx := agentCore(t), context.Background()
	past := time.Now().Add(-time.Minute)
	expire := func(names ...string) {
		for _, name := range names {
			if err := core.store.Update(name, func(env *state.Env) { env.Expires = &past }); err != nil {
				t.Fatal(err)
			}
		}
	}
	expire("mine", "other")
	if got, err := core.Cleanup(ctx, true); err != nil || !reflect.DeepEqual(got, Cleaned{[]string{"mine"}, []string{}}) {
		t.Errorf("dry run: got %v, %v", got, err)
	}
	release, err := core.store.Use("mine", false)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := core.Cleanup(ctx, false); err != nil || !reflect.DeepEqual(got, Cleaned{[]string{}, []string{"mine"}}) {
		t.Errorf("in use: got %v, %v", got, err)
	}
	if listing, err := core.List(ctx); err != nil || !listing.Envs[3].InUse || listing.Envs[0].InUse {
		t.Errorf("list: got %+v, %v", listing, err)
	}
	// It can be extended while it is in use
	if _, err := core.Expire("mine", time.Hour); err != nil {
		t.Error(err)
	}
	release()
	if got, err := core.Cleanup(ctx, false); err != nil || len(got.Destroyed) != 0 {
		t.Errorf("extended: got %v, %v", got, err)
	}
	expire("mine")
	core.owner = "person"
	if got, err := core.Cleanup(ctx, false); err != nil || !reflect.DeepEqual(got, Cleaned{[]string{"other", "mine"}, []string{}}) {
		t.Errorf("got %v, %v", got, err)
	}
	if envs, _ := core.store.List(); len(envs) != 2 {
		t.Errorf("left: %v", envs)
	}
}

func TestParseLifetime(t *testing.T) {
	for text, want := range map[string]time.Duration{"90m": 90 * time.Minute, "3d": 72 * time.Hour, "never": 0} {
		if got, err := ParseLifetime(text); err != nil || got != want {
			t.Errorf("%s: got %v, %v", text, got, err)
		}
	}
	for _, text := range []string{"", "0h", "-1h", "0d", "-2d", "8", "d", "9999999d", "soon"} {
		if got, err := ParseLifetime(text); !errors.Is(err, errkind.ErrUsage) {
			t.Errorf("%q: got %v, %v", text, got, err)
		}
	}
}

func TestOwnerOf(t *testing.T) {
	if got, err := OwnerOf("claude"); err != nil || got != "agent/claude" || !IsAgent(got) {
		t.Errorf("got %q, %v", got, err)
	}
	if got, err := OwnerOf(""); err != nil || IsAgent(got) {
		t.Errorf("got %q, %v", got, err)
	}
	if _, err := OwnerOf("a b"); !errors.Is(err, errkind.ErrUsage) {
		t.Errorf("got %v", err)
	}
}
