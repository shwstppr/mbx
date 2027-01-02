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
	"regexp"

	"github.com/BurntSushi/toml"
)

// Values of AgentAccess.
const (
	AccessDeny  = "deny"
	AccessAsk   = "ask"
	AccessAllow = "allow"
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
	// ExtensionsDir has extensions of the user, beside those of mbx.
	ExtensionsDir string `toml:"extensions_dir"`
	// LibvirtURI is the libvirt connection that VMs run on.
	LibvirtURI string `toml:"libvirt_uri"`
	// Network is the /16 network that init makes for the VMs.
	Network string `toml:"network"`
	// AgentMaxEnvs and AgentMaxMemoryGB limit the environments of all agents together.
	AgentMaxEnvs     int `toml:"agent_max_envs"`
	AgentMaxMemoryGB int `toml:"agent_max_memory_gb"`
	// AgentAccess is what agents can do with the environments of people, one of the Access
	// values.
	AgentAccess string `toml:"agent_access"`
	// AgentExpiryHours is how long an environment of an agent can be kept, from now.
	AgentExpiryHours int `toml:"agent_expiry_hours"`
	// UserFile is the config file of the user, which may not exist. It is empty without a
	// home directory.
	UserFile string `toml:"-"`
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

		AgentAccess:      AccessDeny,
		AgentMaxEnvs:     2,
		AgentMaxMemoryGB: 24,
		AgentExpiryHours: 24,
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
	cfg.UserFile = path
	if cfg.ExtensionsDir == "" {
		cfg.ExtensionsDir = filepath.Join(filepath.Dir(path), "extensions")
	}
	if err := cfg.read(path); err != nil && (explicit || !errors.Is(err, fs.ErrNotExist)) {
		return nil, err
	}
	return cfg, nil
}

// networkSetting matches the line of the setting up to the end of its value.
var networkSetting = regexp.MustCompile(`(?m)^[ \t]*network[ \t]*=[ \t]*("[^"\n]*"|'[^'\n]*')`)

// SaveNetwork changes the network, also in the config file of the user. The rest of the
// file stays as it is.
func (cfg *Config) SaveNetwork(network string) error {
	if cfg.Network == network {
		return nil
	}
	if cfg.UserFile == "" {
		return errors.New("there is no home directory for it")
	}
	data, err := os.ReadFile(cfg.UserFile)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	setting, content := fmt.Sprintf("network = %q", network), string(data)
	if networkSetting.MatchString(content) {
		content = networkSetting.ReplaceAllLiteralString(content, setting)
	} else {
		content = setting + "\n" + content
	}
	if err := os.MkdirAll(filepath.Dir(cfg.UserFile), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(cfg.UserFile, []byte(content), 0o644); err != nil {
		return err
	}
	cfg.Network = network
	return nil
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
		"jobs_dir": cfg.JobsDir, "nfs_dir": cfg.NFSDir, "extensions_dir": cfg.ExtensionsDir} {
		if !filepath.IsAbs(dir) && (dir != "" || name != "extensions_dir") {
			return fmt.Errorf("config file %s: %s must be an absolute path", path, name)
		}
	}
	if cfg.AgentAccess != AccessDeny && cfg.AgentAccess != AccessAsk && cfg.AgentAccess != AccessAllow {
		return fmt.Errorf("config file %s: agent_access must be deny, ask or allow", path)
	}
	if cfg.AgentMaxEnvs < 0 || cfg.AgentMaxMemoryGB < 0 || cfg.AgentExpiryHours < 1 {
		return fmt.Errorf("config file %s: the limits of agents cannot be negative, and agent_expiry_hours must be at least 1", path)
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
