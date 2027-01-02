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

package web

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const testKey = "0123456789abcdef0123456789abcdef"

// fakeMbx has the answers of commands by their start, and keeps what was called.
type fakeMbx struct {
	answers map[string]string
	fail    map[string]*Failure
	calls   []string
}

func (m *fakeMbx) JSON(_ context.Context, args ...string) ([]byte, error) {
	line := strings.Join(args, " ")
	m.calls = append(m.calls, line)
	for start, failure := range m.fail {
		if strings.HasPrefix(line, start) {
			return nil, failure
		}
	}
	for start, answer := range m.answers {
		if strings.HasPrefix(line, start) {
			return []byte(answer), nil
		}
	}
	return []byte("{}"), nil
}

func (m *fakeMbx) Stream(_ context.Context, w io.Writer, args ...string) error {
	m.calls = append(m.calls, strings.Join(args, " "))
	_, err := io.WriteString(w, "a log <b>")
	return err
}

func (m *fakeMbx) called(line string) bool { return slices.Contains(m.calls, line) }

func newFake() *fakeMbx {
	return &fakeMbx{fail: map[string]*Failure{}, answers: map[string]string{
		"list": `{"envs": [{"name": "qa1-a-1-kvm", "status": "launched", "hypervisor": "kvm", "owner": "<i>me</i>", "expires": "2020-01-01T00:00:00Z",
			"vms": [{"name": "vm1", "roles": ["management"], "state": "running", "ip": "1.2.3.4", "url": "http://1.2.3.4:8080/client"}]},
			{"name": "qa2-old-kvm", "hypervisor": "vmw", "in_use": true, "vms": []}], "templates": ["mbxt-kvm-el8", "mbxt-vmware8"]}`,
		"job list":                      `{"jobs": [{"id": "j1", "command": ["test", "qa1-a-1-kvm", "x"], "state": "running", "started": "2027-01-01T00:00:00Z"}]}`,
		"job status":                    `{"id": "j1", "command": ["deploy", "a"], "state": "failed", "error": "exit status 1", "exit_code": 1, "started": "2027-01-01T00:00:00Z", "finished": "2027-01-01T00:01:00Z"}`,
		"history":                       `{"actions": [{"time": "2027-01-01T00:00:01Z", "command": ["deploy", "a"], "env": "qa1-a-1-kvm", "exit_code": 1}]}`,
		"builds":                        `{"builds": [{"ref": "4.22", "distro": "el8", "commit": "abc"}, {"pr": "12", "distro": "simulator", "commit": "0123456789"}]}`,
		"approve":                       `{"requests": [{"id": "r1", "state": "pending", "agent": "agent/x", "env": "qa1-a-1-kvm", "command": ["ssh", "vm1", "ls <b>"]}]}`,
		"test qa1-a-1-kvm --reports":    `{"reports": [{"time": "2027-01-01T00:00:00Z", "passed": 1, "failed": 1, "tests": [{"name": "test_01", "result": "failed", "message": "oh"}]}]}`,
		"destroy qa1-a-1-kvm --dry-run": `{"vms": [{"name": "vm1", "state": "running"}], "storage": "/x"}`,
		"ip list":                       `{"reservations": [{"name": "minio", "ip": "1.2.3.5"}]}`,
		"ext list": `{"extensions": [{"name": "ceph", "description": "a <b>", "create": [{"name": "size", "default": "50"}], "connect": [{"name": "key", "secret": true}]}, {"name": "bad", "error": "no JSON"}],
			"servers": [{"name": "ceph1", "extension": "ceph", "status": "ready", "vm": "mbxs-ceph1", "state": "running", "envs": ["qa1-a-1-kvm"], "leftovers": ["x"]}]}`,
		"run --reports": `{"runs": [{"name": "nightly", "result": "failed", "started": "2027-01-01T00:00:00Z", "ended": "2027-01-01T01:00:00Z", "dir": "/x/runs/r-1", "env": "qa9-gone",
			"builds": [{"pr": "77", "distro": "debian", "commit": "0123456789"}], "steps": [{"name": "launch", "seconds": 61, "error": "<b>"}], "tests": {"passed": 3, "failed": 1, "tests": [{"name": "test_09", "result": "failed"}]}}]}`,
		"run --name":   `{"vms": [{"name": "a"}], "memory_gb": 20, "builds": ["debian"]}`,
		"deploy":       `{"vms": [{"name": "a-box1", "memory_gb": 12}], "memory_gb": 12}`,
		"--background": `{"id": "j2"}`,
	}}
}

