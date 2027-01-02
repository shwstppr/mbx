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
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shapeblue/mbx/internal/errkind"
)

// server plays a management server. Everything that is made has the ID "<command>-id".
type server struct {
	mu     sync.Mutex
	calls  []string
	polls  int
	zones  string
	fail   string
	values map[string]string
}

var asyncCommands = []string{"createPhysicalNetwork", "updatePhysicalNetwork", "addTrafficType",
	"configureVirtualRouterElement", "configureInternalLoadBalancerElement", "updateNetworkServiceProvider"}

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r.ParseForm()
	if r.Method != http.MethodGet { // the integration API does not read the body
		w.WriteHeader(432)
		fmt.Fprint(w, `<?xml version="1.0"?>`)
		return
	}
	command := r.Form.Get("command")
	reply := func(body string) { fmt.Fprintf(w, `{"%sresponse": %s}`, strings.ToLower(command), body) }
	switch command {
	case "listZones":
		reply(s.zones)
		return
	case "queryAsyncJobResult":
		reply(`{"jobstatus": 1, "jobresult": {"thing": {"id": "` + r.Form.Get("jobid") + `-id"}}}`)
		return
	case "listNetworkServiceProviders":
		reply(`{"count": 1, "networkserviceprovider": [{"id": "` + r.Form.Get("name") + `"}]}`)
		return
	case "listVirtualRouterElements":
		reply(`{"count": 1, "virtualrouterelement": [{"id": "vr"}]}`)
		return
	case "listInternalLoadBalancerElements":
		reply(`{"count": 1, "internalloadbalancerelement": [{"id": "ilb"}]}`)
		return
	case "listHosts": // the host is up the second time
		s.polls++
		state := "Connecting"
		if s.polls > 1 {
			state = "Up"
		}
		reply(`{"count": 1, "host": [{"name": "host1", "state": "` + state + `"}]}`)
		return
	case "listSystemVms":
		reply(`{"count": 2, "systemvm": [
			{"systemvmtype": "consoleproxy", "state": "Running", "agentstate": "Up"},
			{"systemvmtype": "secondarystoragevm", "state": "Running", "agentstate": "Up"}]}`)
		return
	}
	s.calls = append(s.calls, command)
	for name := range r.Form {
		s.values[command+"."+name] = r.Form.Get(name)
	}
	if command == s.fail {
		w.WriteHeader(431)
		reply(`{"errorcode": 431, "cserrorcode": 4350, "errortext": "it is broken"}`)
		return
	}
	if command == "updateConfiguration" { // the only one without an ID
		reply(`{"configuration": {"name": "workers"}}`)
		return
	}
	if slices.Contains(asyncCommands, command) {
		reply(`{"jobid": "` + command + `"}`)
		return
	}
	reply(`{"thing": {"id": "` + command + `-id"}}`)
}

func launch(t *testing.T, s *server) error {
	t.Helper()
	s.values = map[string]string{}
	web := httptest.NewServer(s)
	defer web.Close()
	var config Config
	if err := json.Unmarshal([]byte(`{
		"globalConfig": [{"name": "workers", "value": "10"}],
		"zones": [{"name": "DC", "networktype": "Advanced", "dns1": "8.8.8.8", "internaldns1": "172.20.0.1",
			"physical_networks": [{"name": "PhyNet", "vlan": "200-299", "isolationmethods": ["VLAN"],
				"traffictypes": [{"typ": "Guest"}], "providers": [{"name": "VirtualRouter"}, {"name": "InternalLbVm"}]}],
			"ipranges": [{"startip": "172.20.2.1", "endip": "172.20.2.125", "netmask": "255.255.0.0", "gateway": "172.20.0.1", "vlan": "untagged"}],
			"pods": [{"name": "Pod", "startip": "172.20.2.126", "endip": "172.20.2.250", "clusters": [{
				"clustername": "Cluster", "clustertype": "CloudManaged", "hypervisor": "KVM",
				"hosts": [{"url": "http://172.20.0.61", "username": "root", "password": "x"}],
				"primaryStorages": [{"name": "P1", "url": "nfs://172.20.0.1/p1"}]}]}],
			"secondaryStorages": [{"url": "nfs://172.20.0.1/s", "provider": "NFS"}]}]}`), &config); err != nil {
		t.Fatal(err)
	}
	client := NewClient(web.URL, t.Logf)
	client.pollInterval = time.Millisecond
	if err := client.WaitForAPI(context.Background(), time.Second); err != nil {
		t.Fatal(err)
	}
	if err := client.ChangeSettings(context.Background(), &config); err != nil {
		return err
	}
	return client.Launch(context.Background(), &config)
}

