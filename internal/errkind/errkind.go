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
)
