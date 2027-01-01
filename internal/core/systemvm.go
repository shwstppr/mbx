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
	"crypto/md5"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"fmt"
	"hash"
	"io"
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
	checksum string // the kind depends on its length, see checksumOf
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
	dir, err := c.cache("systemvm")
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, template.file)
	newHash := checksumOf(template.checksum)
	if newHash == nil {
		return "", fmt.Errorf("%s has an unknown kind of checksum: %q", template.url, template.checksum)
	}
	return path, c.download(ctx, template.url, path, template.checksum, newHash)
}

// cache returns the directory for downloads of a kind.
func (c *Core) cache(kind string) (string, error) {
	if c.cacheDir != "" {
		return c.cacheDir, nil
	}
	base, err := os.UserCacheDir()
	return filepath.Join(base, "mbx", kind), err
}

// checksumOf returns the hash that makes checksums of this length, or nil. CloudStack 4.20
// and older have MD5, and newer versions SHA-512.
func checksumOf(checksum string) func() hash.Hash {
	switch len(checksum) {
	case hex.EncodedLen(md5.Size):
		return md5.New
	case hex.EncodedLen(sha256.Size):
		return sha256.New
	case hex.EncodedLen(sha512.Size):
		return sha512.New
	}
	return nil
}
