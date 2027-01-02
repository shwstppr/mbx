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

package cloudstack

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// ChangeSettings changes the global settings. CloudStack uses many of them only after a
// restart.
func (c *Client) ChangeSettings(_ context.Context, config *Config) error {
	if err := c.checkNew(config.Zones); err != nil {
		return err
	}
	c.Log("Changing %d global settings", len(config.Settings))
	for _, setting := range config.Settings {
		p := c.api.Configuration.NewUpdateConfigurationParams(setting.Name)
		p.SetValue(setting.Value)
		if _, err := c.api.Configuration.UpdateConfiguration(p); err != nil {
			return fmt.Errorf("setting %s: %w", setting.Name, err)
		}
	}
	return nil
}

// Launch creates and enables the zones.
func (c *Client) Launch(ctx context.Context, config *Config) error {
	if err := c.checkNew(config.Zones); err != nil {
		return err
	}
	for _, zone := range config.Zones {
		if err := c.createZone(ctx, zone); err != nil {
			return fmt.Errorf("zone %s: %w", zone.Name, err)
		}
	}
	return nil
}

func (c *Client) createZone(ctx context.Context, zone Zone) error {
	c.Log("Creating zone %s", zone.Name)
	p := c.api.Zone.NewCreateZoneParams(zone.DNS1, zone.InternalDNS1, zone.Name, zone.NetworkType)
	set(p.SetDns2, zone.DNS2)
	set(p.SetInternaldns2, zone.InternalDNS2)
	set(p.SetGuestcidraddress, zone.GuestCIDR)
	p.SetLocalstorageenabled(zone.LocalStorage == "true")
	created, err := c.api.Zone.CreateZone(p)
	if err != nil {
		return err
	}
	for _, network := range zone.PhysicalNetworks {
		if err := c.createPhysicalNetwork(created.Id, network); err != nil {
			return fmt.Errorf("physical network %s: %w", network.Name, err)
		}
	}
	for _, pod := range zone.Pods {
		if err := c.createPod(ctx, created.Id, pod); err != nil {
			return fmt.Errorf("pod %s: %w", pod.Name, err)
		}
	}
	for _, ips := range zone.PublicIPs {
		c.Log("Adding public addresses %s-%s", ips.StartIP, ips.EndIP)
		p := c.api.VLAN.NewCreateVlanIpRangeParams()
		p.SetZoneid(created.Id)
		p.SetForvirtualnetwork(true)
		p.SetStartip(ips.StartIP)
		p.SetEndip(ips.EndIP)
		p.SetNetmask(ips.Netmask)
		p.SetGateway(ips.Gateway)
		set(p.SetVlan, ips.VLAN)
		if _, err := c.api.VLAN.CreateVlanIpRange(p); err != nil {
			return fmt.Errorf("public addresses: %w", err)
		}
	}
	for _, store := range zone.SecondaryStores {
		c.Log("Adding secondary storage %s", store.URL)
		p := c.api.ImageStore.NewAddImageStoreParams(store.Provider)
		p.SetUrl(store.URL)
		p.SetZoneid(created.Id)
		if _, err := c.api.ImageStore.AddImageStore(p); err != nil {
			return fmt.Errorf("secondary storage: %w", err)
		}
	}
	if err := c.createPools(zone.PrimaryStorages, created.Id, "", ""); err != nil {
		return err
	}

	c.Log("Enabling zone %s", zone.Name)
	enable := c.api.Zone.NewUpdateZoneParams(created.Id)
	enable.SetAllocationstate("Enabled")
	if _, err := c.api.Zone.UpdateZone(enable); err != nil {
		return fmt.Errorf("enabling it: %w", err)
	}
	return c.waitForSystemVMs(ctx, created.Id)
}

