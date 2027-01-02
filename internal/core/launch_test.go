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
	"crypto/md5"
	"crypto/sha512"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shapeblue/mbx/internal/cloudstack"
	"github.com/shapeblue/mbx/internal/errkind"
	"github.com/shapeblue/mbx/internal/state"
)

type fakeZones struct {
	pools     []cloudstack.Storage
	failPools error
	url       string
	config    *cloudstack.Config
	err       error
	calls     []string
}

func (f *fakeZones) WaitForAPI(context.Context, time.Duration) error {
	f.calls = append(f.calls, "wait")
	return nil
}

func (f *fakeZones) ChangeSettings(context.Context, *cloudstack.Config) error {
	f.calls = append(f.calls, "settings")
	return nil
}

func (f *fakeZones) Launch(_ context.Context, config *cloudstack.Config) error {
	f.config, f.calls = config, append(f.calls, "zone")
	return f.err
}

func TestLaunch(t *testing.T) {
	core, runner := deployCore(t)
	zones := &fakeZones{}
	core.newZoneMaker = func(url string) zoneMaker { zones.url = url; return zones }
	env, err := core.Deploy(context.Background(), standard)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := core.Launch(context.Background(), env.Name); !errors.Is(err, errkind.ErrConflict) {
		t.Errorf("with a stopped management server: got %v", err)
	}

	runner.running = env.Name + "-mgmt1"
	metadata, downloads := serveTemplate(t, "template")
	runner.metadata, core.cacheDir = metadata, t.TempDir()
	zones.err = errors.New("no zone")
	if _, err := core.Launch(context.Background(), env.Name); err == nil {
		t.Error("expected an error")
	}
	if saved, _ := core.store.Get(env.Name); saved.Status != state.Deployed {
		t.Errorf("status after a failure is %q", saved.Status)
	}

	// Marvin is optional
	zones.err, zones.calls, runner.fail = nil, nil, "marvin.marvinPlugin"
	server, err := core.Launch(context.Background(), env.Name)
	if err != nil || server.URL != "http://10.5.0.60:8080/client" {
		t.Errorf("got %+v, %v", server, err)
	}
	if zones.url != "http://10.5.0.60:8096/client/api" || zones.config.Zones[0].Pods[0].Clusters[0].Hosts[1].URL != "http://10.5.0.72" {
		t.Errorf("got %+v", zones)
	}
	if !strings.Contains(runner.scripts["10.5.0.60"], "marvin.cfg") {
		t.Error("marvin.cfg was not copied")
	}
	if got := runner.scripts["10.5.0.60"]; !strings.Contains(got, "/sysvm.qcow2.bz2 root@10.5.0.60:"+systemVMDir) {
		t.Error("the system VM template was not copied")
	}
	if got := strings.Join(zones.calls, " "); got != "wait settings wait zone" {
		t.Errorf("did %s", got)
	}
	if !strings.Contains(runner.scripts["10.5.0.60"], "systemctl restart cloudstack-management") {
		t.Error("did not restart the management server after the settings changed")
	}
	if downloads.Load() != 1 {
		t.Errorf("downloaded the template %d times", downloads.Load())
	}
	if saved, _ := core.store.Get(env.Name); saved.Status != state.Launched {
		t.Errorf("status is %q", saved.Status)
	}
}

// serveTemplate serves a system VM template. It returns the metadata for it and the
// number of downloads.
func serveTemplate(t *testing.T, content string) (string, *atomic.Int32) {
	downloads := new(atomic.Int32)
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		downloads.Add(1)
		fmt.Fprint(w, content)
	}))
	t.Cleanup(web.Close)
	return fmt.Sprintf("[default]\nversion = 4.22\n\n[kvm-aarch64]\ndownloadurl = x\nchecksum = y\n\n"+
		"[kvm-x86_64]\nchecksum = %x\ndownloadurl = %s/sysvm.qcow2.bz2\nfilename = sysvm.qcow2.bz2\n",
		sha512.Sum512([]byte("template")), web.URL), downloads
}

func TestDownloadTemplateWrongChecksum(t *testing.T) {
	core, _ := deployCore(t)
	core.cacheDir = t.TempDir()
	metadata, _ := serveTemplate(t, "something else")
	template, err := parseSystemVMMetadata(metadata)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := core.downloadTemplate(context.Background(), template); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Errorf("got %v", err)
	}
	if files, _ := os.ReadDir(core.cacheDir); len(files) != 0 {
		t.Errorf("left %v", files)
	}
}

func TestParseSystemVMMetadata(t *testing.T) {
	old, err := parseSystemVMMetadata("[kvm]\ntemplatename = a\nchecksum = 12\ndownloadurl = https://x/y/vm.bz2\n")
	if err != nil || old != (systemVMTemplate{"vm.bz2", "https://x/y/vm.bz2", "12"}) {
		t.Errorf("got %+v, %v", old, err)
	}
	if _, err := parseSystemVMMetadata("[vmware]\nchecksum = 12\ndownloadurl = https://x/vm.ova\n"); err == nil {
		t.Error("expected an error")
	}
}

// CloudStack 4.20 has MD5 checksums.
func TestDownloadTemplateChecksums(t *testing.T) {
	core, _ := deployCore(t)
	metadata, downloads := serveTemplate(t, "template")
	template, err := parseSystemVMMetadata(metadata)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		checksum string
		ok       bool
	}{
		{fmt.Sprintf("%x", md5.Sum([]byte("template"))), true},
		{fmt.Sprintf("%x", md5.Sum([]byte("other"))), false},
		{"12", false},
	} {
		core.cacheDir = t.TempDir()
		template.checksum = test.checksum
		if _, err := core.downloadTemplate(context.Background(), template); (err == nil) != test.ok {
			t.Errorf("%s: got %v", test.checksum, err)
		}
	}
	if downloads.Load() != 2 {
		t.Errorf("downloaded %d times", downloads.Load())
	}
}

func (z *fakeZones) AddPools(pools []cloudstack.Storage) (bool, error) {
	z.pools = append(z.pools, pools...)
	return z.failPools == nil, z.failPools
}
