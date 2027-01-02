// Licensed to the Apache Software Foundation (ASF) under one
// or more contributor license agreements.  See the NOTICE file
// distributed with this work for additional information
// regarding copyright ownership.  The ASF licenses this file
// to you under the Apache License, Version 2.0 (the
// "License"); you may not use this file except in compliance
// with the License.  You may obtain a copy of the License at
//
//	http://www.apache.org/licenses/LICENSE-2.0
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
	"errors"
	"net/netip"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/shapeblue/mbx/internal/errkind"
	"github.com/shapeblue/mbx/internal/state"
)

// libvirtNetwork is a network that can change.
type libvirtNetwork struct {
	fakeRunner
	saved, live string
	active      bool
	changes     []string
	// fail is the range that cannot start
	fail string
}

func (n *libvirtNetwork) Output(ctx context.Context, name string, args ...string) (string, error) {
	if name != "virsh" {
		return n.fakeRunner.Output(ctx, name, args...)
	}
	switch args[2] {
	case "net-list":
		if n.active || args[len(args)-1] == "--all" {
			return "monkeynet\n", nil
		}
		return "\n", nil
	case "net-dumpxml":
		if n.active && args[3] != "--inactive" {
			return n.live, nil
		}
		return n.saved, nil
	case "net-define":
		data, err := os.ReadFile(args[3])
		n.saved = string(data)
		n.changes = append(n.changes, "define")
		return "", err
	case "net-destroy":
		if !n.active {
			return "", errors.New("not active")
		}
		n.active = false
		n.changes = append(n.changes, "stop")
		return "", nil
	case "net-start":
		if n.fail != "" && strings.Contains(n.saved, n.fail) {
			return "", errors.New("already in use")
		}
		n.active, n.live = true, n.saved
		n.changes = append(n.changes, "start")
		return "", nil
	case "net-autostart":
		return "", nil
	}
	return n.fakeRunner.Output(ctx, name, args...)
}

const definition = `<network><name>monkeynet</name><bridge name='virbr1' stp='off'/><mac address='52:54:00:17:22:00'/>
<ip address='172.20.0.1' netmask='255.255.0.0'><dhcp><range start='172.20.0.50' end='172.20.0.254'/>
<host mac='52:54:00:00:00:01' name='veeam' ip='172.20.0.9'/></dhcp></ip></network>`

const allRoutes = "ip -o -4 route show table all"

