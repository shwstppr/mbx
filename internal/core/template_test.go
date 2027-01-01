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
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// templateRunner plays libvirt with one VM, that shuts down after the script.
type templateRunner struct {
	*deployRunner
	vm       string
	up       bool
	xml      []string
	programs []string
}

func (r *templateRunner) Output(ctx context.Context, name string, args ...string) (string, error) {
	command := strings.Join(args, " ")
	r.programs = append(r.programs, name)
	switch {
	case strings.HasSuffix(command, "list --name --all"):
		return r.vm + "\n", nil
	case strings.HasSuffix(command, "list --name --state-running"):
		// It is off once it has run the script
		if r.up && r.scripts["10.5.0.7d"] != "" && !strings.Contains(r.scripts["10.5.0.7d"], "The template is ready") {
			return r.vm + "\n", nil
		}
		return "\n", nil
	case name == "qemu-img" && args[0] == "convert", name == "xorriso":
		file := args[len(args)-1]
		if name == "xorriso" {
			file = args[len(args)-2]
		}
		return "", os.WriteFile(file, nil, 0o644)
	case strings.Contains(command, " define "):
		data, err := os.ReadFile(args[len(args)-1])
		r.xml = append(r.xml, string(data))
		if len(r.xml) == 1 {
			r.vm = UbuntuTemplate + "-build"
		}
		return "", err
	case strings.Contains(command, " start "):
		r.up = true
		return "", nil
	case strings.Contains(command, " undefine "):
		r.vm = ""
		return "", nil
	}
	return r.deployRunner.Output(ctx, name, args...)
}

func TestBuildTemplate(t *testing.T) {
	for _, fail := range []string{"", "apt-get"} {
		core, deploy := deployCore(t)
		deploy.fail = fail
		runner := &templateRunner{deployRunner: deploy}
		core.runner, core.libvirt.Runner = runner, runner
		core.templatesDir, core.pollInterval = t.TempDir(), time.Millisecond
		err := core.initTemplate(context.Background(), UbuntuTemplate, "", "/my.img")
		if (err != nil) != (fail != "") {
			t.Errorf("failing %q: got %v", fail, err)
		}
		if runner.vm != "" {
			t.Error("the VM of the build was kept")
		}
		disk := filepath.Join(core.templatesDir, "kvm-ubuntu24.qcow2")
		files, _ := os.ReadDir(core.templatesDir)
		if fail != "" {
			if len(files) != 0 || len(runner.xml) != 1 {
				t.Errorf("after a failure: %v, %d definitions", files, len(runner.xml))
			}
			continue
		}
		if len(files) != 1 || files[0].Name() != filepath.Base(disk) {
			t.Errorf("got files %v", files)
		}
		if len(runner.xml) != 2 {
			t.Fatalf("got %d definitions", len(runner.xml))
		}
		if first, last := runner.xml[0], runner.xml[1]; !strings.Contains(first, "-build.iso") || !strings.Contains(first, "<name>"+UbuntuTemplate+"-build<") ||
			strings.Contains(last, "-build") || !strings.Contains(last, "<name>"+UbuntuTemplate+"<") || !strings.Contains(last, "'"+disk+"'") {
			t.Errorf("got definitions:\n%s\n%s", first, last)
		}
	}
}

func TestFindChecksum(t *testing.T) {
	sums := "aa *other.img\nbb *my.img\ncc my.iso\n"
	if findChecksum(sums, "my.img") != "bb" || findChecksum(sums, "my.iso") != "cc" || findChecksum(sums, "x") != "" {
		t.Error("wrong checksum")
	}
}
