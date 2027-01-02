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

// Package web has web pages and an API for mbx. It knows mbx only by its command line and
// its JSON, so that mbx does not need it.
package web

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

//go:embed pages static
var files embed.FS

// These are the parts of the JSON of mbx that the pages show.
type (
	vm struct {
		Name  string
		Roles []string
		State string
		IP    string
		URL   string
	}
	env struct {
		Name       string
		Kind       string
		Hypervisor string
		Status     string
		Repo       string
		Storage    string
		Owner      string
		Created    *time.Time
		Expires    *time.Time
		MemoryGB   int  `json:"memory_gb"`
		InUse      bool `json:"in_use"`
		VMs        []vm
		// Jobs are the ones that run on it now
		Jobs []job `json:"-"`
	}
	listing struct {
		Envs      []env
		Templates []string
	}
	job struct {
		ID       string
		Command  []string
		Owner    string
		State    string
		ExitCode *int `json:"exit_code"`
		Error    string
		Started  time.Time
		Finished *time.Time
	}
	build struct {
		Repo, Ref, PR, Commit, Distro, Version string
		Built                                  time.Time
	}
	report struct {
		Time                    time.Time
		Passed, Failed, Skipped int
		Tests                   []struct{ File, Name, Result, Message string }
	}
	run struct {
		Name, Result, Error, Owner, Env, Dir string
		Started                              time.Time
		Ended                                *time.Time
		Kept                                 bool
		Builds                               []build
		Steps                                []struct {
			Name, Error string
			Seconds     float64
		}
		Tests *report
	}
	option struct {
		Name, Description, Default string
		Required, Secret           bool
	}
	storage struct {
		Extensions []struct {
			Name, Description, Error string
			Create, Connect          *[]option
			Size                     *struct{ Description string }
		}
		Servers []struct {
			Name, Extension, Status, Address, VM, State, Owner string
			Envs, Leftovers                                    []string
		}
	}
	reservation struct{ Name, IP, MAC, Owner string }
	action      struct {
		Time     time.Time
		Owner    string
		Command  []string
		Env      string
		Ended    *time.Time
		ExitCode *int `json:"exit_code"`
		Error    string
	}
	request struct {
		ID, Agent, Env, State string
		Command               []string
		Time                  time.Time
		Until                 *time.Time
	}
)

// Running returns whether any VM runs.
func (e env) Running() bool {
	return slices.ContainsFunc(e.VMs, func(v vm) bool { return v.State == "running" })
}

// Stopped returns whether any VM does not run.
func (e env) Stopped() bool {
	return slices.ContainsFunc(e.VMs, func(v vm) bool { return v.State == "stopped" })
}

// Expired returns whether mbx cleanup would destroy it.
func (e env) Expired() bool { return e.Expires != nil && e.Expires.Before(time.Now()) }

// OK returns whether it has ended well.
func (a action) OK() bool { return a.ExitCode != nil && *a.ExitCode == 0 }

// Name is what --build takes.
func (b build) Name() string {
	if b.PR != "" {
		return b.PR
	}
	return b.Ref
}

// ID is the name of its directory.
func (r run) ID() string { return path.Base(r.Dir) }

// page is what every page gets.
type page struct {
	Title string
	// Section is the part of the menu that it belongs to.
	Section string
	Error   *Failure
	Data    any
	// Form has what was filled in, to show it again with an error.
	Form map[string]string
}

type server struct {
	mbx    Mbx
	key    string
	cookie string
	hosts  map[string]bool
	pages  map[string]*template.Template
}

