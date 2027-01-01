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
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/shapeblue/mbx/internal/guest"
	"github.com/shapeblue/mbx/internal/infra"
)

// isolate keeps a test away from the VMs, storage and config of this machine.
func isolate(t *testing.T, root string) {
	t.Helper()
	config := filepath.Join(t.TempDir(), "config.toml")
	content := fmt.Sprintf("libvirt_uri = \"test:///default\"\nnfs_dir = %q\n", t.TempDir())
	if err := os.WriteFile(config, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MBX_ROOT", root)
	t.Setenv("MBX_CONFIG", config)
}

func run(t *testing.T, args ...string) (code int, stdout, stderr string, legacy []string) {
	t.Helper()
	installation(t, "")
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
	isolate(t, root)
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
		{[]string{"--background", "ssh", "vm"}, exitUsage, "usage"},
		{[]string{"start"}, exitUsage, "usage"},
		{[]string{"destroy", "nope"}, exitNotFound, "not_found"},
		{[]string{"package", "extra"}, exitUsage, "usage"},
		{[]string{"package", "--distro", "el6"}, exitUsage, "usage"},
		{[]string{"package", "--tag", "../x"}, exitUsage, "usage"},
		{[]string{"job", "status"}, exitUsage, "usage"},
		{[]string{"job", "nonsense", "x"}, exitUsage, "usage"},
		{[]string{"job", "status", "x"}, exitNotFound, "not_found"},
		{[]string{"agentscp"}, exitError, "failed"},
		{[]string{"upgrade"}, exitUsage, "usage"},
		{[]string{"upgrade", "a"}, exitUsage, "usage"},
		{[]string{"upgrade", "a", "--build", "nope"}, exitNotFound, "not_found"},
		{[]string{"upgrade", "a", "--build", "../x"}, exitUsage, "usage"},
		{[]string{"upgrade", "a", "http://x", "--build=4.22"}, exitUsage, "usage"},
		{[]string{"deploy", "a", "--build", "nope"}, exitNotFound, "not_found"},
		{[]string{"upgrade", "a", "http://x", "--rollback"}, exitUsage, "usage"},
		{[]string{"upgrade", "a", "http://x", "--skip-hosts", "--hosts=1.2.3.4"}, exitUsage, "usage"},
		{[]string{"deploy", "a", "--hostcount=3"}, exitUsage, "usage"},
		{[]string{"deploy", "a", "b", "c", "d", "e"}, exitUsage, "usage"},
		{[]string{"dev", "a", "--nope"}, exitUsage, "usage"},
	} {
		code, result, _ := call(t, test.args...)
		failure, _ := result["error"].(map[string]any)
		if code != test.code || failure["kind"] != test.kind || failure["message"] == "" {
			t.Errorf("%v: got code %d, %v", test.args, code, result)
		}
	}
}

func TestErrorDetails(t *testing.T) {
	installation(t, "")
	_, result, _ := call(t, "destroy", "nope")
	failure, _ := result["error"].(map[string]any)
	if result["format"] != 1.0 || !strings.Contains(fmt.Sprint(failure["fix"]), "mbx list") || failure["step"] != nil {
		t.Errorf("got %v", result)
	}
	if _, _, errOut, _ := run(t, "destroy", "nope"); !strings.Contains(errOut, "To fix it: see the environments") {
		t.Errorf("got %q", errOut)
	}
}

func TestLegacyJSONKeepsStdoutClean(t *testing.T) {
	installation(t, `echo "progress $*"`)
	code, result, stderr := call(t, "agentscp", "env", "--json")
	if code != exitOK || result["result"] != "ok" || stderr != "progress agentscp env\n" {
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
		code, job, _ := call(t, "agentscp", name, "--background")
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
		if Run(context.Background(), []string{"job", "logs", id}, &log, &log); !strings.HasPrefix(log.String(), "log agentscp "+name+"\n") {
			t.Errorf("%s: got log %q", name, log.String())
		}
	}
}

