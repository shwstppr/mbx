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
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/shapeblue/mbx/internal/errkind"
	"github.com/shapeblue/mbx/internal/infra"
	"github.com/shapeblue/mbx/internal/state"
)

// dockerRunner plays docker with one container. It has no libvirt.
type dockerRunner struct {
	name, state string
	commands    []string
	fail        string
}

func (r *dockerRunner) Output(ctx context.Context, name string, args ...string) (string, error) {
	line := strings.Join(append([]string{name}, args...), " ")
	if r.fail != "" && strings.Contains(line, r.fail) {
		return "", errors.New("failed: " + line)
	}
	switch {
	case strings.HasPrefix(line, "docker ps"):
		if r.name == "" {
			return "", nil
		}
		return r.name + " " + r.state + "\n", nil
	case strings.HasPrefix(line, "docker inspect"):
		if r.state != "running" {
			return "\n", nil
		}
		return "10.9.0.3\n", nil
	case strings.HasPrefix(line, "docker wait"):
		<-ctx.Done()
		return "", ctx.Err()
	}
	return "", errors.New("unexpected: " + line)
}

func (r *dockerRunner) Run(_ context.Context, command infra.Command) error {
	line := strings.Join(append([]string{command.Name}, command.Args...), " ")
	r.commands = append(r.commands, line)
	if r.fail != "" && strings.Contains(line, r.fail) {
		return errors.New("failed: " + line)
	}
	switch command.Args[0] {
	case "run":
		r.name, r.state = command.Args[3], "running"
	case "start":
		r.state = "running"
	case "stop":
		r.state = "exited"
	case "rm":
		r.name = ""
	}
	return nil
}

