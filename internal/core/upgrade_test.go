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
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/shapeblue/mbx/internal/errkind"
	"github.com/shapeblue/mbx/internal/infra"
	"github.com/shapeblue/mbx/internal/state"
)

// upgradeRunner answers the scripts that ask something, by a part of the script.
type upgradeRunner struct {
	*deployRunner
	answers map[string]string
	order   []string
}

// Output knows only the names of VMs, unlike the one of deployRunner.
func (r *upgradeRunner) Output(ctx context.Context, name string, args ...string) (string, error) {
	if name == "getent" && !strings.Contains(args[1], "-kvm-") {
		return "", errors.New("unknown host")
	}
	return r.deployRunner.Output(ctx, name, args...)
}

func (r *upgradeRunner) Run(ctx context.Context, command infra.Command) error {
	script := ""
	if command.Stdin != nil {
		data, err := io.ReadAll(command.Stdin)
		if err != nil {
			return err
		}
		script = string(data)
		command.Stdin = strings.NewReader(script)
	}
	r.mu.Lock()
	for part, answer := range r.answers {
		if strings.Contains(script, part) {
			io.WriteString(command.Output, answer)
		}
	}
	for _, step := range []string{"--downloadonly $names", "save_databases\n", "NRestarts", "marvin.marvinPlugin"} {
		if strings.Contains(script, step) {
			host := ""
			for _, arg := range command.Args {
				if ip, ok := strings.CutPrefix(arg, "root@"); ok {
					host = ip
				}
			}
			r.order = append(r.order, strings.TrimSpace(step)+" "+host)
		}
	}
	r.mu.Unlock()
	return r.deployRunner.Run(ctx, command)
}

const upgradeCheckAnswer = "+ noise\nmbx:installed=4.22.0.0-1\nmbx:management=yes\nmbx:rollback=yes\nmbx:repo=http://new/el8\nmbx:available=4.22.3.0-2\nmbx:hosts=10.5.0.71 10.5.0.90\n"

