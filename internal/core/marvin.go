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
	"encoding/json"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"

	"github.com/shapeblue/mbx/internal/ext"
	"github.com/shapeblue/mbx/internal/state"
)

// network has the addresses of an environment on monkeynet, a /16 network. Each
// slot has its own VLANs and the addresses <network>.<slot>.1-250.
type network struct {
	gateway netip.Addr
	slot    int
}

// prefix is the part that all addresses share, such as 172.20
func (n network) prefix() string {
	parts := strings.Split(n.gateway.String(), ".")
	return parts[0] + "." + parts[1]
}

func (n network) cidr() string { return n.prefix() + ".0.0/16" }

func (n network) address(last int) string { return fmt.Sprintf("%s.%d.%d", n.prefix(), n.slot, last) }

func (n network) vlans() string { return fmt.Sprintf("%d-%d", n.slot*100, n.slot*100+99) }

// nfsExport is where the primary and secondary storage of an environment are.
type nfsExport struct {
	host string
	dir  string
}

// writeMarvinConfig writes the file that Marvin and mbx launch read.
func (c *Core) writeMarvinConfig(env state.Env, net network, hosts []string, storage nfsExport, pools []ext.Pool) error {
	template, err := os.ReadFile(filepath.Join(c.root, "marvin", env.Hypervisor+".cfg"))
	if err != nil {
		return err
	}
	config, err := marvinConfig(string(template), net, hosts, storage)
	if err != nil {
		return fmt.Errorf("making the Marvin config: %w", err)
	}
	path := c.store.Path(env.Name, "marvin.cfg")
	if pools == nil {
		return state.WriteJSON(path, config)
	}
	for _, zone := range children(config, "zones") {
		for _, pod := range children(zone, "pods") {
			for _, cluster := range children(pod, "clusters") {
				cluster["primaryStorages"] = pools
			}
		}
	}
	return state.WriteSecret(path, config) // the pools can have keys
}

func marvinConfig(template string, net network, hosts []string, storage nfsExport) (map[string]any, error) {
	values := map[string]string{
		"vlan":         net.vlans(),
		"public_start": net.address(1),
		"public_end":   net.address(125),
		"pod_start":    net.address(126),
		"pod_end":      net.address(250),
		"storage_path": storage.dir,
	}
	for i, host := range hosts {
		values[fmt.Sprintf("host%d", i+1)] = host
	}
	// The templates are written for the default network
	template = strings.NewReplacer("nfs://172.20.0.1", "nfs://"+storage.host, "172.20.0.1", net.gateway.String(), "172.20.0.0/16", net.cidr()).Replace(template)
	var config map[string]any
	if err := json.Unmarshal([]byte(os.Expand(template, func(name string) string { return values[name] })), &config); err != nil {
		return nil, err
	}
	// They have two hosts
	for _, zone := range children(config, "zones") {
		for _, pod := range children(zone, "pods") {
			for _, cluster := range children(pod, "clusters") {
				if list, ok := cluster["hosts"].([]any); ok && len(list) > len(hosts) {
					cluster["hosts"] = list[:len(hosts)]
				}
			}
		}
	}
	return config, nil
}

func children(parent map[string]any, name string) []map[string]any {
	list, _ := parent[name].([]any)
	result := []map[string]any{}
	for _, item := range list {
		if child, ok := item.(map[string]any); ok {
			result = append(result, child)
		}
	}
	return result
}