// New returns the handler for a server on a port of this machine.
func New(mbx Mbx, key string, port int) http.Handler {
	s := &server{mbx: mbx, key: key, pages: map[string]*template.Template{},
		// Browsers send cookies to all ports of a machine, so the name has to tell them apart
		cookie: fmt.Sprintf("mbx-web-%d", port),
		hosts:  map[string]bool{fmt.Sprintf("127.0.0.1:%d", port): true, fmt.Sprintf("localhost:%d", port): true}}
	entries, err := files.ReadDir("pages")
	if err != nil {
		panic(err) // it is in the program
	}
	for _, entry := range entries {
		if name := strings.TrimSuffix(entry.Name(), ".html"); name != "layout" {
			s.pages[name] = template.Must(template.New("layout.html").Funcs(functions).ParseFS(files, "pages/layout.html", "pages/"+entry.Name()))
		}
	}

	mux := http.NewServeMux()
	mux.Handle("GET /static/", http.FileServerFS(files))
	mux.HandleFunc("GET /{$}", s.envs)
	mux.HandleFunc("GET /envs/{env}", s.env)
	mux.HandleFunc("POST /envs/{env}/{action}", s.changeEnv)
	mux.HandleFunc("GET /envs/{env}/destroy", s.confirmDestroy)
	mux.HandleFunc("GET /new", s.newEnv)
	mux.HandleFunc("POST /new", s.deploy)
	mux.HandleFunc("GET /builds", s.builds)
	mux.HandleFunc("POST /builds", s.build)
	mux.HandleFunc("GET /runs", s.runs)
	mux.HandleFunc("POST /runs", s.startRun)
	mux.HandleFunc("GET /runs/{id}", s.run)
	mux.HandleFunc("GET /storage", s.storage)
	mux.HandleFunc("POST /storage/{extension}/{action}", s.changeStorage)
	mux.HandleFunc("GET /jobs", s.jobs)
	mux.HandleFunc("GET /jobs/{id}", s.job)
	mux.HandleFunc("GET /jobs/{id}/log", s.jobLog)
	mux.HandleFunc("POST /jobs/{id}/cancel", s.cancelJob)
	mux.HandleFunc("GET /addresses", s.addresses)
	mux.HandleFunc("POST /addresses", s.reserve)
	mux.HandleFunc("POST /addresses/{name}/release", s.release)
	mux.HandleFunc("GET /history", s.history)
	s.addAPI(mux)
	return s.guard(mux)
}

// get reads the JSON of a command into value.
func (s *server) get(ctx context.Context, value any, args ...string) error {
	data, err := s.mbx.JSON(ctx, args...)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, value)
}

// failure returns any error as one of mbx.
func failure(err error) *Failure {
	var f *Failure
	if errors.As(err, &f) {
		return f
	}
	return &Failure{Kind: "failed", Message: err.Error()}
}

func statusOf(f *Failure) int {
	switch f.Kind {
	case "usage":
		return http.StatusBadRequest
	case "not_found":
		return http.StatusNotFound
	case "conflict":
		return http.StatusConflict
	case "denied", "approval_needed":
		return http.StatusForbidden
	}
	return http.StatusInternalServerError
}

func (s *server) render(w http.ResponseWriter, name string, p page) {
	var out bytes.Buffer
	if err := s.pages[name].Execute(&out, p); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if p.Error != nil {
		w.WriteHeader(statusOf(p.Error))
	}
	out.WriteTo(w)
}

func (s *server) fail(w http.ResponseWriter, err error) {
	s.render(w, "error", page{Title: "Something went wrong", Error: failure(err)})
}

// start runs a command as a background job and shows it.
func (s *server) start(w http.ResponseWriter, r *http.Request, args ...string) {
	var started job
	if err := s.get(r.Context(), &started, append([]string{"--background"}, args...)...); err != nil {
		s.fail(w, err)
		return
	}
	http.Redirect(w, r, "/jobs/"+started.ID, http.StatusSeeOther)
}

func (s *server) list(ctx context.Context) (listing, error) {
	var list listing
	if err := s.get(ctx, &list, "list"); err != nil {
		return list, err
	}
	jobs, err := s.jobList(ctx)
	for i, e := range list.Envs {
		for _, j := range jobs {
			if j.State == "running" && slices.Contains(j.Command, e.Name) {
				list.Envs[i].Jobs = append(list.Envs[i].Jobs, j)
			}
		}
	}
	return list, err
}

func (s *server) jobList(ctx context.Context) ([]job, error) {
	var jobs struct{ Jobs []job }
	err := s.get(ctx, &jobs, "job", "list")
	slices.Reverse(jobs.Jobs) // newest first
	return jobs.Jobs, err
}