func TestJobWaitTimeout(t *testing.T) {
	installation(t, "sleep 30")
	t.Setenv("TEST_AS_MBX", "1")
	_, job, _ := call(t, "agentscp", "x", "--background")
	id, _ := job["id"].(string)
	if code, result, _ := call(t, "job", "wait", id, "--timeout", "100ms"); code != exitConflict || !strings.Contains(fmt.Sprint(result), "still running") {
		t.Errorf("got code %d, %v", code, result)
	}
	if code, job, _ := call(t, "job", "cancel", id); code != exitOK || job["state"] != "cancelled" {
		t.Errorf("got code %d, %v", code, job)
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

func TestSSH(t *testing.T) {
	old := execProgram
	defer func() { execProgram = old }()
	var got infra.Command
	execProgram = func(command infra.Command) error { got = command; return nil }
	if code, _, errOut, _ := run(t, "ssh", "vm1", "ls", "--json"); code != exitOK {
		t.Fatalf("got code %d, %s", code, errOut)
	}
	if line := strings.Join(got.Args, " "); !strings.HasSuffix(line, " root@vm1 ls --json") || strings.Contains(line, "P@ss") {
		t.Errorf("got %q", line)
	}
}

func TestPackageOptions(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "")
	t.Setenv("MBX_MAVEN_CACHE_DIR", "")
	o, err := packageOptions([]string{"--tag", "123", "--flags", "-DskipTests,-T4", "--cache-ttl=1"}, "/nfs")
	if err != nil || o.PR != "123" || o.MavenFlags != "-DskipTests -T4" || o.CacheTTL != time.Hour ||
		o.OutputDir != "/nfs/builds" || o.CacheDir != "/nfs/maven-cache" {
		t.Errorf("got %+v, %v", o, err)
	}
	if o, err = packageOptions([]string{"--no-cache", "--tag", "4.22"}, "/nfs"); err != nil || o.CacheDir != "" || o.PR != "" {
		t.Errorf("got %+v, %v", o, err)
	}
}

func TestOtherHypervisorsUseLegacy(t *testing.T) {
	for _, test := range []struct{ args, want string }{
		{"deploy a mbxt-kvm-el8 mbxt-vmware8 http://r --hostcount=1", "deploy a mbxt-kvm-el8 mbxt-vmware8 http://r --hostcount=1"},
		{"deploy --hostcount 1 a --host-template mbxt-xcpng83", "deploy a mbxt-kvm-el8 mbxt-xcpng83 " + guest.EL.Repo + " --hostcount=1"},
		{"dev a mbxt-vmware8", "dev a mbxt-vmware8"},
	} {
		if code, _, errOut, legacy := run(t, strings.Fields(test.args)...); code != exitOK || strings.Join(legacy, " ") != test.want {
			t.Errorf("%s: got code %d, %q, %s", test.args, code, legacy, errOut)
		}
	}
}

func TestUnknownCommand(t *testing.T) {
	code, out, errOut, legacy := run(t, "nonsense")
	if code != exitUsage || out != "" || !strings.Contains(errOut, `"nonsense"`) || legacy != nil {
		t.Errorf("got code %d, stdout %q, stderr %q, legacy %v", code, out, errOut, legacy)
	}
}

func TestLegacyCommandsKeepTheirArguments(t *testing.T) {
	args := []string{"agentscp", "my env", "--x=1", ""}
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
		if command == "help" || commands[command] != nil {
			continue
		}
		if _, _, _, legacy := run(t, command); !reflect.DeepEqual(legacy, []string{command}) {
			t.Errorf("%s is not passed on to mbx-legacy", command)
		}
	}
}

func TestInit(t *testing.T) {
	installation(t, `echo "legacy $*"`)
	code, result, stderr := call(t, "init", "--all")
	if code != exitOK || result["result"] != "ok" || !strings.Contains(stderr, "legacy init") {
		t.Errorf("got code %d, %v, stderr %q", code, result, stderr)
	}
	installation(t, "exit 3")
	if code, result, _ := call(t, "init", "--all"); code == exitOK || result["error"] == nil {
		t.Errorf("after a failure: got code %d, %v", code, result)
	}
}

func TestWithoutLegacy(t *testing.T) {
	isolate(t, t.TempDir())
	for _, args := range [][]string{{"agentscp", "1.2.3.4"}, {"init", "--all"}} {
		code, result, _ := call(t, args...)
		if code != exitUsage || !strings.Contains(fmt.Sprint(result), "git checkout") {
			t.Errorf("%v: got code %d, %v", args, code, result)
		}
	}
}

func TestInitOptions(t *testing.T) {
	for _, args := range [][]string{{"--check", "--all"}, {"--check", "mbxt-kvm-el8"}, {"mbxt-vmware8"}, {"--nope"}} {
		if code, _, errOut, _ := run(t, append([]string{"init"}, args...)...); code != exitUsage {
			t.Errorf("%v: got code %d, %s", args, code, errOut)
		}
	}
	installation(t, "")
	code, result, _ := call(t, "init", "--check")
	if _, ok := result["ready"].(bool); code != exitOK || !ok || result["checks"] == nil {
		t.Errorf("got code %d, %v", code, result)
	}
}