func networkCore(t *testing.T) (*Core, *libvirtNetwork) {
	t.Helper()
	network := &libvirtNetwork{saved: definition, live: definition, active: true, fakeRunner: fakeRunner{
		"virsh -c test:/// list --name":          "other\n\n",
		"virsh -c test:/// domiflist other":      " vnet0  network  default  virtio  52:54:00:00:00:09\n",
		"virsh -c test:/// domiflist env-mgmt1":  " vnet1  network  monkeynet  virtio  52:54:00:00:00:08\n",
		"virsh -c test:/// domiflist on-bridge1": " vnet1  bridge  virbr1  virtio  52:54:00:00:00:08\n",
		allRoutes: "default via 192.168.1.1 dev wlan0\n172.20.0.0/16 dev virbr1\n172.28.0.0/16 dev br-1\n172.30.5.0/24 via 10.9.0.1 dev tun0\n" +
			"10.0.0.0/8 dev tun0\n172.31.0.1 dev tun0\n",
	}}
	core := newCore(t, nil, map[string][]string{"qa1-old-1-kvm": {"env-mgmt1"}, "qa2-new-1-kvm": {"new-mgmt1"}})
	core.runner, core.libvirt.Runner = network, network
	config := `{"zones": [{"pods": [{"gateway": "172.20.0.1"}]}]}`
	if err := os.WriteFile(core.store.Path("qa1-old-1-kvm", "marvin.cfg"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	err := core.store.UpdateReservations(func([]state.Reservation) ([]state.Reservation, error) {
		old := netip.MustParseAddr("172.20.0.9")
		return []state.Reservation{{Name: "veeam", IP: old, MAC: "52:54:00:00:00:01"}}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return core, network
}

func TestSetNetwork(t *testing.T) {
	ctx := context.Background()
	core, network := networkCore(t)
	if got := core.vmNetwork(ctx).String(); got != "172.20.0.0/16" {
		t.Errorf("first the network is %s", got)
	}

	change, err := core.SetNetwork(ctx, "172.29.0.0/16", true)
	if err != nil || len(network.changes) != 0 || change.Reservations[0].IP.String() != "172.29.0.9" {
		t.Errorf("dry run: got %+v, %v, changed %q", change, err, network.changes)
	}

	change, err = core.SetNetwork(ctx, "172.29.0.0/16", false)
	if err != nil {
		t.Fatal(err)
	}
	want := strings.ReplaceAll(definition, "'172.20.", "'172.29.")
	if network.live != want || !slices.Equal(network.changes, []string{"define", "stop", "start"}) {
		t.Errorf("got %q and\n%s", network.changes, network.live)
	}
	if len(change.OtherEnvs) != 1 || change.OtherEnvs[0].Env != "qa1-old-1-kvm" || change.OtherEnvs[0].Network.String() != "172.20.0.0/16" {
		t.Errorf("other environments: %v", change.OtherEnvs)
	}
	if got, _ := core.ReservedIPs(); len(got) != 1 || got[0].IP.String() != "172.29.0.9" {
		t.Errorf("reservations: %v", got)
	}
	if got := core.vmNetwork(ctx).String(); got != "172.29.0.0/16" {
		t.Errorf("then the network is %s", got)
	}

	// The environment works again after the way back
	if err := core.Start(ctx, "qa1-old-1-kvm"); !errors.Is(err, errkind.ErrConflict) || !strings.Contains(fixOf(err), "mbx network set 172.20.0.0/16") {
		t.Errorf("start on another network: got %v", err)
	}
	if _, err := core.SetNetwork(ctx, "172.20.0.0/16", false); err != nil || network.live != definition {
		t.Errorf("going back: %v\n%s", err, network.live)
	}
	if info, err := core.Network(ctx); err != nil || len(info.OtherEnvs) != 0 || info.Bridge != "virbr1" || !info.Active {
		t.Errorf("got %+v, %v", info, err)
	}
}

func TestSetNetworkRefuses(t *testing.T) {
	for _, test := range []struct {
		name, network, running string
		deploying              bool
		err                    error
		message                string
	}{
		{name: "no network", network: "172.30", err: errkind.ErrUsage},
		{name: "a smaller one", network: "172.29.0.0/24", err: errkind.ErrUsage},
		{name: "an address", network: "172.29.0.1/16", err: errkind.ErrUsage},
		{name: "a public one", network: "8.8.0.0/16", err: errkind.ErrUsage},
		{name: "IPv6", network: "fd00::/16", err: errkind.ErrUsage},
		{name: "Docker has it", network: "172.28.0.0/16", err: errkind.ErrConflict, message: "br-1"},
		{name: "a VPN has a part", network: "172.30.0.0/16", err: errkind.ErrConflict, message: "tun0"},
		{name: "a VPN has an address", network: "172.31.0.0/16", err: errkind.ErrConflict, message: "172.31.0.1"},
		{name: "a VM runs", network: "172.29.0.0/16", running: "env-mgmt1", err: errkind.ErrConflict, message: "env-mgmt1"},
		{name: "a VM on the bridge", network: "172.29.0.0/16", running: "on-bridge1", err: errkind.ErrConflict, message: "on-bridge1"},
		{name: "a deploy runs", network: "172.29.0.0/16", deploying: true, err: errkind.ErrConflict, message: "being deployed"},
	} {
		core, network := networkCore(t)
		if test.running != "" {
			network.fakeRunner["virsh -c test:/// list --name"] = "other\n" + test.running + "\n"
		}
		if test.deploying {
			if err := core.store.Save(state.Env{Name: "qa2-new-1-kvm", Kind: "qa", Hypervisor: "kvm", Status: state.Deploying}); err != nil {
				t.Fatal(err)
			}
		}
		_, err := core.SetNetwork(context.Background(), test.network, false)
		if !errors.Is(err, test.err) || !strings.Contains(err.Error(), test.message) {
			t.Errorf("%s: got %v", test.name, err)
		}
		if strings.Contains(test.message, "tun0") && !strings.Contains(fixOf(err), "172.29.0.0/16 is free") {
			t.Errorf("%s: the fix is %q", test.name, fixOf(err))
		}
		if len(network.changes) != 0 {
			t.Errorf("%s: changed %q", test.name, network.changes)
		}
	}
}

// A VPN for all of 10.0.0.0/8 does not stop the VMs from having a part of it.
func TestSetNetworkInLargerRoute(t *testing.T) {
	core, _ := networkCore(t)
	change, err := core.SetNetwork(context.Background(), "10.50.0.0/16", false)
	if err != nil || len(change.Warnings) != 1 || !strings.Contains(change.Warnings[0], "tun0") {
		t.Errorf("got %v, %v", change.Warnings, err)
	}
}

func TestSetNetworkGoesBack(t *testing.T) {
	core, network := networkCore(t)
	network.fail = "172.29."
	_, err := core.SetNetwork(context.Background(), "172.29.0.0/16", false)
	if err == nil || !strings.Contains(err.Error(), "already in use") || !strings.Contains(err.Error(), "is 172.20.0.0/16 again") {
		t.Errorf("got %v", err)
	}
	if !network.active || network.live != definition || network.saved != definition {
		t.Errorf("after %q the network is active: %v\n%s", network.changes, network.active, network.live)
	}
	if got, _ := core.ReservedIPs(); got[0].IP.String() != "172.20.0.9" {
		t.Errorf("reservations: %v", got)
	}
}

func fixOf(err error) string {
	_, fix := errkind.Details(err)
	return fix
}
