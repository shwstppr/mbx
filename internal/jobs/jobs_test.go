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

package jobs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/shapeblue/mbx/internal/errkind"
)

// The test program is also the supervisor, as mbx itself is in real use.
func TestMain(m *testing.M) {
	if dir := os.Getenv("TEST_JOBS_DIR"); dir != "" {
		killDelay = time.Second
		if err := (Store{Dir: dir}).Supervise(os.Args[1], "bash"); err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func start(t *testing.T, script string, args ...string) (Store, Job) {
	t.Helper()
	store := Store{Dir: t.TempDir()}
	t.Setenv("TEST_JOBS_DIR", store.Dir)
	job, err := store.Start("me", append([]string{"-c", script}, args...), []string{os.Args[0]})
	if err != nil {
		t.Fatal(err)
	}
	return store, job
}

func wait(t *testing.T, store Store, id string) Job {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	job, err := store.Wait(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	return job
}

func TestResults(t *testing.T) {
	for script, want := range map[string]struct {
		state string
		code  int
	}{"echo out; echo err >&2": {Succeeded, 0}, "echo out; echo err >&2; exit 7": {Failed, 7}} {
		store, job := start(t, script)
		got := wait(t, store, job.ID)
		if got.State != want.state || got.ExitCode == nil || *got.ExitCode != want.code || got.Finished == nil {
			t.Errorf("%s: got %+v", script, got)
		}
		var log bytes.Buffer
		if err := store.Logs(context.Background(), job.ID, false, -1, &log); err != nil || log.String() != "out\nerr\n" {
			t.Errorf("%s: got log %q, %v", script, log.String(), err)
		}
	}
}

func TestFollowSeesAllOutput(t *testing.T) {
	store, job := start(t, "for i in 1 2 3; do echo $i; sleep 0.4; done; echo end")
	var log bytes.Buffer
	if err := store.Logs(context.Background(), job.ID, true, -1, &log); err != nil || log.String() != "1\n2\n3\nend\n" {
		t.Errorf("got %q, %v", log.String(), err)
	}
}

func TestCancelLetsTheCommandCleanUp(t *testing.T) {
	store, job := start(t, "trap 'echo cleaned; exit 130' TERM; echo ready; sleep 30")
	waitForLog(t, store, job.ID, "ready")
	if _, err := store.Cancel(job.ID); err != nil {
		t.Fatal(err)
	}
	if got := wait(t, store, job.ID); got.State != Cancelled {
		t.Errorf("got %+v", got)
	}
	waitForLog(t, store, job.ID, "cleaned")
	if _, err := store.Cancel(job.ID); !errors.Is(err, errkind.ErrConflict) {
		t.Errorf("cancelling twice: got %v", err)
	}
}

func TestCancelKillsStubbornCommands(t *testing.T) {
	store, job := start(t, "trap '' TERM; echo ready; while true; do sleep 0.1; done")
	waitForLog(t, store, job.ID, "ready")
	if _, err := store.Cancel(job.ID); err != nil {
		t.Fatal(err)
	}
	if got := wait(t, store, job.ID); got.State != Cancelled {
		t.Errorf("got %+v", got)
	}
}

func TestLostJob(t *testing.T) {
	// The command kills its supervisor
	store, job := start(t, "kill -KILL $PPID")
	if got := wait(t, store, job.ID); got.State != Lost {
		t.Errorf("got %+v", got)
	}
}

func TestProcessesLeftBehindDoNotKeepAJobRunning(t *testing.T) {
	store, job := start(t, "sleep 5 >/dev/null 2>&1 & echo done")
	if got := wait(t, store, job.ID); got.State != Succeeded || time.Since(job.Started) > 4*time.Second {
		t.Errorf("got %+v after %v", got, time.Since(job.Started))
	}
}

func TestTokenIsNotStored(t *testing.T) {
	store, job := start(t, `echo "${#1} ${#2}"`, "x", "--github-token", "my-secret", "--github-token=my-secret")
	wait(t, store, job.ID)
	waitForLog(t, store, job.ID, "14 9") // the command still gets it
	err := filepath.WalkDir(store.Dir, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		if strings.Contains(string(data), "my-secret") {
			t.Errorf("%s has the token", path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestListAndUnknownJobs(t *testing.T) {
	if jobs, err := (Store{Dir: "/does/not/exist"}).List(); err != nil || len(jobs) != 0 {
		t.Errorf("got %v, %v", jobs, err)
	}
	store, job := start(t, "true")
	wait(t, store, job.ID)
	if jobs, err := store.List(); err != nil || len(jobs) != 1 || jobs[0].ID != job.ID {
		t.Errorf("got %v, %v", jobs, err)
	}
	for _, id := range []string{"", "..", "20270101-000000-abcdef"} {
		if _, err := store.Get(id); !errors.Is(err, errkind.ErrNotFound) {
			t.Errorf("%q: got %v", id, err)
		}
	}
}

func waitForLog(t *testing.T, store Store, id, text string) {
	t.Helper()
	var log bytes.Buffer
	for range 100 {
		log.Reset()
		if err := store.Logs(context.Background(), id, false, -1, &log); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(log.String(), text) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("%q is not in the log: %q", text, log.String())
}

func TestSeekLines(t *testing.T) {
	long := strings.Repeat("x", 70*1024) // more than is read at once
	for _, test := range []struct {
		content string
		n       int
		want    string
	}{
		{"a\nb\nc\n", 2, "b\nc\n"}, {"a\nb\nc", 2, "b\nc"}, {"a\nb\n", 2, "a\nb\n"}, {"a\nb\n", 9, "a\nb\n"},
		{"a\n", 0, ""}, {"", 3, ""}, {"\n\n", 1, "\n"}, {"a\n" + long + "\nb\n", 2, long + "\nb\n"},
	} {
		path := filepath.Join(t.TempDir(), "log")
		if err := os.WriteFile(path, []byte(test.content), 0o644); err != nil {
			t.Fatal(err)
		}
		file, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := seekLines(file, test.n); err != nil {
			t.Error(err)
		}
		if got, _ := io.ReadAll(file); string(got) != test.want {
			t.Errorf("last %d lines of %.20q: got %.20q", test.n, test.content, got)
		}
		file.Close()
	}
}