func TestLaunch(t *testing.T) {
	s := &server{zones: "{}"}
	if err := launch(t, s); err != nil {
		t.Fatal(err)
	}
	want := []string{"updateConfiguration", "createZone", "createPhysicalNetwork", "addTrafficType",
		"configureVirtualRouterElement", "updateNetworkServiceProvider",
		"configureInternalLoadBalancerElement", "updateNetworkServiceProvider", "updatePhysicalNetwork",
		"createPod", "addCluster", "addHost", "createStoragePool", "createVlanIpRange", "addImageStore", "updateZone"}
	if !slices.Equal(s.calls, want) {
		t.Errorf("got  %v\nwant %v", s.calls, want)
	}
	for name, want := range map[string]string{
		"createPod.zoneid":                 "createZone-id",
		"createPod.endip":                  "172.20.2.250",
		"updatePhysicalNetwork.vlan":       "200-299",
		"addHost.clusterid":                "addCluster-id",
		"createStoragePool.podid":          "createPod-id",
		"createVlanIpRange.vlan":           "untagged",
		"updateZone.allocationstate":       "Enabled",
		"configureVirtualRouterElement.id": "vr",
	} {
		if s.values[name] != want {
			t.Errorf("%s is %q, want %q", name, s.values[name], want)
		}
	}
	if s.polls != 2 {
		t.Errorf("waited %d times for the host", s.polls)
	}
}

func TestLaunchFailures(t *testing.T) {
	s := &server{zones: `{"count": 1, "zone": [{"name": "DC"}]}`}
	if err := launch(t, s); !errors.Is(err, errkind.ErrConflict) || len(s.calls) != 0 {
		t.Errorf("with an existing zone: got %v after %v", err, s.calls)
	}
	s = &server{zones: "{}", fail: "addHost"}
	err := launch(t, s)
	if err == nil || s.calls[len(s.calls)-1] != "addHost" {
		t.Fatalf("got %v after %v", err, s.calls)
	}
	for _, want := range []string{"zone DC", "cluster Cluster", "172.20.0.61", "it is broken"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%q is not in the error: %v", want, err)
		}
	}
}

func TestReadConfig(t *testing.T) {
	config, err := ReadConfig("../../marvin/kvm.cfg")
	if err != nil {
		t.Fatal(err)
	}
	zone := config.Zones[0]
	if zone.Name != "DC" || len(config.Settings) < 20 || len(zone.PublicIPs) != 1 || zone.Pods[0].StartIP != "${pod_start}" ||
		len(zone.PhysicalNetworks[0].Providers) != 3 || len(zone.Pods[0].Clusters[0].PrimaryStorages) != 2 || len(zone.SecondaryStores) != 1 {
		t.Errorf("got %+v", config)
	}
}

func TestPools(t *testing.T) {
	requests := []url.Values{}
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		requests = append(requests, r.Form)
		w.WriteHeader(431)
		fmt.Fprint(w, `{"createstoragepoolresponse": {"errorcode": 431, "errortext": "cannot use rbd://u:k/e+y==@mon/p"}}`)
	}))
	defer web.Close()
	log := ""
	client := NewClient(web.URL, func(format string, args ...any) { log += fmt.Sprintf(format, args...) })
	pool := Storage{Name: "P", URL: "rbd://u:k/e+y==@mon/p", Provider: "Linstor", Scope: "zone", Tags: "t", Details: map[string]string{"resourceGroup": "g"}}
	err := client.createPools([]Storage{pool}, "z", "p", "c")
	if err == nil || strings.Contains(err.Error()+log, "k/e+y") {
		t.Errorf("the key shows, or there is no error: %v, %q", err, log)
	}
	if len(requests) == 0 {
		t.Fatal("no request")
	}
	for name, want := range map[string]string{"scope": "zone", "hypervisor": "KVM", "provider": "Linstor", "tags": "t", "url": pool.URL, "details[0].resourceGroup": "g", "clusterid": ""} {
		if got := requests[0].Get(name); got != want {
			t.Errorf("%s: got %q, want %q", name, got, want)
		}
	}
}
