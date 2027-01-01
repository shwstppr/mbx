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
	"crypto/md5"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"

	"github.com/shapeblue/mbx/internal/errkind"
	"github.com/shapeblue/mbx/internal/infra"
)

// templateURL is where the templates are.
const templateURL = "https://download.cloudstack.org/templates/mbx/"

// DefaultTemplate is used for all VMs, unless the user wants another one.
const DefaultTemplate = templatePrefix + "kvm-el8"

// Init makes the network, downloads templates and makes their VMs. It leaves alone what
// is there already.
// The image is for the Ubuntu template, or empty to download one.
func (c *Core) Init(ctx context.Context, templates []string, image string) error {
	checksums, err := c.templateChecksums()
	if err != nil {
		return err
	}
	for _, name := range templates {
		if checksums[name] == "" && name != UbuntuTemplate {
			return fmt.Errorf("%w: template %s", errkind.ErrNotFound, name)
		}
	}
	for _, dir := range []string{c.store.Dir, c.templatesDir} {
		if err := os.MkdirAll(dir, 0o775); err != nil {
			return err
		}
	}
	if err := c.initNetwork(ctx); err != nil {
		return err
	}
	if err := c.RestoreReservations(ctx); err != nil {
		return err
	}
	for _, name := range templates {
		if err := c.initTemplate(ctx, name, checksums[name], image); err != nil {
			return fmt.Errorf("template %s: %w", name, err)
		}
	}
	return nil
}

func (c *Core) initNetwork(ctx context.Context) error {
	defined, active, err := c.libvirt.HasNetwork(ctx)
	if err != nil {
		return err
	}
	if active {
		gateway, err := c.libvirt.Gateway(ctx)
		if err != nil {
			return err
		}
		c.logf("Network %s exists, with gateway %s", infra.Network, gateway)
		if c.network.IsValid() && !c.network.Contains(gateway) {
			c.logf("Warning: that is not in %s, the network in the config file", c.network)
		}
		return nil
	}
	if !defined {
		data, err := os.ReadFile(filepath.Join(c.root, "monkeynet.xml"))
		if err != nil {
			return err
		}
		bytes := c.network.Addr().As4()
		xml := strings.ReplaceAll(string(data), "'172.20.", fmt.Sprintf("'%d.%d.", bytes[0], bytes[1]))
		// Libvirt chooses a free name, as virbr1 can be in use here
		xml = strings.Replace(xml, "<bridge name='virbr1'", "<bridge", 1)
		c.logf("Making network %s with %s", infra.Network, c.network)
		if err := withFile(xml, func(file string) error { return c.libvirt.DefineNetwork(ctx, file) }); err != nil {
			return err
		}
	}
	if err := c.libvirt.StartNetwork(ctx); err != nil {
		if !defined {
			// So that it is made again with another address
			if err := c.libvirt.UndefineNetwork(context.WithoutCancel(ctx)); err != nil {
				c.logf("Warning: %v", err)
			}
		}
		return fmt.Errorf("starting network %s: %w (if %s is in use on this machine, set another one with network in the config file)",
			infra.Network, err, c.network)
	}
	return nil
}

// templateChecksums returns the MD5 checksum of each template.
func (c *Core) templateChecksums() (map[string]string, error) {
	data, err := os.ReadFile(filepath.Join(c.root, "templates", "md5sum.txt"))
	if err != nil {
		return nil, err
	}
	checksums := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		if fields := strings.Fields(line); len(fields) == 2 {
			checksums[templatePrefix+strings.TrimSuffix(fields[1], ".qcow2")] = fields[0]
		}
	}
	return checksums, nil
}

func (c *Core) initTemplate(ctx context.Context, name, checksum, image string) error {
	vms, err := c.libvirt.VMs(ctx)
	if err != nil {
		return err
	}
	if _, defined := vms[name]; defined {
		disks, err := c.libvirt.Disks(ctx, name)
		if err != nil {
			return err
		}
		if len(disks) > 0 && exist(disks) {
			c.logf("Template %s exists, with disk %s", name, disks[0])
			return nil
		}
	}
	if name == UbuntuTemplate {
		return c.buildTemplate(ctx, image)
	}
	file := strings.TrimPrefix(name, templatePrefix) + ".qcow2"
	disk := filepath.Join(c.templatesDir, file)
	if err := c.download(ctx, templateURL+file, disk, checksum, md5.New); err != nil {
		return err
	}
	xml, err := c.templateXML(name, disk)
	if err != nil {
		return err
	}
	c.logf("Making template %s", name)
	return withFile(xml, func(file string) error { return c.libvirt.DefineVM(ctx, file) })
}

// templateXML returns the definition of the VM of a template.
func (c *Core) templateXML(name, disk string) (string, error) {
	data, err := os.ReadFile(filepath.Join(c.root, "templates", "xmls", name+".xml"))
	return strings.ReplaceAll(string(data), "/export/monkeybox/templates/"+filepath.Base(disk), disk), err
}

func exist(files []string) bool {
	for _, file := range files {
		if _, err := os.Stat(file); err != nil {
			return false
		}
	}
	return true
}

// withFile calls do with the name of a temporary file.
func withFile(content string, do func(file string) error) error {
	file, err := os.CreateTemp("", "mbx-*.xml")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.WriteString(content)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return do(file.Name())
}

// parseNetwork never fails for a network from the config, which checks it.
func parseNetwork(network string) netip.Prefix {
	prefix, _ := netip.ParsePrefix(network)
	return prefix
}
