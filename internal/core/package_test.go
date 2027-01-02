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

	"github.com/shapeblue/mbx/internal/errkind"
	"github.com/shapeblue/mbx/internal/infra"
)

// buildRunner plays a container that makes one package.
type buildRunner struct {
	work, staging string
	fail          bool
	commands      []string
}

func (r *buildRunner) Output(context.Context, string, ...string) (string, error) {
	return "10.9.0.2\n", nil
}

func (r *buildRunner) Run(_ context.Context, command infra.Command) error {
	line := strings.Join(command.Args, " ")
	r.commands = append(r.commands, line)
	if strings.HasPrefix(line, "run -d") {
		r.work, _, _ = strings.Cut(command.Args[3], ":")
		r.staging, _, _ = strings.Cut(command.Args[5], ":")
	}
	if strings.HasSuffix(line, "/jenkins/build.sh") {
		if r.fail {
			return errors.New("the build failed")
		}
		for path, content := range map[string]string{
			filepath.Join(r.staging, "build-info"):          "abc123\n4.22.1.0-SNAPSHOT\n2027.4.22.gabc\n",
			filepath.Join(r.staging, "cloudstack.rpm"):      "",
			filepath.Join(r.staging, "repodata/repomd.xml"): "",
		} {
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
				return err
			}
		}
	}
	// What removes the files of the container
	if strings.HasSuffix(line, "-mindepth 1 -delete") {
		dir, _, _ := strings.Cut(command.Args[3], ":")
		entries, _ := os.ReadDir(dir)
		for _, entry := range entries {
			os.RemoveAll(filepath.Join(dir, entry.Name()))
		}
	}
	return nil
}

func TestPackage(t *testing.T) {
	core := newCore(t, nil, nil)
	core.progress = io.Discard
	runner := &buildRunner{}
	core.runner = runner
	for _, test := range []struct{ ref, pr, name, dir string }{{"4.22", "", "4.22", "4.22"}, {"12", "12", "12", "pr/12"}} {
		if _, err := core.FindBuild(test.name); !errors.Is(err, errkind.ErrNotFound) {
			t.Errorf("before the build: got %v", err)
		}
		options := PackageOptions{Repo: "a/b", Ref: test.ref, PR: test.pr, Distro: "el8", OutputDir: core.BuildsDir(), GitHubToken: "secret"}
		build, err := core.Package(context.Background(), options)
		if err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(core.nfsDir, "builds", test.dir)
		if build.Dir != filepath.Join(dir, "el8") || build.Commit != "abc123" || build.Version != "4.22.1.0-SNAPSHOT" || build.PR != test.pr {
			t.Errorf("got %+v", build)
		}
		if found, err := core.FindBuild(test.name); err != nil || found != dir {
			t.Errorf("found %q, %v", found, err)
		}

		// A failed build changes nothing
		runner.fail = true
		if _, err := core.Package(context.Background(), options); err == nil {
			t.Error("expected an error")
		}
		runner.fail = false
		var saved Build
		data, err := os.ReadFile(filepath.Join(build.Dir, buildFile))
		if err != nil || json.Unmarshal(data, &saved) != nil || saved.Commit != "abc123" || saved.Dir != "" {
			t.Errorf("saved %s, %v", data, err)
		}
		if _, err := os.Stat(filepath.Join(build.Dir, "build-info")); err == nil {
			t.Error("build-info was published")
		}
		if entries, _ := os.ReadDir(filepath.Dir(build.Dir)); len(entries) != 1 {
			t.Errorf("left files behind: %v", entries)
		}
		if _, err := os.Stat(runner.work); !errors.Is(err, os.ErrNotExist) {
			t.Error("the work directory was kept")
		}
	}
	if all := strings.Join(runner.commands, "\n"); strings.Contains(all, "secret") {
		t.Error("the token is in a command line")
	}
}

func TestBuilds(t *testing.T) {
	core := newCore(t, nil, nil)
	if builds, err := core.Builds(); err != nil || len(builds) != 0 {
		t.Errorf("without any: got %v, %v", builds, err)
	}
	for dir, built := range map[string]string{"4.22/el8": "2027-01-01", "pr/12/debian": "2027-01-02", "x.building-1": "2027-01-03"} {
		dir = filepath.Join(core.BuildsDir(), dir)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "build.json"), []byte(`{"built": "`+built+`T00:00:00Z"}`), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	builds, err := core.Builds()
	if err != nil || len(builds) != 2 || filepath.Base(builds[0].Dir) != "debian" || filepath.Base(builds[1].Dir) != "el8" {
		t.Errorf("got %+v, %v", builds, err)
	}
}
