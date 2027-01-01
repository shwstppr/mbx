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
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/shapeblue/mbx/internal/guest"
)

// UbuntuTemplate is made on this machine, from a cloud image.
const UbuntuTemplate = templatePrefix + "kvm-ubuntu24"

// ubuntuImage is the image that it starts with. Its checksum is beside it.
const ubuntuImage = "https://cloud-images.ubuntu.com/releases/noble/release/ubuntu-24.04-server-cloudimg-amd64.img"

// cloudInit lets mbx log in to a VM of the cloud image, as it does to all VMs.
const cloudInit = `#cloud-config
disable_root: false
ssh_pwauth: true
chpasswd:
  expire: false
  users:
    - {name: root, password: 'P@ssword123', type: text}
write_files:
  - path: /etc/ssh/sshd_config.d/10-mbx.conf
    content: |
      PermitRootLogin yes
      PasswordAuthentication yes
`

// buildTemplate makes the Ubuntu template: it starts a VM of the cloud image, installs
// what is needed there, and keeps its disk. Without an image, it downloads one.
func (c *Core) buildTemplate(ctx context.Context, image string) (err error) {
	if image == "" {
		if image, err = c.downloadUbuntu(ctx); err != nil {
			return err
		}
	}
	name := UbuntuTemplate + "-build"
	disk := filepath.Join(c.templatesDir, "kvm-ubuntu24.qcow2")
	building := filepath.Join(c.templatesDir, name+".qcow2")
	seed := filepath.Join(c.templatesDir, name+".iso")
	if vms, err := c.libvirt.VMs(ctx); err != nil {
		return err
	} else if running, exists := vms[name]; exists {
		// Left by a build that was killed
		if err := c.removeBuildVM(ctx, name, running); err != nil {
			return err
		}
	}
	defined := false
	defer func() {
		ctx := context.WithoutCancel(ctx)
		if defined {
			vms, listErr := c.libvirt.VMs(ctx)
			err = errors.Join(err, listErr, c.removeBuildVM(ctx, name, vms[name]))
		}
		os.Remove(seed)
		os.Remove(building)
	}()

	c.logf("Making a disk from %s", image)
	if _, err := c.runner.Output(ctx, "qemu-img", "convert", "-O", "qcow2", image, building); err != nil {
		return err
	}
	if _, err := c.runner.Output(ctx, "qemu-img", "resize", building, "40G"); err != nil {
		return err
	}
	if err := c.makeSeed(ctx, seed, name); err != nil {
		return err
	}
	xml, err := c.templateXML(UbuntuTemplate, disk)
	if err != nil {
		return err
	}
	cdrom := fmt.Sprintf("<devices>\n    <disk type='file' device='cdrom'>\n      <source file='%s'/>\n      <target dev='sda' bus='sata'/>\n      <readonly/>\n    </disk>", seed)
	buildXML := strings.NewReplacer("<name>"+UbuntuTemplate+"<", "<name>"+name+"<", disk, building, "<devices>", cdrom).Replace(xml)
	if err := withFile(buildXML, func(file string) error { return c.libvirt.DefineVM(ctx, file) }); err != nil {
		return err
	}
	defined = true
	if err := c.libvirt.StartVM(ctx, name); err != nil {
		return err
	}
	ip, err := c.waitForVM(ctx, name)
	if err != nil {
		return err
	}
	output := &prefixWriter{prefix: name + ": ", w: c.progress}
	if err := c.runScript(ctx, output, ip, guest.UbuntuTemplate, nil); err != nil {
		return fmt.Errorf("setting up the template: %w", err)
	}
	if err := c.waitForShutdown(ctx, name); err != nil {
		return err
	}
	if err := os.Rename(building, disk); err != nil {
		return err
	}
	c.logf("Making template %s", UbuntuTemplate)
	return withFile(xml, func(file string) error { return c.libvirt.DefineVM(ctx, file) })
}

func (c *Core) removeBuildVM(ctx context.Context, name string, running bool) error {
	if running {
		if err := c.libvirt.StopVM(ctx, name); err != nil {
			return err
		}
	}
	return c.libvirt.UndefineVM(ctx, name)
}

// makeSeed makes the CD-ROM that cloud-init reads its settings from.
func (c *Core) makeSeed(ctx context.Context, file, name string) error {
	dir, err := os.MkdirTemp("", "mbx-seed-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	for name, content := range map[string]string{
		"user-data": cloudInit,
		"meta-data": "instance-id: " + name + "\nlocal-hostname: " + name + "\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			return err
		}
	}
	// A dependency of virt-clone
	_, err = c.runner.Output(ctx, "xorriso", "-as", "mkisofs", "-quiet", "-volid", "cidata", "-joliet", "-rock", "-output", file, dir)
	return err
}

func (c *Core) waitForShutdown(ctx context.Context, name string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	for {
		vms, err := c.libvirt.VMs(ctx)
		if err != nil {
			return err
		}
		if !vms[name] {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%s did not shut down: %w", name, ctx.Err())
		case <-time.After(c.pollInterval):
		}
	}
}

// downloadUbuntu returns the newest cloud image, from the cache if it is there.
func (c *Core) downloadUbuntu(ctx context.Context) (string, error) {
	base, file := path.Split(ubuntuImage)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"SHA256SUMS", nil)
	if err != nil {
		return "", err
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	sums, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return "", err
	}
	checksum := findChecksum(string(sums), file)
	if response.StatusCode != http.StatusOK || checksum == "" {
		return "", fmt.Errorf("no checksum for %s: %s", ubuntuImage, response.Status)
	}
	cache, err := c.cache("images")
	if err != nil {
		return "", err
	}
	image := filepath.Join(cache, file)
	return image, c.download(ctx, ubuntuImage, image, checksum, sha256.New)
}

// findChecksum finds a file in the output of sha256sum or md5sum.
func findChecksum(sums, file string) string {
	for _, line := range strings.Split(sums, "\n") {
		if fields := strings.Fields(line); len(fields) == 2 && strings.TrimPrefix(fields[1], "*") == file {
			return fields[0]
		}
	}
	return ""
}
