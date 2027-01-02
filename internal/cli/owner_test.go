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

package cli

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAgentsAndTheMachine(t *testing.T) {
	installation(t, "echo must not run")
	t.Setenv("MBX_AGENT", "claude")
	for _, args := range []string{"network set 172.31.0.0/16", "init", "init --all", "agentscp x", "deploy a --expires never", "deploy a --expires 2d", "dev a mbxt-vmware8"} {
		code, result, _ := call(t, strings.Fields(args)...)
		failure, _ := result["error"].(map[string]any)
		// Without a template deploy fails too, but later
		if code != exitDenied || failure["kind"] != "denied" {
			if !strings.HasPrefix(args, "deploy") || code == exitOK {
				t.Errorf("%s: got code %d, %v", args, code, result)
			}
		}
	}
	t.Setenv("MBX_AGENT", "no good")
	if code, _, _ := call(t, "list"); code != exitUsage {
		t.Errorf("got code %d", code)
	}
}

func TestJobsOfOthers(t *testing.T) {
	installation(t, "sleep 30")
	t.Setenv("TEST_AS_MBX", "1")
	_, job, _ := call(t, "agentscp", "x", "--background")
	id := fmt.Sprint(job["id"])
	t.Setenv("MBX_AGENT", "claude")
	if code, result, _ := call(t, "job", "cancel", id); code != exitDenied {
		t.Errorf("got code %d, %v", code, result)
	}
	t.Setenv("MBX_AGENT", "")
	if code, result, _ := call(t, "job", "cancel", id); code != exitOK {
		t.Errorf("got code %d, %v", code, result)
	}
}

func TestHistory(t *testing.T) {
	installation(t, "")
	call(t, "list")
	call(t, "destroy", "--dry-run", "nope")
	call(t, "package", "--github-token", "secret", "--distro", "el6")
	t.Setenv("MBX_AGENT", "claude")
	call(t, "destroy", "nope")
	_, result, _ := call(t, "history")
	actions, _ := result["actions"].([]any)
	if text := fmt.Sprint(actions); len(actions) != 2 || strings.Contains(text, "secret") {
		t.Fatalf("got %v", text)
	}
	last := actions[1].(map[string]any)
	if last["owner"] != "agent/claude" || last["exit_code"] != float64(exitNotFound) || last["env"] != "nope" {
		t.Errorf("got %v", last)
	}
	for args, want := range map[string]int{"--owner agent/claude": 1, "--env nope": 1, "--env other": 0, "--last 1": 1, "--last 0": 2} {
		_, result, _ := call(t, append([]string{"history"}, strings.Fields(args)...)...)
		if actions, _ := result["actions"].([]any); len(actions) != want {
			t.Errorf("%s: got %v", args, actions)
		}
	}
}

func TestChanges(t *testing.T) {
	for args, want := range map[string]bool{
		"list": false, "deploy a": true, "deploy a --dry-run": false, "ip list": false, "ip release a": true, "network": false,
		"network set x": true, "network set x --dry-run": false, "job list": false, "job cancel x": true, "init --check": false,
		"ssh vm ls --help": true, "help": false, "test --help": false, "history": false,
	} {
		if got := changes(strings.Fields(args)); got != want {
			t.Errorf("%s: got %v", args, got)
		}
	}
}

func TestApprove(t *testing.T) {
	installation(t, "")
	old := onTerminal
	defer func() { onTerminal = old }()
	onTerminal = func() bool { return false }
	if code, _, _ := call(t, "approve", "x"); code != exitDenied {
		t.Errorf("without a terminal: got code %d", code)
	}
	onTerminal = func() bool { return true }
	for args, want := range map[string]int{"approve": exitOK, "approve x": exitNotFound, "approve x --for never": exitUsage,
		"approve --deny": exitUsage, "approve x --deny --for 1h": exitUsage} {
		if code, result, _ := call(t, strings.Fields(args)...); code != want {
			t.Errorf("%s: got code %d, %v", args, code, result)
		}
	}
	t.Setenv("MBX_AGENT", "claude")
	if code, _, _ := call(t, "approve", "x"); code != exitDenied {
		t.Errorf("agent: got code %d", code)
	}
}

func TestRunOptions(t *testing.T) {
	installation(t, "")
	for args, want := range map[string]int{
		"run": exitUsage, "run test_a": exitUsage, "run --tag main": exitUsage, "run --tag main --pr 1 test_a": exitUsage,
		"run --tag main --all test_a": exitUsage, "run --build 4.22 --all --dry-run": exitNotFound, "run --tag main --ci --all": exitUsage,
		"run --tag main --type simulator --hostcount 2 --all": exitUsage, "run --tag main --all --timeout 0s": exitUsage,
		"run --reports": exitOK, "run --reports --all": exitUsage, "run --help": exitOK,
	} {
		var out, errOut bytes.Buffer
		if code := Run(context.Background(), strings.Fields(args), &out, &errOut); code != want {
			t.Errorf("%s: got code %d, %s", args, code, errOut.String())
		}
	}
	_, plan, _ := call(t, "run", "--pr", "12", "--type", "simulator", "--all", "--dry-run", "--keep")
	if fmt.Sprint(plan["builds"]) != "[simulator]" || plan["keep"] != true || plan["memory_gb"] != 4.0 {
		t.Errorf("got %v", plan)
	}
}

func TestExtensionCommands(t *testing.T) {
	installation(t, "")
	dir := filepath.Join(os.Getenv("MBX_ROOT"), "extensions")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	example, err := os.ReadFile("../../examples/extensions/example-nfs")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "example-nfs"), example, 0o755); err != nil {
		t.Fatal(err)
	}
	for args, want := range map[string]int{
		"ext": exitOK, "ext nonsense": exitUsage, "example-nfs": exitOK, "example-nfs create --help": exitOK, "example-nfs nonsense": exitUsage,
		"example-nfs connect": exitUsage, "example-nfs connect 1.2.3.4": exitUsage, "example-nfs create extra": exitUsage,
		"example-nfs create --other x": exitUsage, "example-nfs remove": exitNotFound, "example-other create": exitUsage,
	} {
		var out, errOut bytes.Buffer
		if code := Run(context.Background(), strings.Fields(args), &out, &errOut); code != want {
			t.Errorf("%s: got code %d, %s", args, code, errOut.String())
		}
	}
	_, listing, _ := call(t, "ext", "list")
	if got := fmt.Sprint(listing["extensions"]); !strings.Contains(got, "example-nfs") || fmt.Sprint(listing["servers"]) != "[]" {
		t.Errorf("got %v", listing)
	}
	_, history, _ := call(t, "history")
	if got := fmt.Sprint(history); !strings.Contains(got, "remove") || strings.Contains(got, "nonsense") {
		t.Errorf("history: %s", got)
	}
}