// do sends a request with the key, and form as its body if that is not nil.
func do(t *testing.T, mbx Mbx, method, path string, form url.Values, change ...func(*http.Request)) *httptest.ResponseRecorder {
	t.Helper()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	r := httptest.NewRequest(method, "http://127.0.0.1:8190"+path, body)
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.AddCookie(&http.Cookie{Name: "mbx-web-8190", Value: testKey})
	for _, c := range change {
		c(r)
	}
	w := httptest.NewRecorder()
	New(mbx, testKey, 8190).ServeHTTP(w, r)
	return w
}

func TestPages(t *testing.T) {
	for path, wants := range map[string][]string{
		"/":                         {"qa1-a-1-kvm", "&lt;i&gt;me", "test is running", "mbx approve r1", "ls &lt;b&gt;", "expired", "http://1.2.3.4:8080/client", "qa2-old-kvm", "in use"},
		"/envs/qa1-a-1-kvm":         {"1 passed, 1 failed", "test_01", "<option>4.22</option>", "Run tests"},
		"/envs/qa1-a-1-kvm/destroy": {"vm1", "storage /x", "Destroy it"},
		"/new":                      {"mbxt-kvm-el8", "Build of 4.22", ">12<"},
		"/builds":                   {"PR 12", "01234567"},
		"/runs":                     {"nightly", "PR 77", "3 passed, 1 failed", "/runs/r-1", "Keep the environment", "mbxt-kvm-el8", "<option value=\"12\""},
		"/storage":                  {"a &lt;b&gt;", "mbxs-ceph1", "option-size", "no JSON", "1 to clean up", "/envs/qa1-a-1-kvm"},
		"/runs/r-1":                 {"1m1s", "&lt;b&gt;", "test_09", "which was destroyed", "01234567"},
		"/jobs":                     {"mbx test qa1-a-1-kvm x"},
		"/jobs/j1":                  {"exit status 1", "/envs/qa1-a-1-kvm", "1m0s"},
		"/addresses":                {"minio"},
		"/history":                  {"mbx deploy a", "failed"},
	} {
		w := do(t, newFake(), "GET", path, nil)
		for _, want := range wants {
			if !strings.Contains(w.Body.String(), want) {
				t.Errorf("%s: no %q in %s", path, want, w.Body)
			}
		}
		if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "mbxt-vmware8") || !strings.Contains(w.Body.String(), "</html>") {
			t.Errorf("%s: got code %d", path, w.Code)
		}
	}
	if w := do(t, newFake(), "GET", "/envs/nope", nil); w.Code != http.StatusNotFound {
		t.Errorf("unknown environment: got code %d", w.Code)
	}
	if w := do(t, newFake(), "GET", "/jobs/j1/log?follow=1&tail=5", nil); w.Body.String() != "a log <b>" || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/plain") {
		t.Errorf("log: got %q, %v", w.Body, w.Header())
	}
}

func TestEmptyInstallation(t *testing.T) {
	for _, path := range []string{"/", "/new", "/builds", "/runs", "/storage", "/jobs", "/addresses", "/history"} {
		if w := do(t, &fakeMbx{}, "GET", path, nil); w.Code != http.StatusOK {
			t.Errorf("%s: got code %d, %s", path, w.Code, w.Body)
		}
	}
}

