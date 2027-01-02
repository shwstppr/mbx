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

// Package jobs runs mbx commands in the background.
//
// Each job has a directory with its state, log and lock. A supervisor process runs
// the command and holds the lock until it has written the result, so a job that is
// marked as running but not locked has lost its supervisor, such as in a reboot.
// Cancelling creates a file that the supervisor watches for, so no process IDs,
// which can be reused, are needed.
package jobs

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/shapeblue/mbx/internal/errkind"
	"github.com/shapeblue/mbx/internal/state"
)

// States of a job.
const (
	Running   = "running"
	Succeeded = "succeeded"
	Failed    = "failed"
	Cancelled = "cancelled"
	// Lost means that the job was stopped from outside, such as by a reboot.
	Lost = "lost"
)

const (
	jobFile    = "job.json"
	logFile    = "log"
	lockFile   = "lock"
	cancelFile = "cancel"

	pollInterval = 300 * time.Millisecond
)

// killDelay is how long a cancelled command has to clean up.
var killDelay = 2 * time.Minute

// Job is a command that runs or ran in the background.
type Job struct {
	ID       string     `json:"id"`
	Command  []string   `json:"command"`
	Owner    string     `json:"owner,omitempty"`
	State    string     `json:"state"`
	ExitCode *int       `json:"exit_code,omitempty"`
	Error    string     `json:"error,omitempty"`
	Started  time.Time  `json:"started"`
	Finished *time.Time `json:"finished,omitempty"`
	Log      string     `json:"log"`
}

// Store has the jobs in a directory.
type Store struct {
	Dir string
}

var validID = regexp.MustCompile(`^[0-9]{8}-[0-9]{6}-[0-9a-f]{6}$`)

func (s Store) path(id, file string) string {
	return filepath.Join(s.Dir, id, file)
}

// Start runs args in the background. The supervisor is the program in supervisor,
// called with the job ID added. It must call Supervise. Owner is who runs it.
func (s Store) Start(owner string, args, supervisor []string) (Job, error) {
	random := make([]byte, 3)
	if _, err := rand.Read(random); err != nil {
		return Job{}, err
	}
	now := time.Now().UTC().Truncate(time.Second)
	id := now.Format("20060102-150405-") + hex.EncodeToString(random)
	if err := os.MkdirAll(filepath.Join(s.Dir, id), 0o775); err != nil {
		return Job{}, err
	}
	job := Job{ID: id, Command: Redact(args), Owner: owner, State: Running, Started: now, Log: s.path(id, logFile)}

	lock, err := os.OpenFile(s.path(id, lockFile), os.O_CREATE|os.O_RDWR, 0o664)
	if err != nil {
		return Job{}, err
	}
	defer lock.Close()
	// The supervisor inherits the lock, so there is no moment without it
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return Job{}, err
	}
	log, err := os.OpenFile(job.Log, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o664)
	if err != nil {
		return Job{}, err
	}
	defer log.Close()
	if err := state.WriteJSON(s.path(id, jobFile), job); err != nil {
		return Job{}, err
	}

	cmd := exec.Command(supervisor[0], append(slices.Clone(supervisor[1:]), id)...)
	cmd.Stdout, cmd.Stderr = log, log
	cmd.ExtraFiles = []*os.File{lock}
	// In its own session it outlives the terminal, and nothing in it can ask for a password
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	// The arguments can have a token, so they are not passed in the command line or a file
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return Job{}, err
	}
	if err := cmd.Start(); err != nil {
		os.RemoveAll(filepath.Join(s.Dir, id))
		return Job{}, err
	}
	err = json.NewEncoder(stdin).Encode(args)
	return job, errors.Join(err, stdin.Close(), cmd.Process.Release())
}

