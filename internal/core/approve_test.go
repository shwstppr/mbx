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
	"testing"
	"time"

	"github.com/shapeblue/mbx/internal/config"
	"github.com/shapeblue/mbx/internal/errkind"
	"github.com/shapeblue/mbx/internal/state"
)

// as calls do as somebody with a command line.
func as(c *Core, owner, command string, do func() error) error {
	c.owner, c.command = owner, []string{command}
	return do()
}

func TestAccessToEnvsOfPeople(t *testing.T) {
	for _, test := range []struct {
		access               string
		change, final, agent error
	}{
		{config.AccessDeny, errkind.ErrDenied, errkind.ErrDenied, errkind.ErrDenied},
		{"", errkind.ErrDenied, errkind.ErrDenied, errkind.ErrDenied},
		{config.AccessAsk, errkind.ErrApproval, errkind.ErrApproval, errkind.ErrDenied},
		{config.AccessAllow, nil, errkind.ErrApproval, errkind.ErrDenied},
	} {
		core, ctx := agentCore(t), context.Background()
		core.agentAccess = test.access
		for _, name := range []string{"old", "person"} {
			if err := as(core, me, "stop "+name, func() error { return core.Stop(ctx, name) }); !errors.Is(err, test.change) {
				t.Errorf("%q: stop %s: got %v", test.access, name, err)
			}
			if err := as(core, me, "destroy "+name, func() error { return core.Destroy(ctx, name) }); !errors.Is(err, test.final) {
				t.Errorf("%q: destroy %s: got %v", test.access, name, err)
			}
			if err := as(core, me, "expire "+name, func() error { _, err := core.Expire(name, time.Hour); return err }); !errors.Is(err, test.final) {
				t.Errorf("%q: expire %s: got %v", test.access, name, err)
			}
		}
		if err := as(core, me, "stop other", func() error { return core.Stop(ctx, "other") }); !errors.Is(err, test.agent) {
			t.Errorf("%q: other agent: got %v", test.access, err)
		}
	}
}

func TestApproval(t *testing.T) {
	core, ctx := agentCore(t), context.Background()
	core.agentAccess = config.AccessAsk
	stop := func(agent, command string) error {
		return as(core, agent, command, func() error { return core.Stop(ctx, "person") })
	}
	destroy := func() error { return as(core, me, "destroy", func() error { return core.Destroy(ctx, "person") }) }
	pending := func() string {
		t.Helper()
		id := ""
		requests, err := core.Requests()
		for _, r := range requests {
			if r.State == state.Pending {
				id = r.ID
			}
		}
		if err != nil || id == "" {
			t.Fatalf("got %v, %v", requests, err)
		}
		return id
	}
	answer := func(id string, approve bool, lifetime time.Duration) error {
		return as(core, "person", "approve", func() error { _, err := core.Answer(id, approve, lifetime); return err })
	}
	check := func(what string, got, want error) {
		t.Helper()
		if !errors.Is(got, want) || (want == nil && got != nil) {
			t.Errorf("%s: got %v, want %v", what, got, want)
		}
	}

	check("first", stop(me, "a"), errkind.ErrApproval)
	check("again", stop(me, "a"), errkind.ErrApproval)
	if requests, _ := core.Requests(); len(requests) != 1 {
		t.Errorf("asked twice: %v", requests)
	}
	id := pending()
	check("own answer", as(core, me, "approve", func() error { _, err := core.Answer(id, true, 0); return err }), errkind.ErrDenied)
	check("approve", answer(id, true, 0), nil)
	check("another agent", stop("agent/other", "a"), errkind.ErrApproval)
	check("deny", answer(pending(), false, 0), nil)
	check("denied", stop("agent/other", "a"), errkind.ErrDenied)
	check("another command", stop(me, "b"), errkind.ErrApproval)
	check("approved", stop(me, "a"), nil)
	check("only once", stop(me, "a"), errkind.ErrApproval)

	check("approve for a time", answer(pending(), true, time.Hour), nil)
	check("any command", stop(me, "c"), nil)
	check("and again", stop(me, "c"), nil)
	check("but not destroy", destroy(), errkind.ErrApproval)
	requests, _ := core.Requests()
	last := requests[len(requests)-1]
	check("destroy for a time", answer(last.ID, true, time.Hour), errkind.ErrUsage)
	check("approve destroy", answer(last.ID, true, 0), nil)
	check("destroy", destroy(), nil)
	check("unknown", answer("nope", true, 0), errkind.ErrNotFound)
}

func TestApprovalsEnd(t *testing.T) {
	core := agentCore(t)
	past := time.Now().Add(-time.Minute)
	err := core.store.UpdateRequests(func([]state.Request) ([]state.Request, error) {
		return []state.Request{{ID: "old", Time: time.Now().Add(-25 * time.Hour), State: state.Approved}, {ID: "over", Time: time.Now(), State: state.Approved, Until: &past}}, nil
	})
	if requests, listErr := core.Requests(); err != nil || listErr != nil || len(requests) != 0 {
		t.Errorf("got %v, %v, %v", requests, err, listErr)
	}
}

func TestCommandLine(t *testing.T) {
	got := CommandLine([]string{"ssh", "vm1", "rm -rf /x; echo it's", "a\x1b[2Kb"})
	if want := `mbx ssh vm1 'rm -rf /x; echo it'\''s' "a\x1b[2Kb"`; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}
