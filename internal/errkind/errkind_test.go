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

package errkind

import (
	"errors"
	"fmt"
	"testing"
)

func TestDetails(t *testing.T) {
	inner := AtStep(fmt.Errorf("%w: x", ErrConflict), "start VM")
	err := fmt.Errorf("outer: %w", WithFix(AtStep(WithFix(inner, "inner fix"), "deploy"), "fix"))
	if step, fix := Details(err); step != "start VM" || fix != "fix" {
		t.Errorf("got %q, %q", step, fix)
	}
	if !errors.Is(err, ErrConflict) || err.Error() != "outer: conflict: x" {
		t.Errorf("got %v", err)
	}
	if step, fix := Details(errors.New("x")); step != "" || fix != "" || AtStep(nil, "x") != nil || WithFix(nil, "x") != nil {
		t.Error("a plain error must have no details")
	}
}
