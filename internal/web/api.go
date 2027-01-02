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
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
)

// jobCommands can be started with the API. The others need a terminal or change the
// access of agents.
var jobCommands = []string{"package", "deploy", "dev", "launch", "test", "run", "upgrade", "start", "stop", "destroy", "cleanup"}

// addAPI adds the API, which has the JSON documents of mbx as they are.
func (s *server) addAPI(mux *http.ServeMux) {
	for path, args := range map[string][]string{"envs": {"list"}, "builds": {"builds"}, "jobs": {"job", "list"},
		"addresses": {"ip", "list"}, "history": {"history", "--last=200"}, "requests": {"approve"}, "runs": {"run", "--reports"}, "storage": {"ext", "list"}, "network": {"network"}} {
		mux.HandleFunc("GET /api/"+path, func(w http.ResponseWriter, r *http.Request) { s.api(w, r, http.StatusOK, args...) })
	}
	mux.HandleFunc("GET /api/jobs/{id}", func(w http.ResponseWriter, r *http.Request) {
		if id := r.PathValue("id"); validName.MatchString(id) {
			s.api(w, r, http.StatusOK, "job", "status", id)
			return
		}
		writeFailure(w, http.StatusNotFound, &Failure{Kind: "not_found", Message: "no such job"})
	})
	mux.HandleFunc("GET /api/jobs/{id}/log", s.jobLog)
	mux.HandleFunc("GET /api/envs/{env}/reports", func(w http.ResponseWriter, r *http.Request) {
		if name := r.PathValue("env"); validName.MatchString(name) {
			s.api(w, r, http.StatusOK, "test", name, "--reports")
			return
		}
		writeFailure(w, http.StatusNotFound, &Failure{Kind: "not_found", Message: "no such environment"})
	})
	mux.HandleFunc("POST /api/jobs", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Command []string `json:"command"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&body); err != nil {
			writeFailure(w, http.StatusBadRequest, &Failure{Kind: "usage", Message: fmt.Sprintf("the body must be like {\"command\": [\"stop\", \"<environment>\"]}: %v", err)})
			return
		}
		if len(body.Command) == 0 || !slices.Contains(jobCommands, body.Command[0]) {
			writeFailure(w, http.StatusBadRequest, &Failure{Kind: "usage", Message: fmt.Sprintf("command must be one of %v", jobCommands)})
			return
		}
		s.api(w, r, http.StatusAccepted, append([]string{"--background"}, body.Command...)...)
	})
}

func (s *server) api(w http.ResponseWriter, r *http.Request, status int, args ...string) {
	data, err := s.mbx.JSON(r.Context(), args...)
	if err != nil {
		f := failure(err)
		writeFailure(w, statusOf(f), f)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	w.Write(data)
}

func writeFailure(w http.ResponseWriter, status int, f *Failure) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]any{"format": 1, "error": f})
}