func TestChanges(t *testing.T) {
	for _, test := range []struct{ path, form, want string }{
		{"/envs/a/stop", "", "--background stop a"},
		{"/envs/a/destroy", "", "--background destroy a"},
		{"/envs/a/upgrade", "build=4.22", "--background upgrade a --build=4.22"},
		{"/envs/a/rollback", "", "--background upgrade a --rollback"},
		{"/envs/a/test", "tests=test_a, component/test_b", "--background test a test_a component/test_b"},
		{"/envs/a/test", "all=1", "--background test a --all"},
		{"/envs/a/test", "tests=test_a&tags=basic&timeout=1h", "--background test a --tags=basic --timeout=1h test_a"},
		{"/envs/a/expire", "time=3d", "expire a 3d"},
		{"/new", "name=a&type=all-in-one&template=mbxt-kvm-el8&build=4.22&expires=8h", "--background deploy a --type=all-in-one --host-template=mbxt-kvm-el8 --build=4.22 --expires=8h"},
		{"/new", "name=a&type=standard&template=t&hosts=2&servers=1", "--background deploy a --type=standard --hostcount=2 --mgmt-count=1 --mgmt-template=t --host-template=t"},
		{"/new", "name=a&type=standard&template=t&hosttemplate=h&hosts=2&servers=1", "--background deploy a --type=standard --hostcount=2 --mgmt-count=1 --mgmt-template=t --host-template=h"},
		{"/new", "name=a&type=simulator&template=t&build=x&simbuild=12&zone=z", "--background deploy a --type=simulator --zone=z --build=12"},
		{"/builds", "repo=a/b&ref=12&distro=el8&flags=-T4", "--background package --repo=a/b --tag=12 --distro=el8 --flags=-T4"},
		{"/builds", "repo=a/b&ref=12&distro=simulator&ci=1&cache=refresh", "--background package --repo=a/b --tag=12 --distro=simulator --ci --refresh-cache"},
		{"/runs", "name=a&source=new&repo=a/b&ref=12&flags=-x&type=standard&template=t&hosts=2&servers=1&tests=test_a&tags=advanced&timeout=2h",
			"--background run --name=a --type=standard --repo=a/b --tag=12 --flags=-x --hostcount=2 --mgmt-count=1 --template=t --tags=advanced --timeout=2h test_a"},
		{"/runs", "name=a&source=old&build=4.22&ref=12&type=simulator&zone=z&all=1&tests=x&keep=1&tags=t&timeout=1h",
			"--background run --name=a --type=simulator --build=4.22 --zone=z --tags=t --timeout=1h --keep --all"},
		{"/new", "name=a&type=all-in-one&template=t&storage=ceph1&storagesize=30", "--background deploy a --type=all-in-one --host-template=t --storage=ceph1 --storage-size=30"},
		{"/storage/ceph/create", "name=c2&option-size=9&option-other=1", "--background ceph create --name=c2 --size=9"},
		{"/storage/ceph/connect", "name=c3&address=10.1.1.1&option-key=/k", "--background ceph connect --name=c3 --key=/k 10.1.1.1"},
		{"/storage/ceph/attach", "name=ceph1&env=qa1-a-1-kvm&storagesize=40", "--background ceph attach --name=ceph1 --storage-size=40 qa1-a-1-kvm"},
		{"/storage/ceph/remove", "name=ceph1", "--background ceph remove --name=ceph1"},
		{"/jobs/j1/cancel", "", "job cancel j1"},
		{"/addresses", "name=minio&mac=1:2", "ip reserve minio --mac=1:2"},
		{"/addresses/minio/release", "", "ip release minio"},
	} {
		mbx := newFake()
		form, _ := url.ParseQuery(test.form)
		if w := do(t, mbx, "POST", test.path, form); w.Code != http.StatusSeeOther || !mbx.called(test.want) {
			t.Errorf("%s %s: got code %d, calls %q", test.path, test.form, w.Code, mbx.calls)
		}
	}
}