// Supervise runs the command of a job that Start made, as arguments to program.
func (s Store) Supervise(id, program string) error {
	// Commands must not inherit the lock, or what they leave running would hold it
	syscall.CloseOnExec(3)
	lock := os.NewFile(3, lockFile)
	if lock == nil {
		return errors.New("a supervisor can only be started by mbx")
	}
	defer lock.Close()
	job, err := s.read(id)
	if err != nil {
		return err
	}
	var args []string
	if err := json.NewDecoder(os.Stdin).Decode(&args); err != nil {
		return err
	}

	cmd := exec.Command(program, args...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cancelled, err := s.runCancellable(id, cmd)

	now := time.Now().UTC().Truncate(time.Second)
	job.Finished = &now
	if cmd.ProcessState != nil {
		code := cmd.ProcessState.ExitCode()
		job.ExitCode = &code
	}
	switch {
	case err == nil:
		job.State = Succeeded
	case cancelled:
		job.State = Cancelled
	default:
		job.State, job.Error = Failed, err.Error()
	}
	return state.WriteJSON(s.path(id, jobFile), job)
}

// runCancellable runs a command, and stops it and its children if the job is cancelled.
func (s Store) runCancellable(id string, cmd *exec.Cmd) (cancelled bool, err error) {
	if err := cmd.Start(); err != nil {
		return false, err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	tick := time.NewTicker(pollInterval)
	defer tick.Stop()
	var kill <-chan time.Time
	for {
		select {
		case err := <-done:
			return cancelled, err
		case <-kill:
			syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		case <-tick.C:
			if _, err := os.Stat(s.path(id, cancelFile)); err == nil && !cancelled {
				cancelled = true
				syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
				kill = time.After(killDelay)
			}
		}
	}
}

// Get returns a job.
func (s Store) Get(id string) (Job, error) {
	job, err := s.read(id)
	if err != nil || job.State != Running {
		return job, err
	}
	locked, err := s.locked(id)
	if err != nil || locked {
		return job, err
	}
	// It may have finished between reading the state and checking the lock
	if job, err = s.read(id); err == nil && job.State == Running {
		job.State = Lost
	}
	return job, err
}

func (s Store) read(id string) (Job, error) {
	if !validID.MatchString(id) {
		return Job{}, fmt.Errorf("%w: job %q", errkind.ErrNotFound, id)
	}
	data, err := os.ReadFile(s.path(id, jobFile))
	if errors.Is(err, fs.ErrNotExist) {
		return Job{}, fmt.Errorf("%w: job %q", errkind.ErrNotFound, id)
	}
	if err != nil {
		return Job{}, err
	}
	var job Job
	if err := json.Unmarshal(data, &job); err != nil {
		return Job{}, fmt.Errorf("job %s: reading %s: %w", id, jobFile, err)
	}
	return job, nil
}

func (s Store) locked(id string) (bool, error) {
	lock, err := os.Open(s.path(id, lockFile))
	if err != nil {
		return false, err
	}
	defer lock.Close()
	err = syscall.Flock(int(lock.Fd()), syscall.LOCK_SH|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return true, nil
	}
	return false, err
}

// List returns all jobs, oldest first.
func (s Store) List() ([]Job, error) {
	entries, err := os.ReadDir(s.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return []Job{}, nil
	}
	if err != nil {
		return nil, err
	}
	jobs := []Job{}
	for _, entry := range entries {
		job, err := s.Get(entry.Name())
		if errors.Is(err, errkind.ErrNotFound) {
			continue // not a job, or one that is just being made
		}
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, job)
	}
	return jobs, nil
}

// Cancel asks a job to stop. Use Wait to know when it has.
func (s Store) Cancel(id string) (Job, error) {
	job, err := s.Get(id)
	if err != nil {
		return job, err
	}
	if job.State != Running {
		return job, fmt.Errorf("%w: job %s is not running, it has %s", errkind.ErrConflict, id, job.State)
	}
	return job, os.WriteFile(s.path(id, cancelFile), nil, 0o664)
}

// Wait returns the job when it is no longer running.
func (s Store) Wait(ctx context.Context, id string) (Job, error) {
	for {
		job, err := s.Get(id)
		if err != nil || job.State != Running {
			return job, err
		}
		select {
		case <-ctx.Done():
			return job, ctx.Err()
		case <-time.After(pollInterval):
		}
	}
}

// Logs copies the log of a job to w, or only its last lines if tail is not negative.
// With follow it goes on until the job ends.
func (s Store) Logs(ctx context.Context, id string, follow bool, tail int, w io.Writer) error {
	if _, err := s.Get(id); err != nil {
		return err
	}
	log, err := os.Open(s.path(id, logFile))
	if err != nil {
		return err
	}
	defer log.Close()
	if tail >= 0 {
		if err := seekLines(log, tail); err != nil {
			return err
		}
	}
	for {
		// Checked before copying, so that the last lines are not missed
		job, err := s.Get(id)
		if err != nil {
			return err
		}
		if _, err := io.Copy(w, log); err != nil {
			return err
		}
		if !follow || job.State != Running {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(pollInterval):
		}
	}
}

// seekLines moves to the start of the last n lines of a file.
func seekLines(file *os.File, n int) error {
	end, err := file.Seek(0, io.SeekEnd)
	if err != nil {
		return err
	}
	if n == 0 {
		return nil
	}
	block := make([]byte, 64*1024)
	last := end - 1 // the newline there ends the last line, and starts no other
	for start := end; start > 0; {
		size := min(start, int64(len(block)))
		start -= size
		if _, err := file.ReadAt(block[:size], start); err != nil {
			return err
		}
		for i := size - 1; i >= 0; i-- {
			if block[i] != '\n' || start+i == last {
				continue
			}
			if n--; n == 0 {
				_, err := file.Seek(start+i+1, io.SeekStart)
				return err
			}
		}
	}
	_, err = file.Seek(0, io.SeekStart)
	return err
}

// Redact hides the values of arguments that are secrets.
func Redact(args []string) []string {
	const flag, hidden = "--github-token", "***"
	args = slices.Clone(args)
	for i, arg := range args {
		if arg == flag && i+1 < len(args) {
			args[i+1] = hidden
		} else if strings.HasPrefix(arg, flag+"=") {
			args[i] = flag + "=" + hidden
		}
	}
	return args
}
