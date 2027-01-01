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
		if command == "help" || command == "list" {
			continue
		}
		if _, _, _, legacy := run(t, command); !reflect.DeepEqual(legacy, []string{command}) {
			t.Errorf("%s is not passed on to mbx-legacy", command)
		}
	}
}
