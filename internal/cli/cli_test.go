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
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

func run(t *testing.T, args ...string) (code int, stdout, stderr string, legacy []string) {
	t.Helper()
	t.Setenv("MBX_ROOT", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	old := execLegacy
	defer func() { execLegacy = old }()
	execLegacy = func(_ string, args []string) error { legacy = args; return nil }

	var out, errOut bytes.Buffer
	code = Run(context.Background(), args, &out, &errOut)
	return code, out.String(), errOut.String(), legacy
}

func TestHelp(t *testing.T) {
	for _, args := range [][]string{nil, {"help"}, {"-h"}, {"--help"}} {
		if code, out, _, _ := run(t, args...); code != exitOK || out != usage {
			t.Errorf("%v: got code %d, output %q", args, code, out)
		}
	}
}

// installation makes an mbx root with a fake mbx-legacy.
func installation(t *testing.T, script string) {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "mbx-legacy"), []byte("#!/bin/bash\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MBX_ROOT", root)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
}

// call runs mbx and decodes its JSON output.
func call(t *testing.T, args ...string) (code int, result map[string]any, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code = Run(context.Background(), append([]string{"--json"}, args...), &out, &errOut)
	if err := json.Unmarshal(out.Bytes(), &result); err != nil {
		t.Fatalf("%v: stdout is not one JSON document: %v: %q", args, err, out.String())
	}
	return code, result, errOut.String()
}

func TestJSONErrors(t *testing.T) {
	installation(t, "echo progress; exit 9")
	for _, test := range []struct {
		args []string
		code int
		kind string
	}{
		{[]string{"nonsense"}, exitUsage, "usage"},
		{[]string{"list", "extra"}, exitUsage, "usage"},
		{[]string{"ssh", "vm"}, exitUsage, "usage"},
		{[]string{"ssh", "vm", "--background"}, exitUsage, "usage"},
		{[]string{"job", "status"}, exitUsage, "usage"},
		{[]string{"job", "nonsense", "x"}, exitUsage, "usage"},
		{[]string{"job", "status", "x"}, exitNotFound, "not_found"},
		{[]string{"deploy"}, exitError, "failed"},
	} {
		code, result, _ := call(t, test.args...)
		failure, _ := result["error"].(map[string]any)
		if code != test.code || failure["kind"] != test.kind || failure["message"] == "" {
			t.Errorf("%v: got code %d, %v", test.args, code, result)
		}
	}
}

func TestLegacyJSONKeepsStdoutClean(t *testing.T) {
	installation(t, `echo "progress $*"`)
	code, result, stderr := call(t, "deploy", "env", "--json")
	if code != exitOK || result["result"] != "ok" || stderr != "progress deploy env\n" {
		t.Errorf("got code %d, %v, stderr %q", code, result, stderr)
	}
}

func TestBackgroundJob(t *testing.T) {
	installation(t, `echo "log $*"; [[ "$2" != bad ]]`)
	// The supervisor is this test program, see TestMain
	t.Setenv("TEST_AS_MBX", "1")
	for name, want := range map[string]struct {
		code  int
		state string
	}{"good": {exitOK, "succeeded"}, "bad": {exitError, "failed"}} {
		code, job, _ := call(t, "deploy", name, "--background")
		id, _ := job["id"].(string)
		if code != exitOK || id == "" {
			t.Fatalf("got code %d, %v", code, job)
		}
		if code, _, _ := call(t, "job", "wait", id); code != want.code {
			t.Errorf("%s: wait got code %d", name, code)
		}
		if _, job, _ = call(t, "job", "status", id); job["state"] != want.state {
			t.Errorf("%s: got %v", name, job)
		}
		var log bytes.Buffer
		if Run(context.Background(), []string{"job", "logs", id}, &log, &log); !strings.HasPrefix(log.String(), "log deploy "+name+"\n") {
			t.Errorf("%s: got log %q", name, log.String())
		}
	}
}

func TestMain(m *testing.M) {
	if os.Getenv("TEST_AS_MBX") != "" {
		os.Exit(Run(context.Background(), os.Args[1:], os.Stdout, os.Stderr))
	}
	os.Exit(m.Run())
}

func TestGlobalOptions(t *testing.T) {
	rest, asJSON, background := globalOptions([]string{"deploy", "--json", "a", "--", "--background"})
	if want := []string{"deploy", "a", "--", "--background"}; !reflect.DeepEqual(rest, want) || !asJSON || background {
		t.Errorf("got %v, %v, %v", rest, asJSON, background)
	}
}

func TestUnknownCommand(t *testing.T) {
	code, out, errOut, legacy := run(t, "nonsense")
	if code != exitUsage || out != "" || !strings.Contains(errOut, `"nonsense"`) || legacy != nil {
		t.Errorf("got code %d, stdout %q, stderr %q, legacy %v", code, out, errOut, legacy)
	}
}

func TestLegacyCommandsKeepTheirArguments(t *testing.T) {
	args := []string{"deploy", "my env", "--hostcount=1", ""}
	if code, _, _, legacy := run(t, args...); code != exitOK || !reflect.DeepEqual(legacy, args) {
		t.Errorf("got code %d, legacy %q", code, legacy)
	}
}

// Every command of mbx-legacy must be either ported or passed on to it, and in the help.
func TestNoCommandIsLost(t *testing.T) {
	script, err := os.ReadFile(filepath.Join("..", "..", "mbx-legacy"))
	if err != nil {
		t.Fatal(err)
	}
	cases := string(script)[strings.LastIndex(string(script), `case "$1" in`):]
	found := regexp.MustCompile(`(?m)^ +([a-z]+)\)`).FindAllStringSubmatch(cases, -1)
	if len(found) < 10 {
		t.Fatalf("found only %d commands in mbx-legacy", len(found))
	}
	for _, match := range found {
		command := match[1]
		if !strings.Contains(usage, "\n  "+command+" ") {
			t.Errorf("%s is not in the help", command)
		}
		if command == "help" || command == "list" /* ported */ {
			continue
		}
		if _, _, _, legacy := run(t, command); !reflect.DeepEqual(legacy, []string{command}) {
			t.Errorf("%s is not passed on to mbx-legacy", command)
		}
	}
}
