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

package core

import (
	"bytes"
	"context"
	"crypto/sha512"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/shapeblue/mbx/internal/infra"
)

// systemVMDir is where the management server looks for system VM templates. It
// registers the ones that it finds there when the first secondary storage is added.
const systemVMDir = "/usr/share/cloudstack-management/templates/systemvm/"

// systemVMTemplate is a template that a version of CloudStack needs.
type systemVMTemplate struct {
	file     string
	url      string
	checksum string // SHA-512
}

// seedSystemVMTemplate gives the management server the template that it needs for
// KVM. The packages say which one that is, and usually do not include it.
func (c *Core) seedSystemVMTemplate(ctx context.Context, output io.Writer, host string) error {
	ssh := infra.SSH(host, "cat", systemVMDir+"metadata.ini")
	metadata := new(bytes.Buffer)
	ssh.Output = metadata
	if err := c.runner.Run(ctx, ssh); err != nil {
		return fmt.Errorf("reading which system VM template is needed: %w", err)
	}
	template, err := parseSystemVMMetadata(metadata.String())
	if err != nil {
		return err
	}
	path, err := c.downloadTemplate(ctx, template)
	if err != nil {
		return fmt.Errorf("system VM template: %w", err)
	}
	c.logf("Copying %s to the management server", template.file)
	scp := infra.SCP(host, systemVMDir, path)
	scp.Output = output
	return c.runner.Run(ctx, scp)
}

// parseSystemVMMetadata finds the KVM template in the metadata.ini of the packages.
// Versions that support only one architecture have no architecture in the section.
func parseSystemVMMetadata(metadata string) (systemVMTemplate, error) {
	sections, section := map[string]map[string]string{}, ""
	for _, line := range strings.Split(metadata, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = strings.Trim(line, "[]")
			sections[section] = map[string]string{}
		} else if key, value, ok := strings.Cut(line, "="); ok && section != "" {
			sections[section][strings.TrimSpace(key)] = strings.TrimSpace(value)
		}
	}
	for _, name := range []string{"kvm-x86_64", "kvm"} {
		values := sections[name]
		t := systemVMTemplate{url: values["downloadurl"], checksum: values["checksum"], file: values["filename"]}
		if t.file == "" {
			t.file = t.url[strings.LastIndex(t.url, "/")+1:]
		}
		if t.url != "" && t.checksum != "" && t.file == filepath.Base(t.file) {
			return t, nil
		}
	}
	return systemVMTemplate{}, fmt.Errorf("the packages do not say which system VM template KVM needs")
}

// downloadTemplate returns the path of a template, which is downloaded only once.
func (c *Core) downloadTemplate(ctx context.Context, template systemVMTemplate) (string, error) {
	dir := c.cacheDir
	if dir == "" {
		base, err := os.UserCacheDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(base, "mbx", "systemvm")
	}
	path := filepath.Join(dir, template.file)
	if file, err := os.Open(path); err == nil {
		defer file.Close()
		hash := sha512.New()
		// Released templates are sometimes replaced, then the checksum differs
		if _, err := io.Copy(hash, file); err == nil && hex.EncodeToString(hash.Sum(nil)) == template.checksum {
			return path, nil
		}
	}

	c.logf("Downloading %s", template.url)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, template.url, nil)
	if err != nil {
		return "", err
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("downloading %s: %s", template.url, response.Status)
	}
	temp, err := os.CreateTemp(dir, ".download-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(temp.Name())
	defer temp.Close()
	hash := sha512.New()
	if _, err := io.Copy(io.MultiWriter(temp, hash), response.Body); err != nil {
		return "", fmt.Errorf("downloading %s: %w", template.url, err)
	}
	if sum := hex.EncodeToString(hash.Sum(nil)); sum != template.checksum {
		return "", fmt.Errorf("%s has the wrong checksum: %s, expected %s", template.url, sum, template.checksum)
	}
	// Others can read it, as the management server runs as its own user
	if err := temp.Chmod(0o644); err != nil {
		return "", err
	}
	if err := temp.Close(); err != nil {
		return "", err
	}
	return path, os.Rename(temp.Name(), path)
}
