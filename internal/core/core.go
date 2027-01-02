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

// Package core has the operations of mbx. The command line, and later the API and
// UI, only call this package, so that they all behave the same.
package core

import (
	"context"
	"fmt"
	"io"
	"net/netip"
	"path/filepath"
	"sync"
	"time"

	"github.com/shapeblue/mbx/internal/cloudstack"
	"github.com/shapeblue/mbx/internal/config"
	"github.com/shapeblue/mbx/internal/infra"
	"github.com/shapeblue/mbx/internal/state"
)

// Core runs operations on an mbx installation.
type Core struct {
	root         string
	nfsDir       string
	templatesDir string
	jobsDir      string
	// extensionDirs are where extensions are
	extensionDirs []string
	// network is the one in the config file, for a new network
	network netip.Prefix
	store   state.Store
	libvirt infra.Libvirt
	runner  infra.Runner
	// progress gets messages and the output of long-running programs
	progress io.Writer
	// prompts tells whether sudo may ask for a password
	prompts bool
	// cacheDir has downloads, by default in the cache directory of the user
	cacheDir string
	// cloning allows one VM to be cloned at a time
	cloning sync.Mutex
	// live is the network that the VMs have, once it is known
	live     netip.Prefix
	liveLock sync.Mutex
	// pollInterval is shorter in tests
	pollInterval time.Duration
	// owner is who calls mbx
	owner string
	// command is what was called, for a person to approve
	command          []string
	agentAccess      string
	agentMaxEnvs     int
	agentMaxMemoryGB int
	agentExpiry      time.Duration
	// warnings is for those of work that runs at the same time
	warnings     sync.Mutex
	newZoneMaker func(url string) zoneMaker
	// makeBuild is Package, and replaced in tests
	makeBuild func(ctx context.Context, options PackageOptions) (*Build, error)
	// releaseLease is replaced in tests
	releaseLease func(server netip.Addr, lease infra.Lease) error
}

// Options change how a Core works.
type Options struct {
	Runner   infra.Runner
	Progress io.Writer
	Prompts  bool
	// Owner is from OwnerOf.
	Owner string
	// Command is the command line, without secrets.
	Command []string
}

// New returns a Core for an installation.
func New(cfg *config.Config, options Options) *Core {
	c := &Core{}
	if options.Runner != nil {
		options.Runner = infra.RouteChecker{Runner: options.Runner, Network: c.vmNetwork}
	}
	*c = Core{
		root:          cfg.Root,
		nfsDir:        cfg.NFSDir,
		templatesDir:  cfg.TemplatesDir,
		jobsDir:       cfg.JobsDir,
		extensionDirs: []string{filepath.Join(cfg.Root, "extensions"), cfg.ExtensionsDir},
		network:       parseNetwork(cfg.Network),
		store:         state.Store{Dir: cfg.BoxesDir},
		libvirt:       infra.Libvirt{Runner: options.Runner, URI: cfg.LibvirtURI},
		runner:        options.Runner,
		progress:      &syncWriter{w: options.Progress},
		prompts:       options.Prompts,

		owner:            options.Owner,
		command:          options.Command,
		agentAccess:      cfg.AgentAccess,
		agentMaxEnvs:     cfg.AgentMaxEnvs,
		agentMaxMemoryGB: cfg.AgentMaxMemoryGB,
		agentExpiry:      time.Duration(cfg.AgentExpiryHours) * time.Hour,
	}
	c.pollInterval = 3 * time.Second
	c.makeBuild = c.Package
	c.releaseLease = infra.ReleaseLease
	c.newZoneMaker = func(url string) zoneMaker { return cloudstack.NewClient(url, c.logf) }
	return c
}

// CheckRoute returns an error when traffic to a VM would go to another network.
func (c *Core) CheckRoute(ctx context.Context, ip string) error {
	return infra.CheckRoute(ctx, c.runner, c.vmNetwork(ctx), ip)
}

func (c *Core) logf(format string, args ...any) {
	fmt.Fprintf(c.progress, format+"\n", args...)
}

func (c *Core) sudo(ctx context.Context, args ...string) error {
	if !c.prompts {
		args = append([]string{"-n"}, args...)
	}
	_, err := c.runner.Output(ctx, "sudo", args...)
	return err
}
