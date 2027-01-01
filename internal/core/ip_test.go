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
	"context"
	"errors"
	"os/exec"
	"strings"
	"sync"
	"testing"

	"github.com/shapeblue/mbx/internal/config"
	"github.com/shapeblue/mbx/internal/errkind"
	"github.com/shapeblue/mbx/internal/infra"
)

const netXML = "virsh -c test:/// net-dumpxml monkeynet"

func dumpXML(prefix string) string {
	return "<network><ip address='" + prefix + ".0.1' netmask='255.255.0.0'></ip></network>"
}

func TestReserveIPOnOtherNetwork(t *testing.T) {
	core := newCore(t, fakeRunner{netXML: dumpXML("10.9")}, nil)
	got, err := core.ReserveIP(context.Background(), "veeam", "", "")
	if err != nil || got.IP.String() != "10.9.0.2" {
		t.Errorf("got %+v, %v", got, err)
	}
	if _, err := core.ReserveIP(context.Background(), "minio", "172.20.0.5", ""); !errors.Is(err, errkind.ErrUsage) {
		t.Errorf("an address of another network: got %v", err)
	}
}

func TestReserveIP(t *testing.T) {
	ctx := context.Background()
	// 172.20.0.3 is in use by something that has no reservation
	core := newCore(t, fakeRunner{netXML: dumpXML("172.20"), "ping -c 1 -W 1 172.20.0.3": ""}, nil)
	for _, test := range []struct {
		name, ip, mac, want string
		err                 error
	}{
		{name: "veeam", want: "172.20.0.2"},
		{name: "linstor", want: "172.20.0.4"},
		{name: "minio", ip: "172.20.0.49", want: "172.20.0.49"},
		{name: "veeam", err: errkind.ErrConflict},
		{name: "other", ip: "172.20.0.49", err: errkind.ErrConflict},
		{name: "other", ip: "172.20.0.3", err: errkind.ErrConflict},
		{name: "other", ip: "172.20.0.1", err: errkind.ErrUsage},
		{name: "other", ip: "172.20.0.50", err: errkind.ErrUsage},
		{name: "other", ip: "nonsense", err: errkind.ErrUsage},
		{name: "other", mac: "nonsense", err: errkind.ErrUsage},
		{name: "Not OK", err: errkind.ErrUsage},
		{name: "", err: errkind.ErrUsage},
	} {
		got, err := core.ReserveIP(ctx, test.name, test.ip, test.mac)
		if !errors.Is(err, test.err) || (err == nil && got.IP.String() != test.want) {
			t.Errorf("%+v: got %+v, %v", test, got, err)
		}
	}

	if _, err := core.ReleaseIP(ctx, "172.20.0.4"); err != nil {
		t.Error(err)
	}
	if _, err := core.ReleaseIP(ctx, "linstor"); !errors.Is(err, errkind.ErrNotFound) {
		t.Errorf("releasing twice: got %v", err)
	}
	if got, err := core.ReserveIP(ctx, "again", "", ""); err != nil || got.IP.String() != "172.20.0.4" {
		t.Errorf("a released address is not used again: %+v, %v", got, err)
	}
}

func TestReserveIPAtTheSameTime(t *testing.T) {
	core := newCore(t, fakeRunner{netXML: dumpXML("172.20")}, nil)
	var wg sync.WaitGroup
	for _, name := range strings.Fields("a b c d e f g h i j") {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := core.ReserveIP(context.Background(), name, "", ""); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	reserved, err := core.ReservedIPs()
	if err != nil || len(reserved) != 10 || reserved[9].IP.String() != "172.20.0.11" {
		t.Errorf("got %v, %v", reserved, err)
	}
}

func TestReserveIPFailsWithDHCP(t *testing.T) {
	core := newCore(t, fakeRunner{netXML: dumpXML("172.20")}, nil)
	if _, err := core.ReserveIP(context.Background(), "veeam", "", "52:54:00:00:00:01"); err == nil {
		t.Error("expected an error")
	}
	if reserved, _ := core.ReservedIPs(); len(reserved) != 0 {
		t.Errorf("a failed reservation was kept: %v", reserved)
	}
}

// testDriver runs virsh on libvirt's test driver, which keeps nothing between calls.
// So each call defines the network again and shows it at the end.
type testDriver struct {
	t    *testing.T
	xml  string
	seen []string
}

func (d *testDriver) Output(ctx context.Context, name string, args ...string) (string, error) {
	if name != "virsh" {
		return "", errors.New("not in this test")
	}
	if args[2] == "net-list" {
		return infra.Network + "\n", nil
	}
	for i, arg := range args {
		args[i] = "'" + arg + "'"
	}
	script := "net-define " + d.xml + "; net-start monkeynet; " + strings.Join(args[2:], " ") + "; net-dumpxml monkeynet"
	out, err := exec.CommandContext(ctx, "virsh", "-c", "test:///default", script).CombinedOutput()
	d.seen = append(d.seen, string(out))
	return string(out), err
}

func (d *testDriver) Run(context.Context, infra.Command) error {
	return errors.New("not in this test")
}

func TestReserveIPUpdatesLibvirt(t *testing.T) {
	if _, err := exec.LookPath("virsh"); err != nil {
		t.Skip("virsh is not installed")
	}
	driver := &testDriver{t: t, xml: "../../monkeynet.xml"}
	core := New(&config.Config{BoxesDir: t.TempDir(), LibvirtURI: "test:///default"}, Options{Runner: driver})
	if _, err := core.ReserveIP(context.Background(), "veeam", "", "52:54:00:AA:00:01"); err != nil {
		t.Fatal(err, driver.seen)
	}
	want := "<host mac='52:54:00:aa:00:01' name='veeam' ip='172.20.0.2'/>"
	if !strings.Contains(driver.seen[len(driver.seen)-1], want) {
		t.Errorf("%s is not in the network:\n%s", want, driver.seen[len(driver.seen)-1])
	}
}