func (s *server) envs(w http.ResponseWriter, r *http.Request) {
	list, err := s.list(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	var requests struct{ Requests []request }
	if err := s.get(r.Context(), &requests, "approve"); err != nil {
		s.fail(w, err)
		return
	}
	pending := slices.DeleteFunc(requests.Requests, func(r request) bool { return r.State != "pending" })
	s.render(w, "envs", page{Title: "Environments", Section: "envs", Data: map[string]any{"Envs": list.Envs, "Requests": pending}})
}

func (s *server) find(ctx context.Context, name string) (env, error) {
	list, err := s.list(ctx)
	if err != nil {
		return env{}, err
	}
	for _, e := range list.Envs {
		if e.Name == name {
			return e, nil
		}
	}
	return env{}, &Failure{Kind: "not_found", Message: fmt.Sprintf("There is no environment %q.", name)}
}

func (s *server) env(w http.ResponseWriter, r *http.Request) {
	e, err := s.find(r.Context(), r.PathValue("env"))
	if err != nil {
		s.fail(w, err)
		return
	}
	var reports struct{ Reports []report }
	var actions struct{ Actions []action }
	var builds struct{ Builds []build }
	err = errors.Join(s.get(r.Context(), &reports, "test", e.Name, "--reports"),
		s.get(r.Context(), &actions, "history", "--last", "10", "--env", e.Name), s.get(r.Context(), &builds, "builds"))
	if err != nil {
		s.fail(w, err)
		return
	}
	slices.Reverse(actions.Actions)
	s.render(w, "env", page{Title: e.Name, Section: "envs",
		Data: map[string]any{"Env": e, "Reports": reports.Reports, "Actions": actions.Actions, "Builds": buildNames(builds.Builds, false)}})
}

var (
	// No argument may look like an option
	validName  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	validTests = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_/]*$`)
)

func invalid(format string, args ...any) *Failure {
	return &Failure{Kind: "usage", Message: fmt.Sprintf(format, args...)}
}

func (s *server) changeEnv(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("env")
	if !validName.MatchString(name) {
		s.fail(w, invalid("%q is no name of an environment.", name))
		return
	}
	switch action := r.PathValue("action"); action {
	case "start", "stop", "launch", "destroy":
		s.start(w, r, action, name)
	case "rollback":
		s.start(w, r, "upgrade", name, "--rollback")
	case "upgrade":
		if r.FormValue("build") == "" {
			s.fail(w, invalid("Choose a build to upgrade to."))
			return
		}
		s.start(w, r, "upgrade", name, "--build="+r.FormValue("build"))
	case "test":
		args := []string{"test", name}
		for _, option := range []string{"tags", "timeout"} {
			if value := strings.TrimSpace(r.FormValue(option)); value != "" {
				args = append(args, "--"+option+"="+value)
			}
		}
		if r.FormValue("all") != "" {
			args = append(args, "--all")
		} else {
			tests, failed := testsOf(r.FormValue("tests"))
			if failed != nil {
				s.fail(w, failed)
				return
			}
			args = append(args, tests...)
		}
		s.start(w, r, args...)
	case "expire":
		lifetime := r.FormValue("time")
		if !validName.MatchString(lifetime) {
			s.fail(w, invalid("Give a time such as 8h, 3d or never."))
			return
		}
		if _, err := s.mbx.JSON(r.Context(), "expire", name, lifetime); err != nil {
			s.fail(w, err)
			return
		}
		http.Redirect(w, r, "/envs/"+name, http.StatusSeeOther)
	default:
		http.NotFound(w, r)
	}
}

// testsOf returns the names of tests in a text.
func testsOf(text string) ([]string, *Failure) {
	tests := strings.Fields(strings.ReplaceAll(text, ",", " "))
	for _, test := range tests {
		if !validTests.MatchString(test) {
			return nil, invalid("%q is no name of a test.", test)
		}
	}
	if len(tests) == 0 {
		return nil, invalid("Name at least one test, or choose all smoke tests.")
	}
	return tests, nil
}

func (s *server) confirmDestroy(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("env")
	if !validName.MatchString(name) {
		s.fail(w, invalid("%q is no name of an environment.", name))
		return
	}
	var plan struct {
		VMs             []vm
		Storage, Server string
	}
	if err := s.get(r.Context(), &plan, "destroy", name, "--dry-run"); err != nil {
		s.fail(w, err)
		return
	}
	s.render(w, "destroy", page{Title: "Destroy " + name, Section: "envs", Data: map[string]any{"Name": name, "Plan": plan}})
}

// buildNames returns what --build takes, once each, for simulators or for VMs.
func buildNames(builds []build, simulator bool) []string {
	names := []string{}
	for _, b := range builds {
		if name := b.Name(); (b.Distro == "simulator") == simulator && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	return names
}

// kvmTemplates returns the templates that the forms can use.
func kvmTemplates(names []string) []string {
	return slices.DeleteFunc(names, func(name string) bool { return !strings.HasPrefix(name, "mbxt-kvm-") })
}

func (s *server) newEnv(w http.ResponseWriter, r *http.Request) {
	s.showNew(w, r, map[string]string{"type": "all-in-one", "hosts": "2", "servers": "1", "zone": "advdualzone"}, nil, nil)
}

// plan is what a dry run of deploy says.
type plan struct {
	VMs []struct {
		Name, Template, Repo string
		Roles                []string
		MemoryGB             int `json:"memory_gb"`
	}
	MemoryGB int `json:"memory_gb"`
}

func (s *server) showNew(w http.ResponseWriter, r *http.Request, form map[string]string, checked *plan, failed *Failure) {
	var list listing
	var builds struct{ Builds []build }
	if err := errors.Join(s.get(r.Context(), &list, "list"), s.get(r.Context(), &builds, "builds")); err != nil {
		s.fail(w, err)
		return
	}
	var servers storage
	if err := s.get(r.Context(), &servers, "ext", "list"); err != nil {
		s.fail(w, err)
		return
	}
	s.render(w, "new", page{Title: "New environment", Section: "new", Form: form, Error: failed,
		Data: map[string]any{"Templates": kvmTemplates(list.Templates), "Builds": buildNames(builds.Builds, false), "SimulatorBuilds": buildNames(builds.Builds, true), "Servers": servers.Servers, "Plan": checked}})
}

// formOf returns the named fields of a form.
func formOf(r *http.Request, names ...string) map[string]string {
	form := map[string]string{}
	for _, name := range names {
		form[name] = strings.TrimSpace(r.FormValue(name))
	}
	return form
}

func (s *server) deploy(w http.ResponseWriter, r *http.Request) {
	form := formOf(r, "name", "type", "template", "hosttemplate", "build", "simbuild", "zone", "hosts", "servers", "expires", "storage", "storagesize")
	if !validName.MatchString(form["name"]) {
		s.showNew(w, r, form, nil, invalid("Give it a name with only letters, digits and dashes."))
		return
	}
	args := []string{"deploy", form["name"], "--type=" + form["type"]}
	build := form["build"]
	switch form["type"] {
	case "simulator":
		build = form["simbuild"]
		if build == "" {
			s.showNew(w, r, form, nil, &Failure{Kind: "usage", Message: "A simulator needs a build.", Fix: "make one under Builds, with distribution simulator"})
			return
		}
		args = append(args, "--zone="+form["zone"])
	case "standard":
		hostTemplate := form["hosttemplate"]
		if hostTemplate == "" {
			hostTemplate = form["template"]
		}
		args = append(args, "--hostcount="+form["hosts"], "--mgmt-count="+form["servers"], "--mgmt-template="+form["template"], "--host-template="+hostTemplate)
	default:
		args = append(args, "--host-template="+form["template"])
	}
	if build != "" {
		args = append(args, "--build="+build)
	}
	if form["storage"] != "" && form["type"] != "simulator" {
		args = append(args, "--storage="+form["storage"])
		if form["storagesize"] != "" {
			args = append(args, "--storage-size="+form["storagesize"])
		}
	}
	if form["expires"] != "" {
		args = append(args, "--expires="+form["expires"])
	}
	// So that a mistake shows here, and not only in the log of a job
	var checked plan
	if err := s.get(r.Context(), &checked, append(slices.Clone(args), "--dry-run")...); err != nil {
		s.showNew(w, r, form, nil, failure(err))
		return
	}
	if r.FormValue("check") != "" {
		s.showNew(w, r, form, &checked, nil)
		return
	}
	s.start(w, r, args...)
}

func (s *server) builds(w http.ResponseWriter, r *http.Request) {
	s.showBuilds(w, r, map[string]string{"repo": "apache/cloudstack", "ref": "main", "distro": "debian", "flags": "-DskipTests"}, nil)
}

func (s *server) showBuilds(w http.ResponseWriter, r *http.Request, form map[string]string, failed *Failure) {
	var builds struct{ Builds []build }
	if err := s.get(r.Context(), &builds, "builds"); err != nil {
		s.fail(w, err)
		return
	}
	s.render(w, "builds", page{Title: "Builds", Section: "builds", Form: form, Error: failed, Data: builds.Builds})
}

func (s *server) build(w http.ResponseWriter, r *http.Request) {
	form := formOf(r, "repo", "ref", "distro", "flags", "ci", "cache")
	if form["repo"] == "" || form["ref"] == "" {
		s.showBuilds(w, r, form, invalid("Give a repository and a branch, tag, commit or PR number."))
		return
	}
	args := []string{"package", "--repo=" + form["repo"], "--tag=" + form["ref"], "--distro=" + form["distro"]}
	if form["flags"] != "" {
		args = append(args, "--flags="+form["flags"])
	}
	if form["ci"] != "" && form["distro"] == "simulator" {
		args = append(args, "--ci")
	}
	switch form["cache"] {
	case "refresh":
		args = append(args, "--refresh-cache")
	case "none":
		args = append(args, "--no-cache")
	}
	s.start(w, r, args...)
}

func (s *server) runs(w http.ResponseWriter, r *http.Request) {
	s.showRuns(w, r, map[string]string{"name": "run", "source": "new", "repo": "apache/cloudstack", "flags": "-DskipTests", "type": "all-in-one", "hosts": "2",
		"servers": "1", "zone": "advdualzone", "tests": "test_service_offerings test_vm_life_cycle", "tags": "advanced", "timeout": "2h"}, nil, nil)
}

// runPlan is what a dry run of run says.
type runPlan struct {
	plan
	Builds []string
	Keep   bool
}

func (s *server) showRuns(w http.ResponseWriter, r *http.Request, form map[string]string, checked *runPlan, failed *Failure) {
	var runs struct{ Runs []run }
	var servers storage
	var list listing
	var builds struct{ Builds []build }
	if err := errors.Join(s.get(r.Context(), &runs, "run", "--reports"), s.get(r.Context(), &servers, "ext", "list"), s.get(r.Context(), &list, "list"), s.get(r.Context(), &builds, "builds")); err != nil {
		s.fail(w, err)
		return
	}
	names := buildNames(builds.Builds, false)
	for _, name := range buildNames(builds.Builds, true) {
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	s.render(w, "runs", page{Title: "Runs", Section: "runs", Form: form, Error: failed,
		Data: map[string]any{"Runs": runs.Runs, "Templates": kvmTemplates(list.Templates), "Builds": names, "Servers": servers.Servers, "Plan": checked}})
}

func (s *server) startRun(w http.ResponseWriter, r *http.Request) {
	form := formOf(r, "name", "source", "repo", "ref", "flags", "ci", "build", "type", "template", "hosts", "servers", "zone", "tests", "all", "tags", "timeout", "keep", "storage", "storagesize")
	args := []string{"run", "--name=" + form["name"], "--type=" + form["type"]}
	if form["source"] == "old" {
		args = append(args, "--build="+form["build"])
	} else {
		args = append(args, "--repo="+form["repo"], "--tag="+form["ref"], "--flags="+form["flags"])
		if form["ci"] != "" && form["type"] == "simulator" {
			args = append(args, "--ci")
		}
	}
	switch form["type"] {
	case "simulator":
		args = append(args, "--zone="+form["zone"])
	case "standard":
		args = append(args, "--hostcount="+form["hosts"], "--mgmt-count="+form["servers"])
		fallthrough
	default:
		args = append(args, "--template="+form["template"])
	}
	if form["storage"] != "" && form["type"] != "simulator" {
		args = append(args, "--storage="+form["storage"])
		if form["storagesize"] != "" {
			args = append(args, "--storage-size="+form["storagesize"])
		}
	}
	args = append(args, "--tags="+form["tags"], "--timeout="+form["timeout"])
	if form["keep"] != "" {
		args = append(args, "--keep")
	}
	if form["all"] != "" {
		args = append(args, "--all")
	} else {
		tests, failed := testsOf(form["tests"])
		if failed != nil {
			s.showRuns(w, r, form, nil, failed)
			return
		}
		args = append(args, tests...)
	}
	var checked runPlan
	if err := s.get(r.Context(), &checked, append(slices.Clone(args), "--dry-run")...); err != nil {
		s.showRuns(w, r, form, nil, failure(err))
		return
	}
	if r.FormValue("check") != "" {
		s.showRuns(w, r, form, &checked, nil)
		return
	}
	s.start(w, r, args...)
}

func (s *server) run(w http.ResponseWriter, r *http.Request) {
	var runs struct{ Runs []run }
	if err := s.get(r.Context(), &runs, "run", "--reports"); err != nil {
		s.fail(w, err)
		return
	}
	for _, found := range runs.Runs {
		if found.ID() == r.PathValue("id") {
			s.render(w, "run", page{Title: "Run " + found.Name, Section: "runs", Data: found})
			return
		}
	}
	s.fail(w, &Failure{Kind: "not_found", Message: fmt.Sprintf("There is no run %q.", r.PathValue("id"))})
}

func (s *server) storage(w http.ResponseWriter, r *http.Request) {
	var all storage
	if err := s.get(r.Context(), &all, "ext", "list"); err != nil {
		s.fail(w, err)
		return
	}
	list, err := s.list(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	envs := []string{}
	for _, e := range list.Envs {
		if e.Storage == "" && e.Hypervisor == "kvm" && e.Running() {
			envs = append(envs, e.Name)
		}
	}
	s.render(w, "storage", page{Title: "Storage", Section: "storage", Data: map[string]any{"Servers": all.Servers, "Extensions": all.Extensions, "Envs": envs}})
}

func (s *server) changeStorage(w http.ResponseWriter, r *http.Request) {
	extension, action := r.PathValue("extension"), r.PathValue("action")
	var all storage
	if err := s.get(r.Context(), &all, "ext", "list"); err != nil {
		s.fail(w, err)
		return
	}
	options := []option{}
	found := false
	for _, e := range all.Extensions {
		if e.Name != extension {
			continue
		}
		switch {
		case action == "create" && e.Create != nil:
			options, found = *e.Create, true
		case action == "connect" && e.Connect != nil:
			options, found = *e.Connect, true
		case action == "start", action == "stop", action == "remove", action == "attach":
			found = true
		}
	}
	if !found {
		s.fail(w, invalid("%s has no action %q.", extension, action))
		return
	}
	args := []string{extension, action, "--name=" + r.FormValue("name")}
	for _, o := range options {
		if value := strings.TrimSpace(r.FormValue("option-" + o.Name)); value != "" {
			args = append(args, "--"+o.Name+"="+value)
		}
	}
	if action == "attach" {
		env := r.FormValue("env")
		if !validName.MatchString(env) {
			s.fail(w, invalid("%q is no name of an environment.", env))
			return
		}
		if size := r.FormValue("storagesize"); size != "" {
			args = append(args, "--storage-size="+size)
		}
		args = append(args, env)
	}
	if action == "connect" {
		address := r.FormValue("address")
		if !validName.MatchString(address) {
			s.fail(w, invalid("%q is no address.", address))
			return
		}
		args = append(args, address)
	}
	s.start(w, r, args...)
}

func (s *server) jobs(w http.ResponseWriter, r *http.Request) {
	jobs, err := s.jobList(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	s.render(w, "jobs", page{Title: "Jobs", Section: "jobs", Data: jobs})
}

func (s *server) job(w http.ResponseWriter, r *http.Request) {
	var j job
	if id := r.PathValue("id"); !validName.MatchString(id) {
		s.fail(w, &Failure{Kind: "not_found", Message: fmt.Sprintf("There is no job %q.", id)})
		return
	} else if err := s.get(r.Context(), &j, "job", "status", id); err != nil {
		s.fail(w, err)
		return
	}
	data := map[string]any{"Job": j, "Env": s.envOfJob(r.Context(), j)}
	s.render(w, "job", page{Title: strings.Join(j.Command, " "), Section: "jobs", Data: data})
}

// envOfJob returns the name of the environment that a job is about, if that exists.
func (s *server) envOfJob(ctx context.Context, j job) string {
	var actions struct{ Actions []action }
	if len(j.Command) == 0 || s.get(ctx, &actions, "history", "--last", "200") != nil {
		return ""
	}
	name := ""
	for _, a := range actions.Actions {
		// A job starts its command at once
		if a.Env != "" && slices.Equal(a.Command, j.Command) && a.Time.Sub(j.Started).Abs() < 5*time.Second {
			name = a.Env
		}
	}
	if name == "" && len(j.Command) > 1 {
		name = j.Command[1]
	}
	var list listing
	if s.get(ctx, &list, "list") != nil || !slices.ContainsFunc(list.Envs, func(e env) bool { return e.Name == name }) {
		return ""
	}
	return name
}

// flusher sends each part of a log at once.
type flusher struct {
	w       io.Writer
	control *http.ResponseController
}

func (f flusher) Write(data []byte) (int, error) {
	n, err := f.w.Write(data)
	if err == nil {
		err = f.control.Flush()
	}
	return n, err
}

// jobLog sends the log of a job, until the job ends when follow is set.
func (s *server) jobLog(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !validName.MatchString(id) {
		http.NotFound(w, r)
		return
	}
	args := []string{"job", "logs", id}
	if r.FormValue("follow") != "" {
		args = append(args, "--follow")
	}
	if tail, err := strconv.Atoi(r.FormValue("tail")); err == nil && tail >= 0 {
		args = append(args, "--tail="+strconv.Itoa(tail))
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	out := flusher{w, http.NewResponseController(w)}
	if err := s.mbx.Stream(r.Context(), out, args...); err != nil && r.Context().Err() == nil {
		fmt.Fprintf(out, "\nThe log could not be read: %v\n", err)
	}
}

func (s *server) cancelJob(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !validName.MatchString(id) {
		http.NotFound(w, r)
		return
	}
	// It waits until the job has cleaned up, also when the browser does not
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 3*time.Minute)
	defer cancel()
	if _, err := s.mbx.JSON(ctx, "job", "cancel", id); err != nil {
		s.fail(w, err)
		return
	}
	http.Redirect(w, r, "/jobs/"+id, http.StatusSeeOther)
}

func (s *server) addresses(w http.ResponseWriter, r *http.Request) {
	s.showAddresses(w, r, map[string]string{}, nil)
}

func (s *server) showAddresses(w http.ResponseWriter, r *http.Request, form map[string]string, failed *Failure) {
	var reserved struct{ Reservations []reservation }
	if err := s.get(r.Context(), &reserved, "ip", "list"); err != nil {
		s.fail(w, err)
		return
	}
	s.render(w, "addresses", page{Title: "Reserved addresses", Section: "addresses", Form: form, Error: failed, Data: reserved.Reservations})
}

func (s *server) reserve(w http.ResponseWriter, r *http.Request) {
	form := formOf(r, "name", "ip", "mac")
	if !validName.MatchString(form["name"]) {
		s.showAddresses(w, r, form, invalid("Give a name with only lowercase letters, digits and dashes."))
		return
	}
	args := []string{"ip", "reserve", form["name"]}
	for _, option := range []string{"ip", "mac"} {
		if form[option] != "" {
			args = append(args, "--"+option+"="+form[option])
		}
	}
	if _, err := s.mbx.JSON(r.Context(), args...); err != nil {
		s.showAddresses(w, r, form, failure(err))
		return
	}
	http.Redirect(w, r, "/addresses", http.StatusSeeOther)
}

func (s *server) release(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !validName.MatchString(name) {
		http.NotFound(w, r)
		return
	}
	if _, err := s.mbx.JSON(r.Context(), "ip", "release", name); err != nil {
		s.fail(w, err)
		return
	}
	http.Redirect(w, r, "/addresses", http.StatusSeeOther)
}

func (s *server) history(w http.ResponseWriter, r *http.Request) {
	var actions struct{ Actions []action }
	if err := s.get(r.Context(), &actions, "history", "--last", "200"); err != nil {
		s.fail(w, err)
		return
	}
	slices.Reverse(actions.Actions)
	s.render(w, "history", page{Title: "History", Section: "history", Data: actions.Actions})
}

var functions = template.FuncMap{
	"command": func(command []string) string { return "mbx " + strings.Join(command, " ") },
	"time":    func(t time.Time) string { return t.Local().Format("2 Jan 15:04") },
	"took": func(from time.Time, to *time.Time) string {
		if to == nil {
			return time.Since(from).Truncate(time.Second).String()
		}
		return to.Sub(from).String()
	},
	"seconds": func(n float64) string { return (time.Duration(n) * time.Second).String() },
	"short":   func(commit string) string { return commit[:min(8, len(commit))] },
	"join":    func(words []string) string { return strings.Join(words, ", ") },
	// dict gives a part of a page several values
	"dict": func(pairs ...any) map[string]any {
		values := map[string]any{}
		for i := 0; i+1 < len(pairs); i += 2 {
			values[fmt.Sprint(pairs[i])] = pairs[i+1]
		}
		return values
	},
}
