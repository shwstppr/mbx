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

// Package config finds the mbx directories and reads the user's config file.
package config

import (
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"

	"github.com/BurntSushi/toml"
)

// Config holds the settings of an mbx installation.
type Config struct {
	// Root is the mbx checkout. It is found, not configured.
	Root string `toml:"-"`
	// BoxesDir holds the environments and their VM disks.
	BoxesDir string `toml:"boxes_dir"`
	// TemplatesDir holds the disks of the VM templates.
	TemplatesDir string `toml:"templates_dir"`
	// JobsDir holds the state and logs of background jobs.
	JobsDir string `toml:"jobs_dir"`
	// NFSDir holds the storage of the environments, and the packages.
	NFSDir string `toml:"nfs_dir"`
	// LibvirtURI is the libvirt connection that VMs run on.
	LibvirtURI string `toml:"libvirt_uri"`
	// Network is the /16 network that init makes for the VMs.
	Network string `toml:"network"`
}

// Load returns the defaults, changed by the config file of the installation and then by
// the one of the user, if they exist. The first is config.toml in Root, which the
// package has. The second is $MBX_CONFIG, or mbx/config.toml in the user's config
// directory.
func Load() (*Config, error) {
	root, err := findRoot()
	if err != nil {
		return nil, err
	}
	cfg := &Config{
		Root:         root,
		BoxesDir:     filepath.Join(root, "boxes"),
		TemplatesDir: filepath.Join(root, "templates"),
		JobsDir:      filepath.Join(root, "jobs"),
		NFSDir:       "/export/testing",
		LibvirtURI:   "qemu:///system",
		Network:      "172.20.0.0/16",
	}
	if err := cfg.read(filepath.Join(root, "config.toml")); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}

	path, explicit := os.LookupEnv("MBX_CONFIG")
	if !explicit {
		dir, err := os.UserConfigDir()
		if err != nil {
			return cfg, nil // no home directory, so no config file
		}
		path = filepath.Join(dir, "mbx", "config.toml")
	}
	if err := cfg.read(path); err != nil && (explicit || !errors.Is(err, fs.ErrNotExist)) {
		return nil, err
	}
	return cfg, nil
}

// read changes the settings that are in a file.
func (cfg *Config) read(path string) error {
	meta, err := toml.DecodeFile(path, cfg)
	if err != nil {
		return fmt.Errorf("reading config file %s: %w", path, err)
	}
	if unknown := meta.Undecoded(); len(unknown) > 0 {
		return fmt.Errorf("config file %s: unknown setting %q", path, unknown[0].String())
	}
	for name, dir := range map[string]string{"boxes_dir": cfg.BoxesDir, "templates_dir": cfg.TemplatesDir,
		"jobs_dir": cfg.JobsDir, "nfs_dir": cfg.NFSDir} {
		if !filepath.IsAbs(dir) {
			return fmt.Errorf("config file %s: %s must be an absolute path", path, name)
		}
	}
	// The addresses of the environments need all of a /16 network
	if network, err := netip.ParsePrefix(cfg.Network); err != nil || !network.Addr().Is4() || network.Bits() != 16 || network != network.Masked() {
		return fmt.Errorf("config file %s: network must be like 172.20.0.0/16, with any first two numbers", path)
	}
	return nil
}

// findRoot uses $MBX_ROOT, which the launcher sets, or else the parent of the
// directory that the program is in.
func findRoot() (string, error) {
	if root := os.Getenv("MBX_ROOT"); root != "" {
		return filepath.Abs(root)
	}
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return "", err
	}
	return filepath.Dir(filepath.Dir(exe)), nil
}
