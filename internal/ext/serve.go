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

package ext

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/shapeblue/mbx/internal/errkind"
)

// Handler answers requests. It is an extension in Go.
type Handler interface {
	Info() Info
	Answer(ctx context.Context, request Request) (Answer, error)
}

// Main runs an extension, and returns its exit code.
func Main(handler Handler) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return serve(ctx, handler, os.Stdin, os.Stdout)
}

func serve(ctx context.Context, handler Handler, in io.Reader, out io.Writer) int {
	var request Request
	err := json.NewDecoder(in).Decode(&request)
	if err == nil && request.Format != Format {
		err = errors.New("this extension is for another version of mbx")
	}
	var result any
	if err == nil && request.Action == ActionInfo {
		info := handler.Info()
		info.Format = Format
		result = info
	} else {
		answer := Answer{}
		if err == nil {
			answer, err = handler.Answer(ctx, request)
		}
		if err != nil {
			_, fix := errkind.Details(err)
			answer = Answer{Error: err.Error(), Fix: fix}
		}
		result = answer
	}
	if encodeErr := json.NewEncoder(out).Encode(result); encodeErr != nil || err != nil {
		return 1
	}
	return 0
}
