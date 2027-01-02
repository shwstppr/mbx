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

// Package cloudstack sets up CloudStack through its API.
package cloudstack

import (
	"encoding/json"
	"fmt"
	"os"
)

// Config describes a zone and the global settings. It is the part of Marvin's
// config file that mbx uses, so the same file works for both.
type Config struct {
	Zones    []Zone    `json:"zones"`
	Settings []Setting `json:"globalConfig"`
}

// Setting is a global setting.
type Setting struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// Zone is an advanced zone.
type Zone struct {
	Name             string            `json:"name"`
	NetworkType      string            `json:"networktype"`
	GuestCIDR        string            `json:"guestcidraddress"`
	DNS1             string            `json:"dns1"`
	DNS2             string            `json:"dns2"`
	InternalDNS1     string            `json:"internaldns1"`
	InternalDNS2     string            `json:"internaldns2"`
	LocalStorage     string            `json:"localstorageenabled"`
	SecurityGroups   string            `json:"securitygroupenabled"`
	PhysicalNetworks []PhysicalNetwork `json:"physical_networks"`
	PublicIPs        []IPRange         `json:"ipranges"`
	Pods             []Pod             `json:"pods"`
	PrimaryStorages  []Storage         `json:"primaryStorages"`
	SecondaryStores  []Storage         `json:"secondaryStorages"`
}

// PhysicalNetwork carries the traffic of a zone.
type PhysicalNetwork struct {
	Name             string   `json:"name"`
	VLAN             string   `json:"vlan"`
	IsolationMethods []string `json:"isolationmethods"`
	TrafficTypes     []struct {
		Type string `json:"typ"`
	} `json:"traffictypes"`
	Providers []struct {
		Name string `json:"name"`
	} `json:"providers"`
}

// IPRange is a range of addresses with its network.
type IPRange struct {
	StartIP string `json:"startip"`
	EndIP   string `json:"endip"`
	Netmask string `json:"netmask"`
	Gateway string `json:"gateway"`
	VLAN    string `json:"vlan"`
}

// Pod has clusters and the addresses of system VMs.
type Pod struct {
	Name string `json:"name"`
	IPRange
	Clusters []Cluster `json:"clusters"`
}

// Cluster has hosts with the same hypervisor.
type Cluster struct {
	Name            string    `json:"clustername"`
	Type            string    `json:"clustertype"`
	Hypervisor      string    `json:"hypervisor"`
	Hosts           []Host    `json:"hosts"`
	PrimaryStorages []Storage `json:"primaryStorages"`
}

// Host is a hypervisor host.
type Host struct {
	URL      string `json:"url"`
	Username string `json:"username"`
	Password string `json:"password"`
}

// Storage is a primary or secondary storage.
type Storage struct {
	Name     string `json:"name"`
	URL      string `json:"url"`
	Provider string `json:"provider"`
	// Scope is cluster or zone. Without it, that is where it is in the file.
	Scope   string            `json:"scope"`
	Tags    string            `json:"tags"`
	Details map[string]string `json:"details"`
}

// ReadConfig reads the description of a zone from a file.
func ReadConfig(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var config Config
	if err := json.Unmarshal(data, &config); err != nil {
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}
	if len(config.Zones) == 0 {
		return nil, fmt.Errorf("%s has no zones", path)
	}
	for _, zone := range config.Zones {
		if zone.NetworkType != "Advanced" || zone.SecurityGroups == "true" {
			return nil, fmt.Errorf("zone %s in %s: only advanced zones without security groups are supported", zone.Name, path)
		}
	}
	return &config, nil
}
