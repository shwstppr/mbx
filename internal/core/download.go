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
	"context"
	"encoding/hex"
	"fmt"
	"hash"
	"io"
	"net/http"
	"os"
	"path/filepath"
)

// download makes sure that path has the file with a checksum, and downloads it if not.
func (c *Core) download(ctx context.Context, url, path, checksum string, newHash func() hash.Hash) error {
	if file, err := os.Open(path); err == nil {
		defer file.Close()
		sum := newHash()
		// Released files are sometimes replaced, then the checksum differs
		if _, err := io.Copy(sum, file); err == nil && hex.EncodeToString(sum.Sum(nil)) == checksum {
			return nil
		}
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("downloading %s: %s", url, response.Status)
	}
	size := ""
	if response.ContentLength > 0 {
		size = fmt.Sprintf(" (%d MB)", response.ContentLength/1000/1000)
	}
	c.logf("Downloading %s%s", url, size)
	temp, err := os.CreateTemp(filepath.Dir(path), ".download-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	defer temp.Close()
	sum := newHash()
	progress := &percentage{core: c, total: response.ContentLength}
	if _, err := io.Copy(io.MultiWriter(temp, sum, progress), response.Body); err != nil {
		return fmt.Errorf("downloading %s: %w", url, err)
	}
	if got := hex.EncodeToString(sum.Sum(nil)); got != checksum {
		return fmt.Errorf("%s has the wrong checksum: %s, expected %s", url, got, checksum)
	}
	// VMs and the management server read it as their own users
	if err := temp.Chmod(0o644); err != nil {
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	return os.Rename(temp.Name(), path)
}

// percentage reports every 10% of a big download.
type percentage struct {
	core        *Core
	done, total int64
	reported    int64
}

func (p *percentage) Write(data []byte) (int, error) {
	p.done += int64(len(data))
	if p.total > 100*1000*1000 && p.done*10/p.total > p.reported {
		p.reported = p.done * 10 / p.total
		p.core.logf("Downloaded %d%%", p.reported*10)
	}
	return len(data), nil
}
