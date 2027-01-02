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
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/shapeblue/mbx/internal/errkind"
	"github.com/shapeblue/mbx/internal/infra"
	"github.com/shapeblue/mbx/internal/state"
)

// noseRunner plays a simulator with tests, of which one crashes.
type noseRunner struct {
	dockerRunner
	ran []string
	// waited tells that it looked for a template before the tests
	waited bool
}

const xunit = `<?xml version="1.0" encoding="UTF-8"?><testsuite name="nosetests" tests="4" errors="1" failures="1" skip="1">
<testcase classname="a" name="test_01" time="1.5"></testcase>
<testcase classname="a" name="test_02" time="2"><failure type="x" message="no VM&#10;trace"><![CDATA[Traceback]]></failure></testcase>
<testcase classname="a" name="test_03" time="0"><skipped type="x" message="not here"></skipped></testcase>
<testcase classname="a" name="test_04" time="0"><error type="x"><![CDATA[boom
trace]]></error></testcase></testsuite>`

func (r *noseRunner) Run(ctx context.Context, command infra.Command) error {
	if command.Args[0] != "exec" || command.Stdin == nil {
		return r.dockerRunner.Run(ctx, command)
	}
	script, _ := io.ReadAll(command.Stdin)
	line := strings.Join(command.Args, " ")
	switch {
	case strings.Contains(string(script), "find ."):
		io.WriteString(command.Output, "component/test_c\nsmoke/test_a\nsmoke/test_crash\n")
	case strings.Contains(string(script), "registerUserKeys"):
		r.ran = append(r.ran, "keys")
	case strings.Contains(string(script), "listTemplates"):
		r.waited = len(r.ran) == 1
		return errors.New("no template") // only a warning
	case strings.Contains(string(script), "--with-xunit"):
		r.ran = append(r.ran, line)
	case strings.HasPrefix(string(script), "cat"):
		if strings.Contains(r.ran[len(r.ran)-1], "test_crash") {
			return errors.New("no file")
		}
		io.WriteString(command.Output, xunit)
	}
	return nil
}

func TestTest(t *testing.T) {
	ctx := context.Background()
	core := newCore(t, nil, nil)
	runner := &noseRunner{}
	runner.name, runner.state = "sim", "running"
	core.runner, core.libvirt.Runner = runner, runner
	env, err := core.store.Create(state.Env{Hypervisor: "simulator", Status: state.Deployed}, nil, func(env *state.Env, _ []state.Env) error {
		env.Name = "qa1-a-1-sim"
		env.VMs = []state.VM{{Name: "sim", Container: true, Roles: []state.Role{state.Management}}}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(core.store.Path(env.Name, "marvin.cfg"), []byte("# a comment\n{\"zones\": [{\"name\": \"zim1\"}]}"), 0o644); err != nil {
		t.Fatal(err)
	}
	options := TestOptions{Tests: []string{"test_a.py", "component/test_c"}, Tags: "advanced", Limit: time.Minute}
	if _, err := core.Test(ctx, env.Name, options); !errors.Is(err, errkind.ErrConflict) {
		t.Errorf("without a zone: got %v", err)
	}
	env.Status = state.Launched
	if err := core.store.Save(env); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		options TestOptions
		want    error
	}{
		{TestOptions{Tags: "x"}, errkind.ErrUsage},
		{TestOptions{Tags: "x", All: true, Tests: []string{"test_a"}}, errkind.ErrUsage},
		{TestOptions{Tags: "x y", All: true}, errkind.ErrUsage},
		{TestOptions{Tags: "x", Tests: []string{"../test_a"}}, errkind.ErrUsage},
		{TestOptions{Tags: "x", Tests: []string{"test_b"}}, errkind.ErrNotFound},
	} {
		if _, err := core.Test(ctx, env.Name, test.options); !errors.Is(err, test.want) {
			t.Errorf("%+v: got %v", test.options, err)
		}
	}
	if len(runner.ran) != 0 {
		t.Fatalf("ran %q", runner.ran)
	}

	report, err := core.Test(ctx, env.Name, options)
	if err != nil || report.Passed != 2 || report.Failed != 4 || report.Skipped != 2 || len(report.Tests) != 8 {
		t.Fatalf("got %+v, %v", report, err)
	}
	if runner.ran[0] != "keys" {
		t.Error("the keys must be made first")
	}
	if !runner.waited {
		t.Error("must wait for a template before the tests")
	}
	if got := report.Tests[1]; got.File != "smoke/test_a" || got.Name != "test_02" || got.Message != "no VM" || got.Seconds != 2 {
		t.Errorf("got %+v", got)
	}
	if got := report.Tests[3].Message; got != "boom" {
		t.Errorf("got message %q", got)
	}
	for _, want := range []string{"TAGS=advanced,required_hardware=false", "ZONE=zim1", "HYPERVISOR=simulator", "FILE=smoke/test_a", "LIMIT=60"} {
		if !strings.Contains(runner.ran[1], want) {
			t.Errorf("no %s in %s", want, runner.ran[1])
		}
	}
	var saved TestReport
	data, err := os.ReadFile(filepath.Join(report.Dir, "results.json"))
	if err != nil || json.Unmarshal(data, &saved) != nil || len(saved.Tests) != 8 {
		t.Errorf("saved %s, %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(report.Dir, "component.test_c.xml")); err != nil {
		t.Error(err)
	}

	// What crashes is a failure, not a success without tests
	report, err = core.Test(ctx, env.Name, TestOptions{All: true, Tags: "advanced", Limit: time.Minute})
	if err != nil || report.Failed != 3 || len(report.Tests) != 5 || !strings.Contains(report.Tests[4].Message, "did not finish") {
		t.Errorf("got %+v, %v", report, err)
	}
}
