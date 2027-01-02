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

// Package errkind has the kinds of errors that callers of mbx can act on. Wrap one
// with %w to give an error that kind.
package errkind

import "errors"

var (
	// ErrUsage means that the command was called in a wrong way.
	ErrUsage = errors.New("usage error")
	// ErrNotFound means that the named environment, job or other item does not exist.
	ErrNotFound = errors.New("not found")
	// ErrConflict means that the current state of something does not allow the operation.
	ErrConflict = errors.New("conflict")
	// ErrDenied means that an agent may not do this.
	ErrDenied = errors.New("not allowed")
	// ErrApproval means that an agent may do this only after a person approves it.
	ErrApproval = errors.New("approval needed")
)

// Detail tells more about an error than its message. Use AtStep and WithFix to add it.
type Detail struct {
	Err error
	// Step is what was being done, and Fix a command or action that can help.
	Step, Fix string
}

func (d *Detail) Error() string { return d.Err.Error() }

func (d *Detail) Unwrap() error { return d.Err }

// AtStep says what was being done when err happened. It returns nil for no error.
func AtStep(err error, step string) error {
	if err == nil {
		return nil
	}
	return &Detail{Err: err, Step: step}
}

// WithFix says what can be done about err. It returns nil for no error.
func WithFix(err error, fix string) error {
	if err == nil {
		return nil
	}
	return &Detail{Err: err, Fix: fix}
}

// Details returns the innermost step and the outermost fix of an error, which are the
// most precise ones. They are empty when it has none.
func Details(err error) (step, fix string) {
	var detail *Detail
	for errors.As(err, &detail) {
		if detail.Step != "" {
			step = detail.Step
		}
		if fix == "" {
			fix = detail.Fix
		}
		err = detail.Err
	}
	return step, fix
}