func TestSimulator(t *testing.T) {
	ctx := context.Background()
	core := newCore(t, nil, nil)
	runner := &dockerRunner{}
	core.runner, core.libvirt.Runner = runner, runner
	zones := &fakeZones{}
	core.newZoneMaker = func(url string) zoneMaker { zones.url = url; return zones }
	build := filepath.Join(core.BuildsDir(), "4.22")
	options := DeployOptions{Name: "a", Type: Simulator, HostTemplate: "mbxt-kvm-el8", Hosts: 1, Servers: 1, Repo: build, Zone: "basic"}

	if _, err := core.Deploy(ctx, options); !errors.Is(err, errkind.ErrNotFound) {
		t.Errorf("without a build: got %v", err)
	}
	for _, path := range []string{"client/target/cloud-client-ui-4.22.jar", "setup/dev/basic.cfg"} {
		path = filepath.Join(build, "simulator", path)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("{}"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if dir, err := core.FindBuild("4.22"); err != nil || dir != build {
		t.Errorf("found %q, %v", dir, err)
	}
	for zone, want := range map[string]error{"none": errkind.ErrNotFound, "../dev/basic": errkind.ErrUsage, "": errkind.ErrUsage} {
		wrong := options
		wrong.Zone = zone
		if _, err := core.Deploy(ctx, wrong); !errors.Is(err, want) {
			t.Errorf("zone %q: got %v", zone, err)
		}
	}
	plan, err := core.PlanDeploy(ctx, options)
	if err != nil || len(plan.VMs) != 1 || plan.VMs[0].Repo != filepath.Join(build, "simulator") {
		t.Errorf("got plan %+v, %v", plan, err)
	}
	if envs, _ := core.store.List(); len(envs) != 0 || len(runner.commands) != 0 {
		t.Fatalf("made something: %v, %v", envs, runner.commands)
	}

	env, err := core.Deploy(ctx, options)
	if err != nil {
		t.Fatal(err)
	}
	if env.Status != state.Deployed || runner.name != env.Name+"-sim1" || zones.url != "http://10.9.0.3:8096/client/api" {
		t.Errorf("got %+v, container %q, API %q", env, runner.name, zones.url)
	}
	if _, err := core.Upgrade(ctx, UpgradeOptions{Target: env.Name, Repo: "http://new"}); !errors.Is(err, errkind.ErrUsage) {
		t.Errorf("upgrade: got %v", err)
	}

	runner.fail = "deployDataCenter"
	if _, err := core.Launch(ctx, env.Name); err == nil {
		t.Error("expected an error")
	}
	runner.fail = ""
	server, err := core.Launch(ctx, env.Name)
	if err != nil || server.URL != "http://10.9.0.3:8080/client" {
		t.Errorf("got %+v, %v", server, err)
	}
	if _, err := core.Launch(ctx, env.Name); !errors.Is(err, errkind.ErrConflict) {
		t.Errorf("a second launch: got %v", err)
	}

	runner.commands = nil
	for _, do := range []func(context.Context, string) error{core.Stop, core.Start, core.Destroy} {
		if err := do(ctx, env.Name); err != nil {
			t.Error(err)
		}
	}
	want := []string{"docker stop " + env.Name + "-sim1", "docker start " + env.Name + "-sim1", "docker rm -f -v " + env.Name + "-sim1"}
	if !reflect.DeepEqual(runner.commands, want) {
		t.Errorf("got  %q\nwant %q", runner.commands, want)
	}
	if _, err := os.Stat(filepath.Join(build, "simulator", "PR_INFO")); err == nil {
		t.Error("changed the build")
	}
}

// ghRunner answers like gh, by the start of the path in its API.
type ghRunner map[string]string

func (r ghRunner) Output(_ context.Context, name string, args ...string) (string, error) {
	path := strings.TrimPrefix(args[1], "repos/a/b/")
	if args[1] == "-H" {
		var start, end int
		if _, err := fmt.Sscanf(args[2], "Range: bytes=%d-%d", &start, &end); err != nil {
			return "", err
		}
		return r["zip"][start : end+1], nil
	}
	for prefix, out := range r {
		if name == "gh" && strings.HasPrefix(path, prefix) {
			return out + "\n", nil
		}
	}
	return "", errors.New("failed: " + path)
}

func (r ghRunner) Run(ctx context.Context, command infra.Command) error {
	out, err := r.Output(ctx, command.Name, command.Args...)
	command.Output.Write([]byte(out))
	return err
}

func TestDownloadCIBuild(t *testing.T) {
	core := newCore(t, nil, nil)
	runner := ghRunner{"pulls/12": "abc", "commits/main": "def", "actions/workflows/ci.yml/runs?per_page=20&head_sha=abc": "77",
		"actions/workflows/ci.yml/runs?per_page=20&head_sha=def": ""}
	runner["zip"] = strings.Repeat("0123456789abcdef", 40<<20/16) + "end" // three parts
	runner["actions/runs/77/artifacts"] = fmt.Sprintf("9 %d sha256:%x", len(runner["zip"]), sha256.Sum256([]byte(runner["zip"])))
	core.runner = runner
	path := filepath.Join(t.TempDir(), "ci.zip")
	if err := core.downloadCIBuild(context.Background(), PackageOptions{Repo: "a/b", PR: "12"}, path); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(path); string(data) != runner["zip"] {
		t.Errorf("got %d other bytes", len(data))
	}
	runner["actions/runs/77/artifacts"] = fmt.Sprintf("9 %d sha256:%x", len(runner["zip"]), sha256.Sum256(nil))
	if err := core.downloadCIBuild(context.Background(), PackageOptions{Repo: "a/b", PR: "12"}, path); err == nil {
		t.Error("expected an error for a wrong checksum")
	}
	for _, options := range []PackageOptions{{Repo: "a/b", Ref: "main"}, {Repo: "a/b", PR: "12"}} {
		if options.PR != "" {
			runner["actions/runs/77/artifacts"] = "" // expired
		}
		if err := core.downloadCIBuild(context.Background(), options, path); !errors.Is(err, errkind.ErrNotFound) {
			t.Errorf("%+v: got %v", options, err)
		}
	}
	if _, err := core.Package(context.Background(), PackageOptions{Repo: "a/b", Ref: "main", Distro: "el8", CI: true}); !errors.Is(err, errkind.ErrUsage) {
		t.Errorf("packages from the CI: got %v", err)
	}
}