func TestBadInput(t *testing.T) {
	for _, test := range []struct{ path, form string }{
		{"/envs/--all/stop", ""}, {"/envs/a/test", "tests=--all"}, {"/envs/a/test", "tests="}, {"/envs/a/expire", "time=--x"},
		{"/envs/a/upgrade", ""}, {"/new", "name=--dry-run"}, {"/new", "name=a&type=simulator"}, {"/builds", "repo=a"}, {"/runs", "name=a&tests=--all"}, {"/storage/ceph/nonsense", "name=x"}, {"/storage/other/create", "name=x"}, {"/storage/ceph/attach", "name=x&env=--all"}, {"/storage/ceph/connect", "name=x&address=--x"}, {"/addresses", "name=-x"},
	} {
		mbx := newFake()
		form, _ := url.ParseQuery(test.form)
		w := do(t, mbx, "POST", test.path, form)
		for _, call := range mbx.calls {
			if call != "list" && call != "builds" && call != "ip list" && call != "run --reports" && call != "ext list" {
				t.Errorf("%s %s: called %q", test.path, test.form, call)
			}
		}
		if w.Code != http.StatusBadRequest {
			t.Errorf("%s %s: got code %d", test.path, test.form, w.Code)
		}
	}
}

func TestDeployIsCheckedFirst(t *testing.T) {
	form := url.Values{"name": {"a"}, "type": {"all-in-one"}, "template": {"mbxt-kvm-el8"}}
	mbx := newFake()
	mbx.fail["deploy"] = &Failure{Kind: "conflict", Message: "the template is running", Fix: "stop it"}
	w := do(t, mbx, "POST", "/new", form)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "stop it") || !strings.Contains(w.Body.String(), `value="a"`) ||
		slices.ContainsFunc(mbx.calls, func(call string) bool { return strings.HasPrefix(call, "--background") }) {
		t.Errorf("got code %d, %q, %s", w.Code, mbx.calls, w.Body)
	}
	run := url.Values{"name": {"a"}, "type": {"all-in-one"}, "all": {"1"}, "check": {"1"}}
	mbx = newFake()
	if w := do(t, mbx, "POST", "/runs", run); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "20 GB") ||
		slices.ContainsFunc(mbx.calls, func(call string) bool { return strings.HasPrefix(call, "--background") }) {
		t.Errorf("run: got code %d, %q, %s", w.Code, mbx.calls, w.Body)
	}
	form.Set("check", "1")
	if w := do(t, newFake(), "POST", "/new", form); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "a-box1") {
		t.Errorf("check: got code %d, %s", w.Code, w.Body)
	}
}

func TestAccess(t *testing.T) {
	noCookie := func(r *http.Request) { r.Header.Del("Cookie") }
	header := func(name, value string) func(*http.Request) {
		return func(r *http.Request) { r.Header.Set(name, value) }
	}
	for name, test := range map[string]struct {
		method, path string
		change       []func(*http.Request)
		code         int
	}{
		"no key":             {"GET", "/", []func(*http.Request){noCookie}, 401},
		"no key, API":        {"GET", "/api/envs", []func(*http.Request){noCookie}, 401},
		"no key, log":        {"GET", "/jobs/j1/log", []func(*http.Request){noCookie}, 401},
		"wrong key":          {"GET", "/?key=x", []func(*http.Request){noCookie}, 401},
		"wrong bearer":       {"GET", "/api/envs", []func(*http.Request){noCookie, header("Authorization", "Bearer x")}, 401},
		"empty bearer":       {"GET", "/api/envs", []func(*http.Request){noCookie, header("Authorization", "Bearer ")}, 401},
		"bearer":             {"GET", "/api/envs", []func(*http.Request){noCookie, header("Authorization", "Bearer "+testKey)}, 200},
		"key":                {"GET", "/?key=" + testKey, []func(*http.Request){noCookie}, 303},
		"style":              {"GET", "/static/style.css", []func(*http.Request){noCookie}, 200},
		"other name":         {"GET", "/", []func(*http.Request){func(r *http.Request) { r.Host = "evil.example:8190" }}, 403},
		"other port":         {"GET", "/", []func(*http.Request){func(r *http.Request) { r.Host = "127.0.0.1:80" }}, 403},
		"localhost":          {"GET", "/", []func(*http.Request){func(r *http.Request) { r.Host = "localhost:8190" }}, 200},
		"other site":         {"POST", "/envs/a/stop", []func(*http.Request){header("Origin", "http://evil.example")}, 403},
		"other local port":   {"POST", "/envs/a/stop", []func(*http.Request){header("Sec-Fetch-Site", "same-site")}, 403},
		"same site":          {"POST", "/envs/a/stop", []func(*http.Request){header("Origin", "http://127.0.0.1:8190"), header("Sec-Fetch-Site", "same-origin")}, 303},
		"change with a link": {"GET", "/envs/a/stop", nil, 405},
	} {
		mbx := newFake()
		w := do(t, mbx, test.method, test.path, nil, test.change...)
		if w.Code != test.code {
			t.Errorf("%s: got code %d", name, w.Code)
		}
		if w.Code >= 400 && len(mbx.calls) > 0 {
			t.Errorf("%s: called %q", name, mbx.calls)
		}
	}
	w := do(t, newFake(), "GET", "//evil.example/?key="+testKey, nil, noCookie)
	if to := w.Header().Get("Location"); strings.HasPrefix(to, "//") || strings.Contains(to, "key") {
		t.Errorf("redirects to %q", to)
	}
}