func upgradeCore(t *testing.T, options DeployOptions) (*Core, *upgradeRunner, state.Env) {
	t.Helper()
	core, deploy := deployCore(t)
	env, err := core.Deploy(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, vm := range env.VMs {
		names = append(names, vm.Name)
	}
	deploy.running, deploy.scripts = strings.Join(names, "\n"), map[string]string{}
	deploy.metadata, _ = serveTemplate(t, "template")
	core.cacheDir = t.TempDir()
	runner := &upgradeRunner{deployRunner: deploy, answers: map[string]string{"mbx:available": upgradeCheckAnswer, "mbx:os=": "mbx:os=almalinux rhel centos fedora\n"}}
	core.runner, core.libvirt.Runner = runner, runner
	return core, runner, env
}

func TestUpgrade(t *testing.T) {
	core, runner, env := upgradeCore(t, standard)
	runner.answers["schema.diff"] = ""
	result, err := core.Upgrade(context.Background(), UpgradeOptions{Target: env.Name, Repo: "http://new/"})
	if err != nil {
		t.Fatal(err)
	}
	// The hosts of the environment and the one that only CloudStack knows, each once
	if want := []string{"10.5.0.71", "10.5.0.72", "10.5.0.90"}; !reflect.DeepEqual(result.Hosts, want) {
		t.Errorf("got hosts %v", result.Hosts)
	}
	if result.Env != env.Name || result.Server != "10.5.0.60" || result.From != "4.22.0.0-1" || result.To != "4.22.3.0-2" || len(result.Warnings) != 0 {
		t.Errorf("got %+v", result)
	}
	// All are ready before the first change, and the management server is first
	for i, step := range runner.order {
		if i < 4 != strings.HasPrefix(step, "--downloadonly") {
			t.Errorf("wrong order: %v", runner.order)
			break
		}
	}
	if runner.order[4] != "save_databases 10.5.0.60" || runner.order[5] != "NRestarts 10.5.0.60" {
		t.Errorf("wrong order: %v", runner.order)
	}
	if got := runner.scripts["10.5.0.60"]; !strings.Contains(got, "REPO='http://new/el8'") || !strings.Contains(got, "/sysvm.qcow2.bz2") {
		t.Errorf("the management server ran: %s", got)
	}
	if saved, _ := core.store.Get(env.Name); saved.Repo != "http://new/" {
		t.Errorf("saved repo %q", saved.Repo)
	}
}

func TestUpgradeWarnings(t *testing.T) {
	core, runner, env := upgradeCore(t, standard)
	runner.answers["mbx:available"] = strings.Replace(upgradeCheckAnswer, "mbx:rollback=yes\n", "", 1)
	runner.answers["mbx:diff"] = "mbx:diff=/x/schema.diff\n"
	runner.fail = "marvin.marvinPlugin"
	result, err := core.Upgrade(context.Background(), UpgradeOptions{Target: env.Name + "-mgmt1", Repo: "http://new", SkipHosts: true})
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Join(result.Warnings, "\n")
	if len(result.Hosts) != 0 || result.SchemaDiff != "/x/schema.diff" || len(result.Warnings) != 3 ||
		!strings.Contains(all, "--rollback") || !strings.Contains(all, "schema") || !strings.Contains(all, "Marvin") {
		t.Errorf("got %+v", result)
	}
}

func TestUpgradeAllInOneFromLocalBuild(t *testing.T) {
	options := standard
	options.Type, options.Hosts = AllInOne, 1
	core, runner, env := upgradeCore(t, options)
	runner.answers["mbx:available"] = strings.Replace(upgradeCheckAnswer, " 10.5.0.90", "", 1)
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "el8", "repodata"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"el8/repodata/repomd.xml", "el8/a.rpm"} {
		if err := os.WriteFile(filepath.Join(dir, file), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	result, err := core.Upgrade(context.Background(), UpgradeOptions{Target: "10.5.0.71", Repo: dir})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Hosts) != 0 || result.Env != env.Name || strings.Count(strings.Join(runner.order, "\n"), "save_databases") != 1 {
		t.Errorf("the box must be upgraded once: %+v, %v", result, runner.order)
	}
	// The installed packages must stay, for a rollback
	if got := runner.scripts["10.5.0.71"]; strings.Contains(got, "rm -rf "+packageDir+" ") || !strings.Contains(got, "REPO='file://"+packageDir+"-2") {
		t.Errorf("ran: %s", got)
	}
}

func TestUpgradeRefuses(t *testing.T) {
	core, runner, env := upgradeCore(t, standard)
	for _, test := range []struct {
		target, answer string
		want           error
	}{
		{"nope", upgradeCheckAnswer, errkind.ErrNotFound},
		{"", upgradeCheckAnswer, errkind.ErrNotFound},
		{env.Name, strings.Replace(upgradeCheckAnswer, "4.22.3.0", "4.20.9.0", 1), errkind.ErrConflict},
		{"10.5.0.72", strings.Replace(upgradeCheckAnswer, "management=yes", "management=", 1), errkind.ErrUsage},
	} {
		runner.answers["mbx:available"] = test.answer
		if _, err := core.Upgrade(context.Background(), UpgradeOptions{Target: test.target, Repo: "http://new"}); !errors.Is(err, test.want) {
			t.Errorf("%q: got %v", test.target, err)
		}
	}
	env.Status = state.Failed
	if err := core.store.Save(env); err != nil {
		t.Fatal(err)
	}
	if _, err := core.Upgrade(context.Background(), UpgradeOptions{Target: env.Name, Repo: "http://new"}); !errors.Is(err, errkind.ErrConflict) {
		t.Errorf("a failed environment: got %v", err)
	}
	env.Status = state.Deployed
	if err := core.store.Save(env); err != nil {
		t.Fatal(err)
	}
	runner.answers["mbx:available"] = upgradeCheckAnswer
	result, err := core.Upgrade(context.Background(), UpgradeOptions{Target: env.Name, Repo: "http://new", DryRun: true})
	if err != nil || result.To != "4.22.3.0-2" || len(result.Hosts) != 3 || result.Point != "" {
		t.Errorf("the dry run got %+v, %v", result, err)
	}
	if len(runner.order) != 0 {
		t.Errorf("changed something: %v", runner.order)
	}
}

func TestUpgradeFailure(t *testing.T) {
	core, runner, env := upgradeCore(t, standard)
	options := UpgradeOptions{Target: env.Name, Repo: "http://new"}
	runner.fail = "--downloadonly $names"
	if _, err := core.Upgrade(context.Background(), options); err == nil || !strings.Contains(err.Error(), "nothing was changed") || hasRollback(err) {
		t.Errorf("got %v", err)
	}
	runner.fail = "NRestarts"
	if _, err := core.Upgrade(context.Background(), options); err == nil || !hasRollback(err) {
		t.Errorf("got %v", err)
	}
	if saved, _ := core.store.Get(env.Name); saved.Repo != standard.Repo {
		t.Errorf("saved repo %q", saved.Repo)
	}
}

func TestRollback(t *testing.T) {
	core, runner, env := upgradeCore(t, standard)
	if _, err := core.Rollback(context.Background(), env.Name); !errors.Is(err, errkind.ErrConflict) {
		t.Errorf("without an upgrade: got %v", err)
	}
	runner.scripts = map[string]string{}
	runner.answers["mbx:previous"] = "mbx:point=7\nmbx:hosts=10.5.0.71 10.5.0.72\nmbx:installed=4.22.3.0-2\nmbx:previous=4.22.0.0-1\nmbx:repo=http://old\n"
	result, err := core.Rollback(context.Background(), env.Name)
	if err != nil {
		t.Fatal(err)
	}
	if result.From != "4.22.3.0-2" || result.To != "4.22.0.0-1" || len(result.Hosts) != 2 {
		t.Errorf("got %+v", result)
	}
	for _, ip := range []string{"10.5.0.60", "10.5.0.71", "10.5.0.72"} {
		if got := runner.scripts[ip]; !strings.Contains(got, "DROP DATABASE") || !strings.Contains(got, "POINT='7'") {
			t.Errorf("%s ran: %s", ip, got)
		}
	}
	if !strings.Contains(runner.scripts["10.5.0.60"], "touch /root/mbx-upgrades/$POINT/rolled-back") {
		t.Error("the restore point can be used again")
	}
	if saved, _ := core.store.Get(env.Name); saved.Repo != "http://old" {
		t.Errorf("saved repo %q", saved.Repo)
	}
}

func TestCompareVersions(t *testing.T) {
	for _, test := range []struct {
		a, b string
		want int
	}{
		{"4.22.0.0-1", "4.22.0.0-20270101.4.22.gabc", 0},
		{"4.9.0.0-1", "4.22.0.0-1", -1},
		{"4.22.3.0-SNAPSHOT", "4.22.2.9", 1},
	} {
		if got := compareVersions(test.a, test.b); got != test.want {
			t.Errorf("%s, %s: got %d", test.a, test.b, got)
		}
	}
}

func TestUpgradeUbuntu(t *testing.T) {
	core, runner, env := upgradeCore(t, standard)
	runner.answers["mbx:os="] = "mbx:os=ubuntu debian\n"
	if _, err := core.Upgrade(context.Background(), UpgradeOptions{Target: env.Name, Repo: "http://new"}); err != nil {
		t.Fatal(err)
	}
	if got := runner.scripts["10.5.0.60"]; !strings.Contains(got, "apt-get") || strings.Contains(got, "dnf") || !strings.Contains(got, "save_databases()") {
		t.Errorf("ran: %s", got)
	}
	runner.answers["mbx:os="] = "mbx:os=arch\nmbx:name=Arch\n"
	if _, err := core.Upgrade(context.Background(), UpgradeOptions{Target: env.Name, Repo: "http://new"}); !errors.Is(err, errkind.ErrUsage) {
		t.Errorf("got %v", err)
	}
}

func TestUpgradeServers(t *testing.T) {
	options := standard
	options.Hosts, options.Servers = 1, 2
	core, runner, env := upgradeCore(t, options)
	runner.answers["mbx:available"] = "mbx:servers=10.5.0.60 10.5.0.61\n" + strings.Replace(upgradeCheckAnswer, " 10.5.0.90", "", 1)
	result, err := core.Upgrade(context.Background(), UpgradeOptions{Target: env.Name, Repo: "http://new"})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(result.Servers, []string{"10.5.0.61"}) || !reflect.DeepEqual(result.Hosts, []string{"10.5.0.71"}) {
		t.Errorf("got %+v", result)
	}
	// Both stop before the databases are saved, and the second starts after the first
	order := strings.Join(runner.order, ", ")
	if !strings.Contains(order, "save_databases 10.5.0.60, NRestarts 10.5.0.60, ") || strings.Contains(order, "save_databases 10.5.0.61") ||
		!strings.Contains(order, "NRestarts 10.5.0.61") {
		t.Errorf("wrong order: %s", order)
	}
	runner.fail = "save_databases\n"
	if _, err := core.Upgrade(context.Background(), UpgradeOptions{Target: env.Name, Repo: "http://new"}); err == nil ||
		!strings.Contains(err.Error(), "nothing was upgraded") || hasRollback(err) {
		t.Errorf("got %v", err)
	}
}

func hasRollback(err error) bool {
	_, fix := errkind.Details(err)
	return strings.Contains(fix, "--rollback")
}