func (c *Client) createPhysicalNetwork(zoneID string, network PhysicalNetwork) error {
	c.Log("Creating physical network %s", network.Name)
	api := c.api.Network
	p := api.NewCreatePhysicalNetworkParams(network.Name, zoneID)
	p.SetIsolationmethods(network.IsolationMethods)
	created, err := api.CreatePhysicalNetwork(p)
	if err != nil {
		return err
	}
	for _, traffic := range network.TrafficTypes {
		if _, err := c.api.Usage.AddTrafficType(c.api.Usage.NewAddTrafficTypeParams(created.Id, traffic.Type)); err != nil {
			return fmt.Errorf("traffic type %s: %w", traffic.Type, err)
		}
	}
	for _, provider := range network.Providers {
		if err := c.enableProvider(created.Id, provider.Name); err != nil {
			return fmt.Errorf("provider %s: %w", provider.Name, err)
		}
	}
	update := api.NewUpdatePhysicalNetworkParams(created.Id)
	update.SetState("Enabled")
	set(update.SetVlan, network.VLAN)
	_, err = api.UpdatePhysicalNetwork(update)
	return err
}

func (c *Client) enableProvider(networkID, name string) error {
	list := c.api.Network.NewListNetworkServiceProvidersParams()
	list.SetPhysicalnetworkid(networkID)
	list.SetName(name)
	providers, err := c.api.Network.ListNetworkServiceProviders(list)
	if err != nil {
		return err
	}
	if len(providers.NetworkServiceProviders) == 0 {
		return fmt.Errorf("there is no such provider")
	}
	id := providers.NetworkServiceProviders[0].Id

	switch name {
	case "VirtualRouter", "VpcVirtualRouter":
		p := c.api.Router.NewListVirtualRouterElementsParams()
		p.SetNspid(id)
		elements, err := c.api.Router.ListVirtualRouterElements(p)
		if err != nil {
			return err
		}
		for _, element := range elements.VirtualRouterElements {
			if _, err := c.api.Router.ConfigureVirtualRouterElement(
				c.api.Router.NewConfigureVirtualRouterElementParams(true, element.Id)); err != nil {
				return err
			}
		}
	case "InternalLbVm":
		p := c.api.InternalLB.NewListInternalLoadBalancerElementsParams()
		p.SetNspid(id)
		elements, err := c.api.InternalLB.ListInternalLoadBalancerElements(p)
		if err != nil {
			return err
		}
		for _, element := range elements.InternalLoadBalancerElements {
			if _, err := c.api.InternalLB.ConfigureInternalLoadBalancerElement(
				c.api.InternalLB.NewConfigureInternalLoadBalancerElementParams(true, element.Id)); err != nil {
				return err
			}
		}
	}
	enable := c.api.Network.NewUpdateNetworkServiceProviderParams(id)
	enable.SetState("Enabled")
	_, err = c.api.Network.UpdateNetworkServiceProvider(enable)
	return err
}

func (c *Client) createPod(ctx context.Context, zoneID string, pod Pod) error {
	c.Log("Creating pod %s", pod.Name)
	p := c.api.Pod.NewCreatePodParams(pod.Name, zoneID)
	p.SetGateway(pod.Gateway)
	p.SetNetmask(pod.Netmask)
	p.SetStartip(pod.StartIP)
	p.SetEndip(pod.EndIP)
	created, err := c.api.Pod.CreatePod(p)
	if err != nil {
		return err
	}
	for _, cluster := range pod.Clusters {
		if err := c.createCluster(ctx, zoneID, created.Id, cluster); err != nil {
			return fmt.Errorf("cluster %s: %w", cluster.Name, err)
		}
	}
	return nil
}

func (c *Client) createCluster(ctx context.Context, zoneID, podID string, cluster Cluster) error {
	c.Log("Creating cluster %s", cluster.Name)
	created, err := c.api.Cluster.AddCluster(
		c.api.Cluster.NewAddClusterParams(cluster.Name, cluster.Type, cluster.Hypervisor, podID, zoneID))
	if err != nil {
		return err
	}
	for _, host := range cluster.Hosts {
		c.Log("Adding host %s", host.URL)
		p := c.api.Host.NewAddHostParams(cluster.Hypervisor, podID, host.URL, zoneID)
		p.SetClusterid(created.Id)
		p.SetUsername(host.Username)
		p.SetPassword(host.Password)
		if _, err := c.api.Host.AddHost(p); err != nil {
			return fmt.Errorf("host %s: %w", host.URL, err)
		}
	}
	if err := c.waitForHosts(ctx, created.Id, len(cluster.Hosts)); err != nil {
		return err
	}
	return c.createPools(cluster.PrimaryStorages, zoneID, podID, created.Id)
}