func TestAPI(t *testing.T) {
	post := func(body string) (*httptest.ResponseRecorder, *fakeMbx) {
		mbx := newFake()
		r := httptest.NewRequest("POST", "http://127.0.0.1:8190/api/jobs", strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+testKey)
		w := httptest.NewRecorder()
		New(mbx, testKey, 8190).ServeHTTP(w, r)
		return w, mbx
	}
	if w, mbx := post(`{"command": ["stop", "a"]}`); w.Code != http.StatusAccepted || !mbx.called("--background stop a") || w.Body.String() != `{"id": "j2"}` {
		t.Errorf("got code %d, %q, %s", w.Code, mbx.calls, w.Body)
	}
	for _, body := range []string{"", "{}", `{"command": ["approve", "x"]}`, `{"command": ["ssh", "x"]}`, `{"command": ["network", "set"]}`} {
		if w, mbx := post(body); w.Code != http.StatusBadRequest || len(mbx.calls) > 0 {
			t.Errorf("%s: got code %d, %q", body, w.Code, mbx.calls)
		}
	}
	mbx := newFake()
	mbx.fail["test"] = &Failure{Kind: "not_found", Message: "no such thing"}
	if w := do(t, mbx, "GET", "/api/envs/x/reports", nil); w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "no such thing") {
		t.Errorf("got code %d, %s", w.Code, w.Body)
	}
}

func TestKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mbx", "web-key")
	first, err := Key(path)
	if err != nil || len(first) < 32 {
		t.Fatalf("got %q, %v", first, err)
	}
	if again, err := Key(path); err != nil || again != first {
		t.Errorf("got %q, %v", again, err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("got %v, %v", info, err)
	}
	if err := os.WriteFile(path, []byte("\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if key, err := Key(path); err == nil {
		t.Errorf("empty file: got %q", key)
	}
}

func TestCommand(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mbx")
	script := `#!/bin/sh
case "$2" in
  good) echo '{"error": "text of a job"}' ;;
  bad) echo '{"error": {"kind": "denied", "message": "no"}}'; exit 5 ;;
  broken) echo oops >&2; exit 1 ;;
esac
`
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	mbx, ctx := Command{Path: path}, context.Background()
	if data, err := mbx.JSON(ctx, "good"); err != nil || !strings.Contains(string(data), "text of a job") {
		t.Errorf("got %s, %v", data, err)
	}
	var failure *Failure
	if _, err := mbx.JSON(ctx, "bad"); !errors.As(err, &failure) || failure.Kind != "denied" {
		t.Errorf("got %v", err)
	}
	if _, err := mbx.JSON(ctx, "broken"); err == nil || !strings.Contains(err.Error(), "oops") {
		t.Errorf("got %v", err)
	}
}
