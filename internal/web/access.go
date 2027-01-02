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
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// Key returns the access key in a file, and makes one when there is none. Other users of
// this machine can reach the port too, and only the key keeps them out.
func Key(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err == nil {
		key := strings.TrimSpace(string(data))
		if len(key) < 32 {
			return "", fmt.Errorf("%s has no valid key, delete it to get a new one", path)
		}
		return key, nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	random := make([]byte, 24)
	if _, err := rand.Read(random); err != nil {
		return "", err
	}
	key := hex.EncodeToString(random)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return Key(path) // another one was just faster
	}
	if err != nil {
		return "", err
	}
	_, err = file.WriteString(key + "\n")
	return key, errors.Join(err, file.Close())
}

// guard lets only requests through that have the key and are for this server.
func (s *server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		header := w.Header()
		header.Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; script-src 'self'; connect-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
		header.Set("X-Content-Type-Options", "nosniff")
		header.Set("Referrer-Policy", "no-referrer")
		header.Set("Cache-Control", "no-store")
		// Another name can be one of a web site that points to this machine
		if !s.hosts[r.Host] {
			http.Error(w, "mbx-web is only for this machine, use the address that it prints", http.StatusForbidden)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/static/") {
			next.ServeHTTP(w, r)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead && !sameOrigin(r) {
			http.Error(w, "this request is from another web site", http.StatusForbidden)
			return
		}
		if key := r.URL.Query().Get("key"); key != "" && s.isKey(key) && r.Method == http.MethodGet {
			http.SetCookie(w, &http.Cookie{Name: s.cookie, Value: key, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: 90 * 24 * 3600})
			// Without the key, which must not stay in the history of the browser. The path
			// starts with one slash, as two would be another server.
			http.Redirect(w, r, "/"+strings.TrimLeft(r.URL.EscapedPath(), "/\\"), http.StatusSeeOther)
			return
		}
		cookie, err := r.Cookie(s.cookie)
		bearer, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if (err != nil || !s.isKey(cookie.Value)) && !s.isKey(bearer) {
			if strings.HasPrefix(r.URL.Path, "/api/") {
				writeFailure(w, http.StatusUnauthorized, &Failure{Kind: "unauthorized", Message: "the access key is missing or wrong"})
				return
			}
			w.WriteHeader(http.StatusUnauthorized)
			s.render(w, "locked", page{Title: "Locked"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *server) isKey(key string) bool {
	return subtle.ConstantTimeCompare([]byte(key), []byte(s.key)) == 1
}

// sameOrigin returns false when a page of another site sent the request. Programs that
// are no browser send none of these headers.
func sameOrigin(r *http.Request) bool {
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" {
		return false
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	parsed, err := url.Parse(origin)
	return err == nil && parsed.Host == r.Host
}
