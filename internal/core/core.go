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
	"github.com/shapeblue/mbx/internal/config"
	"github.com/shapeblue/mbx/internal/infra"
	"github.com/shapeblue/mbx/internal/state"
)

// Core runs operations on an mbx installation.
type Core struct {
	store   state.Store
	libvirt infra.Libvirt
	runner  infra.Runner
}

// New returns a Core for an installation.
func New(cfg *config.Config, runner infra.Runner) *Core {
	return &Core{
		store:   state.Store{Dir: cfg.BoxesDir},
		libvirt: infra.Libvirt{Runner: runner, URI: cfg.LibvirtURI},
		runner:  runner,
	}
}