// AddPools adds primary storage to the first KVM cluster. It returns false when there is none,
// as in an environment that was not launched yet.
func (c *Client) AddPools(pools []Storage) (bool, error) {
	p := c.api.Cluster.NewListClustersParams()
	p.SetHypervisor("KVM")
	clusters, err := c.api.Cluster.ListClusters(p)
	if err != nil || len(clusters.Clusters) == 0 {
		return false, err
	}
	first := clusters.Clusters[0]
	return true, c.createPools(pools, first.Zoneid, first.Podid, first.Id)
}

// createPools adds primary storage to a cluster, or to the whole zone without one.
func (c *Client) createPools(pools []Storage, zoneID, podID, clusterID string) error {
	for _, pool := range pools {
		c.Log("Adding primary storage %s", withoutSecret(pool.URL))
		p := c.api.Pool.NewCreateStoragePoolParams(pool.Name, pool.URL, zoneID)
		set(p.SetProvider, pool.Provider)
		set(p.SetTags, pool.Tags)
		if len(pool.Details) > 0 {
			p.SetDetails(pool.Details)
		}
		if clusterID == "" {
			p.SetScope("zone")
		} else if pool.Scope == "zone" {
			p.SetScope("zone")
			p.SetHypervisor("KVM")
		} else {
			p.SetPodid(podID)
			p.SetClusterid(clusterID)
		}
		if _, err := c.api.Pool.CreateStoragePool(p); err != nil {
			return fmt.Errorf("primary storage %s: %s", pool.Name, withoutSecret(err.Error()))
		}
	}
	return nil
}

var userInfo = regexp.MustCompile(`://[^@ ]*@`)

// withoutSecret hides the user and key in URLs, such as those of Ceph.
func withoutSecret(text string) string { return userInfo.ReplaceAllString(text, "://***@") }

func (c *Client) waitForHosts(ctx context.Context, clusterID string, count int) error {
	return c.wait(ctx, 5*time.Minute, "the hosts to be up", func() (bool, string, error) {
		p := c.api.Host.NewListHostsParams()
		p.SetClusterid(clusterID)
		hosts, err := c.api.Host.ListHosts(p)
		if err != nil {
			return false, "", err
		}
		up, states := 0, []string{}
		for _, host := range hosts.Hosts {
			states = append(states, host.Name+" is "+host.State)
			if host.State == "Up" {
				up++
			}
		}
		return up == count, strings.Join(states, ", "), nil
	})
}

// waitForSystemVMs waits for the system VMs that every zone has. Without them the
// zone has no templates or consoles.
func (c *Client) waitForSystemVMs(ctx context.Context, zoneID string) error {
	return c.wait(ctx, 15*time.Minute, "the system VMs to be up", func() (bool, string, error) {
		p := c.api.SystemVM.NewListSystemVmsParams()
		p.SetZoneid(zoneID)
		vms, err := c.api.SystemVM.ListSystemVms(p)
		if err != nil {
			return false, "", err
		}
		up, states := map[string]bool{}, []string{"found:"}
		for _, vm := range vms.SystemVms {
			states = append(states, fmt.Sprintf("%s is %s with agent %q", vm.Name, vm.State, vm.Agentstate))
			if vm.State == "Running" && vm.Agentstate == "Up" {
				up[vm.Systemvmtype] = true
			}
		}
		return up["consoleproxy"] && up["secondarystoragevm"], strings.Join(states, " "), nil
	})
}

// set calls setter if there is a value.
func set(setter func(string), value string) {
	if value != "" {
		setter(value)
	}
}
