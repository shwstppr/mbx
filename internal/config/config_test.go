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

package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func load(t *testing.T, content string) (*Config, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MBX_CONFIG", path)
	t.Setenv("MBX_ROOT", "/opt/mbx")
	return Load()
}

func TestDefaults(t *testing.T) {
	cfg, err := load(t, "")
	if err != nil {
		t.Fatal(err)
	}
	want := Config{Root: "/opt/mbx", BoxesDir: "/opt/mbx/boxes", TemplatesDir: "/opt/mbx/templates", JobsDir: "/opt/mbx/jobs", NFSDir: "/export/testing", LibvirtURI: "qemu:///system", Network: "172.20.0.0/16", AgentAccess: "deny", AgentMaxEnvs: 2, AgentMaxMemoryGB: 24, AgentExpiryHours: 24}
	want.UserFile = os.Getenv("MBX_CONFIG")
	want.ExtensionsDir = filepath.Join(filepath.Dir(want.UserFile), "extensions")
	if *cfg != want {
		t.Errorf("got %+v, want %+v", *cfg, want)
	}
}

func TestFileOverridesDefaults(t *testing.T) {
	cfg, err := load(t, `boxes_dir = "/data/boxes"`)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.BoxesDir != "/data/boxes" || cfg.LibvirtURI != "qemu:///system" {
		t.Errorf("got %+v", *cfg)
	}
}

func TestFileOfInstallation(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "config.toml"), []byte("boxes_dir = \"/var/a\"\njobs_dir = \"/var/b\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	user := filepath.Join(t.TempDir(), "user.toml")
	if err := os.WriteFile(user, []byte("boxes_dir = \"/data\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MBX_ROOT", root)
	t.Setenv("MBX_CONFIG", user)
	cfg, err := Load()
	if err != nil || cfg.BoxesDir != "/data" || cfg.JobsDir != "/var/b" {
		t.Errorf("got %+v, %v", cfg, err)
	}
}

func TestBadFiles(t *testing.T) {
	for content, want := range map[string]string{
		`box_dir = "/data"`:       `unknown setting "box_dir"`,
		`boxes_dir = "boxes"`:     "absolute path",
		`boxes_dir = `:            "reading config file",
		`network = "10.1.0.0/24"`: "network must be",
		`network = "10.1.1.0/16"`: "network must be",
	} {
		if _, err := load(t, content); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got error %v, want %q", content, err, want)
		}
	}
}

func TestMissingFile(t *testing.T) {
	t.Setenv("MBX_ROOT", "/opt/mbx")
	t.Setenv("MBX_CONFIG", "/does/not/exist")
	if _, err := Load(); err == nil {
		t.Error("a file named in MBX_CONFIG must exist")
	}
	os.Unsetenv("MBX_CONFIG")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if _, err := Load(); err != nil {
		t.Errorf("the default file is optional: %v", err)
	}
}

func TestSaveNetwork(t *testing.T) {
	for _, test := range []struct{ name, content, want string }{
		{"no setting", "boxes_dir = \"/data\"\n", "network = \"10.7.0.0/16\"\nboxes_dir = \"/data\"\n"},
		{"with a comment", "# network = \"1\"\nnetwork = '172.20.0.0/16' # mine\n", "# network = \"1\"\nnetwork = \"10.7.0.0/16\" # mine\n"},
		{"the same", "network=\"10.7.0.0/16\"\n", "network=\"10.7.0.0/16\"\n"},
	} {
		cfg, err := load(t, test.content)
		if err != nil {
			t.Fatal(err)
		}
		if err := cfg.SaveNetwork("10.7.0.0/16"); err != nil {
			t.Fatal(err)
		}
		if got, _ := os.ReadFile(cfg.UserFile); string(got) != test.want {
			t.Errorf("%s: got %q, want %q", test.name, got, test.want)
		}
		if cfg, err = Load(); err != nil || cfg.Network != "10.7.0.0/16" {
			t.Errorf("%s: read %+v, %v", test.name, cfg, err)
		}
	}

	// The file and its directory are made when needed
	t.Setenv("MBX_ROOT", t.TempDir())
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", home)
	os.Unsetenv("MBX_CONFIG")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.SaveNetwork("10.7.0.0/16"); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(home, "mbx", "config.toml")); string(got) != "network = \"10.7.0.0/16\"\n" {
		t.Errorf("got %q", got)
	}
}
