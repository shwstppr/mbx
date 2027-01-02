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

package ext

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shapeblue/mbx/internal/errkind"
)

func program(t *testing.T, dir, name, script string, mode os.FileMode) Extension {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("#!/bin/bash\n"+script), mode); err != nil {
		t.Fatal(err)
	}
	return Extension{name, path}
}

func TestFind(t *testing.T) {
	first, second := t.TempDir(), t.TempDir()
	program(t, first, "ceph", "", 0o755)
	program(t, first, "README", "", 0o644)
	program(t, first, "Bad_Name", "", 0o755)
	program(t, second, "ceph", "", 0o755)
	program(t, second, "a-nfs", "", 0o755)
	if err := os.Mkdir(filepath.Join(second, "dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	got := fmt.Sprint(Find(first, "/nowhere", second))
	if want := fmt.Sprintf("[{a-nfs %s/a-nfs} {ceph %s/ceph}]", second, first); got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

func TestAsk(t *testing.T) {
	dir, ctx := t.TempDir(), context.Background()
	progress := new(bytes.Buffer)
	e := program(t, dir, "good", `read -r request; echo "working" >&2; echo "{\"data\": $request}"`, 0o755)
	answer, err := e.Ask(ctx, progress, Request{Action: ActionEnv, Env: &Env{Name: "x"}})
	if err != nil || progress.String() != "working\n" || !strings.Contains(string(answer.Data), `"name":"x"`) {
		t.Errorf("got %s, %v, %q", answer.Data, err, progress)
	}
	for name, script := range map[string]string{
		"no JSON":   "echo hello",
		"no answer": "exit 1",
		"its error": `echo '{"error": "broken", "fix": "repair it"}'; exit 1`,
		"error 0":   `echo '{"error": "broken", "fix": "repair it"}'`,
	} {
		_, err := program(t, dir, "bad", script, 0o755).Ask(ctx, io.Discard, Request{Action: ActionEnv})
		if err == nil {
			t.Errorf("%s: expected an error", name)
		}
		if _, fix := errkind.Details(err); strings.Contains(name, "error") && fix != "repair it" {
			t.Errorf("%s: got %v, %q", name, err, fix)
		}
	}
	for _, script := range []string{`echo '{"format": 2}'`, `echo '{"format": 1, "host_disk": true}'`} {
		if _, err := program(t, dir, "bad", script, 0o755).Info(ctx); err == nil {
			t.Errorf("%s: expected an error", script)
		}
	}
}

type handler struct{}

func (handler) Info() Info { return Info{Description: "x", Guests: []string{"el8"}} }

func (handler) Answer(_ context.Context, request Request) (Answer, error) {
	if request.Action == ActionCheck {
		return Answer{}, errkind.WithFix(errors.New("down"), "start it")
	}
	return Answer{Script: request.Env.Name}, nil
}

func TestServe(t *testing.T) {
	for _, test := range []struct {
		request, want string
		code          int
	}{
		{`{"format": 1, "action": "info"}`, `"format":1,"description":"x"`, 0},
		{`{"format": 1, "action": "env", "env": {"name": "e"}}`, `{"script":"e"}`, 0},
		{`{"format": 1, "action": "check"}`, `{"error":"down","fix":"start it"}`, 1},
		{`{"format": 9, "action": "info"}`, `"error"`, 1},
		{`nonsense`, `"error"`, 1},
	} {
		out := new(bytes.Buffer)
		if code := serve(context.Background(), handler{}, strings.NewReader(test.request), out); code != test.code || !strings.Contains(out.String(), test.want) {
			t.Errorf("%s: got code %d, %s", test.request, code, out)
		}
	}
}

func TestMerge(t *testing.T) {
	got, err := Merge(json.RawMessage(`{"a": 1, "b": 1}`), json.RawMessage("{\"b\": 2}\n"))
	if err != nil || string(got) != `{"a":1,"b":2}` {
		t.Errorf("got %s, %v", got, err)
	}
	if got, err := Merge(nil, nil); err != nil || string(got) != "{}" {
		t.Errorf("got %s, %v", got, err)
	}
	if _, err := Merge(nil, json.RawMessage("[1]")); err == nil {
		t.Error("expected an error")
	}
}
