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
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/shapeblue/mbx/internal/errkind"
	"github.com/shapeblue/mbx/internal/guest"
	"github.com/shapeblue/mbx/internal/state"
)

// UpgradeOptions says what to upgrade.
type UpgradeOptions struct {
	// Target is an environment, or a management server by VM name or IP address.
	Target string
	// Repo is the URL of a package repository, or the directory of a local build.
	Repo string
	// Hosts are the KVM hosts to upgrade. Without them, the ones of the environment
	// and of the CloudStack database are.
	Hosts     []string
	SkipHosts bool
	// DryRun only checks, and returns what would be done.
	DryRun bool
}

// UpgradeResult is what Upgrade and Rollback did.
type UpgradeResult struct {
	Env    string `json:"env,omitempty"`
	Server string `json:"server"`
	// Servers are the other management servers.
	Servers []string `json:"other_servers,omitempty"`
	Hosts   []string `json:"hosts"`
	From    string   `json:"from"`
	To      string   `json:"to"`
	// Point is the restore point, which is a directory on the VMs.
	Point string `json:"restore_point,omitempty"`
	// SchemaDiff is the file with schema changes that CloudStack did not apply.
	SchemaDiff string   `json:"schema_diff,omitempty"`
	Warnings   []string `json:"warnings"`
}

const upgradesDir = "/root/mbx-upgrades/"

// upgradeTarget is a management server, with the environment that it belongs to.
type upgradeTarget struct {
	env *state.Env // nil for a server that mbx did not make
	ip  string
	// what the environment has besides the first management server
	servers, hosts []string
}

// findUpgradeTarget finds the management server by environment, VM name or IP address.
func (c *Core) findUpgradeTarget(ctx context.Context, name string) (upgradeTarget, error) {
	envs, err := c.store.List()
	if err != nil {
		return upgradeTarget{}, err
	}
	defined, err := c.vms(ctx, envs...)
	if err != nil {
		return upgradeTarget{}, err
	}
	for _, env := range envs {
		servers := env.With(state.Management)
		if len(servers) == 0 {
			if env.Name == name {
				return upgradeTarget{}, fmt.Errorf("%w: %s has no management server", errkind.ErrUsage, name)
			}
			continue
		}
		server := c.vmStatus(ctx, servers[0], defined)
		if name != env.Name && name != server.Name && (name != server.IP || name == "") {
			continue
		}
		if env.Hypervisor == "simulator" {
			return upgradeTarget{}, fmt.Errorf("%w: a simulator has no packages to upgrade, deploy another one", errkind.ErrUsage)
		}
		if env.Status == state.Deploying || env.Status == state.Failed {
			return upgradeTarget{}, fmt.Errorf("%w: environment %s is %s", errkind.ErrConflict, env.Name, env.Status)
		}
		if server.IP == "" {
			return upgradeTarget{}, errkind.WithFix(fmt.Errorf("%w: %s is not running", errkind.ErrConflict, server.Name), "run 'mbx start "+env.Name+"'")
		}
		target := upgradeTarget{env: &env, ip: server.IP}
		for _, vm := range env.VMs {
			if vm.Name == server.Name || (env.Hypervisor != "kvm" && !vm.Has(state.Management)) {
				continue
			}
			status := c.vmStatus(ctx, vm, defined)
			if status.IP == "" {
				return upgradeTarget{}, errkind.WithFix(fmt.Errorf("%w: %s is not running", errkind.ErrConflict, vm.Name), "run 'mbx start "+env.Name+"'")
			}
			if vm.Has(state.Management) {
				target.servers = append(target.servers, status.IP)
			} else {
				target.hosts = append(target.hosts, status.IP)
			}
		}
		return target, nil
	}
	address := c.Address(ctx, name)
	if _, err := netip.ParseAddr(address); err != nil && !strings.Contains(address, ".") {
		return upgradeTarget{}, errkind.WithFix(fmt.Errorf("%w: environment or management server %q", errkind.ErrNotFound, name), "see the environments with 'mbx list'")
	}
	return upgradeTarget{ip: address}, nil
}

// upgradeMachine is a VM to upgrade, with what the check found.
type upgradeMachine struct {
	ip     string
	system guest.System
	found  map[string]string
}

// useTarget does what use does, for a target that can have no environment.
func (c *Core) useTarget(target upgradeTarget) (release func(), err error) {
	if target.env == nil {
		return func() {}, c.CheckPerson("upgrade for a server that mbx did not make")
	}
	_, release, err = c.use(target.env.Name)
	return release, err
}

// saveRepo saves where the packages of an environment are from now.
func (c *Core) saveRepo(name, repo string) error {
	return c.store.Update(name, func(env *state.Env) { env.Repo, env.HostRepo = repo, "" })
}

// detectSystem asks a VM for its OS, as mbx may not have made it.
func (c *Core) detectSystem(ctx context.Context, host string) (guest.System, error) {
	values, err := c.query(ctx, host, `. /etc/os-release && echo "mbx:os=$ID $ID_LIKE" && echo "mbx:name=$PRETTY_NAME"`, nil)
	if err != nil {
		return guest.System{}, err
	}
	for _, id := range strings.Fields(values["os"]) {
		switch id {
		case "rhel", "centos", "fedora":
			return guest.EL, nil
		case "debian", "ubuntu":
			return guest.Ubuntu, nil
		}
	}
	return guest.System{}, fmt.Errorf("%w: %s has %q, which is not supported", errkind.ErrUsage, host, values["name"])
}

// Upgrade installs other packages on a running management server and its KVM hosts.
// Guest VMs keep running.
func (c *Core) Upgrade(ctx context.Context, options UpgradeOptions) (result UpgradeResult, err error) {
	repo := strings.TrimRight(options.Repo, "/")
	if !strings.Contains(repo, "://") {
		// Fail early when it has nothing for any system
		_, elErr := findPackages(repo, guest.EL)
		if _, err := findPackages(repo, guest.Ubuntu); err != nil && elErr != nil {
			return result, elErr
		}
	}
	if len(options.Hosts) > 0 {
		if err := c.CheckPerson("--hosts"); err != nil {
			return result, err
		}
	}
	target, err := c.findUpgradeTarget(ctx, options.Target)
	if err != nil {
		return result, err
	}
	release, err := c.useTarget(target)
	if err != nil {
		return result, err
	}
	defer release()
	id := time.Now().UTC().Format("20060102150405")
	// Check everything before the first change
	check := func(ctx context.Context, host string) (upgradeMachine, error) {
		m := upgradeMachine{ip: host}
		var err error
		if m.system, err = c.detectSystem(ctx, host); err != nil {
			return m, err
		}
		source, err := findPackages(repo, m.system)
		if err != nil {
			return m, err
		}
		if len(source.files) > 0 {
			// Beside the packages that are installed now, which a rollback needs
			source.dir = packageDir + "-" + id
			source.url = "file://" + source.dir
		}
		if err := c.copyPackages(ctx, c.hostOutput(host), host, source); err != nil {
			return m, fmt.Errorf("%s: %w", host, err)
		}
		m.found, err = c.query(ctx, host, m.system.UpgradeCheck, map[string]string{"REPO": source.url})
		return m, err
	}
	c.logf("Checking management server %s", target.ip)
	server, err := check(ctx, target.ip)
	if err != nil {
		return result, err
	}
	if server.found["management"] == "" {
		return result, fmt.Errorf("%w: %s has no management server", errkind.ErrUsage, target.ip)
	}
	if compareVersions(server.found["available"], server.found["installed"]) < 0 {
		return result, fmt.Errorf("%w: version %s of the packages is older than %s, which is installed; CloudStack cannot go back to it with its database",
			errkind.ErrConflict, server.found["available"], server.found["installed"])
	}
	hosts := options.Hosts
	if len(hosts) == 0 && !options.SkipHosts {
		hosts = append(target.hosts, strings.Fields(server.found["hosts"])...)
		slices.Sort(hosts)
		hosts = slices.Compact(hosts)
		if len(hosts) == 0 {
			c.logf("Warning: found no KVM hosts, so only the management server is upgraded")
		}
	}
	// The database knows the servers that mbx did not make
	others := append(target.servers, strings.Fields(server.found["servers"])...)
	slices.Sort(others)
	others = slices.DeleteFunc(slices.Compact(others), func(other string) bool { return other == target.ip })
	// An all-in-one box is upgraded as the management server
	hosts = slices.DeleteFunc(slices.Clone(hosts), func(host string) bool { return host == target.ip })
	// The first management server, the other ones, and the hosts
	rest := slices.Concat(others, hosts)
	machines := make([]upgradeMachine, len(rest)+1)
	machines[0] = server
	err = inParallel(ctx, len(rest), func(ctx context.Context, i int) error {
		c.logf("Checking %s", rest[i])
		var err error
		machines[i+1], err = check(ctx, rest[i])
		return err
	})
	if err != nil {
		return result, err
	}
	result = UpgradeResult{Server: target.ip, Servers: others, Hosts: hosts, From: server.found["installed"], To: server.found["available"], Point: upgradesDir + id, Warnings: []string{}}
	if target.env != nil {
		result.Env = target.env.Name
	}
	for _, m := range machines {
		if m.found["rollback"] == "" {
			result.warn(c, "the repository of %s no longer has its installed packages, so --rollback will not be possible", m.ip)
		}
	}

	if options.DryRun {
		result.Point = ""
		// The check needed the packages of a local build on the VMs
		err := inParallel(ctx, len(machines), func(ctx context.Context, i int) error {
			return c.runScript(ctx, c.hostOutput(machines[i].ip), machines[i].ip, "rm -rf "+packageDir+"-"+id, nil)
		})
		return result, err
	}

	c.logf("Upgrading from %s to %s", result.From, result.To)
	run := func(ctx context.Context, m upgradeMachine, script string) error {
		return c.runScript(ctx, c.hostOutput(m.ip), m.ip, script,
			map[string]string{"POINT": id, "REPO": m.found["repo"], "HOSTS": strings.Join(hosts, " "), "SERVERS": strings.Join(others, " ")})
	}
	err = inParallel(ctx, len(machines), func(ctx context.Context, i int) error {
		if err := run(ctx, machines[i], machines[i].system.UpgradePrepare); err != nil {
			return errkind.AtStep(fmt.Errorf("preparing %s, nothing was changed: %w", machines[i].ip, err), "download packages")
		}
		return nil
	})
	if err != nil {
		return result, err
	}

	if err = c.stopManagement(ctx, machines[:len(others)+1]); err == nil {
		err = run(ctx, server, guest.SaveDatabases)
	}
	if err != nil {
		err = errkind.AtStep(fmt.Errorf("saving the databases, so nothing was upgraded: %w", err), "save databases")
		for _, m := range machines[:len(others)+1] {
			err = errors.Join(err, c.startServices(context.WithoutCancel(ctx), m.ip, id))
		}
		return result, err
	}

	defer func() {
		if err != nil {
			err = errkind.WithFix(err, fmt.Sprintf("go back with 'mbx upgrade %s --rollback'", options.Target))
		}
	}()
	c.logf("Upgrading management server %s", target.ip)
	if err := run(ctx, server, server.system.Upgrade); err != nil {
		return result, errkind.AtStep(fmt.Errorf("upgrading %s: %w", target.ip, err), "install packages")
	}
	// Another version can need another template, and does not start without it
	if err := c.seedSystemVMTemplate(ctx, c.hostOutput(target.ip), target.ip); err != nil {
		result.warn(c, "%v", err)
	}
	if err := c.startManagement(ctx, target.ip, id); err != nil {
		return result, err
	}
	err = inParallel(ctx, len(rest), func(ctx context.Context, i int) error {
		c.logf("Upgrading %s", rest[i])
		if err := run(ctx, machines[i+1], machines[i+1].system.Upgrade); err != nil {
			return errkind.AtStep(fmt.Errorf("upgrading %s: %w", rest[i], err), "install packages")
		}
		if i >= len(others) {
			return c.startServices(ctx, rest[i], id)
		}
		if err := c.seedSystemVMTemplate(ctx, c.hostOutput(rest[i]), rest[i]); err != nil {
			result.warn(c, "%v", err)
		}
		return c.startManagement(ctx, rest[i], id)
	})
	if err != nil {
		return result, err
	}
	if err := c.afterUpgrade(ctx, server.system, target, &result); err != nil {
		return result, err
	}
	schema, err := c.query(ctx, target.ip, `set -e
point=/root/mbx-upgrades/$POINT
version=$(mysql -u root -N -B -e "SELECT version FROM cloud.version ORDER BY id DESC LIMIT 1")
if [[ "$version" == "$(cat "$point/version")" && -s "$point/schema.diff" ]]; then
  echo "mbx:diff=$point/schema.diff"
fi
`, map[string]string{"POINT": id})
	if err != nil {
		return result, err
	}
	if result.SchemaDiff = schema["diff"]; result.SchemaDiff != "" {
		result.warn(c, "the packages have schema changes that CloudStack did not apply, as its version is the same. "+
			"Apply them by hand from %s on %s, or deploy a new environment", result.SchemaDiff, target.ip)
	}
	if target.env != nil {
		return result, c.saveRepo(target.env.Name, options.Repo)
	}
	return result, nil
}

// Rollback goes back to the versions and databases of before the last upgrade.
func (c *Core) Rollback(ctx context.Context, name string) (result UpgradeResult, err error) {
	target, err := c.findUpgradeTarget(ctx, name)
	if err != nil {
		return result, err
	}
	release, err := c.useTarget(target)
	if err != nil {
		return result, err
	}
	defer release()
	system, err := c.detectSystem(ctx, target.ip)
	if err != nil {
		return result, err
	}
	values, err := c.query(ctx, target.ip, `set -e
cd /root/mbx-upgrades 2>/dev/null || exit 0
for point in $(ls -r); do
  if [[ -f "$point/databases.sql.gz" && ! -f "$point/rolled-back" ]]; then
    echo "mbx:point=$point"
    echo "mbx:hosts=$(cat "$point/hosts")"
    echo "mbx:servers=$(cat "$point/servers" 2>/dev/null)"
    echo "mbx:installed=$(rpm -q --qf '%{VERSION}-%{RELEASE}' cloudstack-common 2>/dev/null || dpkg-query -W -f '${Version}' cloudstack-common)"
    echo "mbx:previous=$(sed -n 's/^cloudstack-common[-=]//p' "$point/packages")"
    echo "mbx:repo=$(grep -ohE '(http|https|file)://[^ ]+' "$point"/cloudstack.* | head -1)"
    exit
  fi
done
`, nil)
	if err != nil {
		return result, err
	}
	id := values["point"]
	if id == "" {
		return result, fmt.Errorf("%w: %s has no upgrade to roll back", errkind.ErrConflict, name)
	}
	hosts := append([]string{}, strings.Fields(values["hosts"])...)
	others := strings.Fields(values["servers"])
	rest := slices.Concat(others, hosts)
	result = UpgradeResult{Server: target.ip, Servers: others, Hosts: hosts, From: values["installed"], To: values["previous"], Point: upgradesDir + id, Warnings: []string{}}
	if target.env != nil {
		result.Env = target.env.Name
	}
	c.logf("Rolling back to %s. What was changed in CloudStack since the upgrade is lost", result.To)
	// They must not use the database while it is replaced
	stop := []upgradeMachine{}
	for _, ip := range others {
		stop = append(stop, upgradeMachine{ip: ip})
	}
	if err := c.stopManagement(ctx, stop); err != nil {
		return result, err
	}
	if err := c.runScript(ctx, c.hostOutput(target.ip), target.ip, system.Rollback, map[string]string{"POINT": id}); err != nil {
		return result, fmt.Errorf("rolling back %s: %w", target.ip, err)
	}
	if err := c.startManagement(ctx, target.ip, id); err != nil {
		return result, err
	}
	err = inParallel(ctx, len(rest), func(ctx context.Context, i int) error {
		system, err := c.detectSystem(ctx, rest[i])
		if err != nil {
			return err
		}
		if err := c.runScript(ctx, c.hostOutput(rest[i]), rest[i], system.Rollback, map[string]string{"POINT": id}); err != nil {
			return fmt.Errorf("rolling back %s: %w", rest[i], err)
		}
		if i < len(others) {
			return c.startManagement(ctx, rest[i], id)
		}
		return c.startServices(ctx, rest[i], id)
	})
	if err != nil {
		return result, err
	}
	if err := c.afterUpgrade(ctx, system, target, &result); err != nil {
		return result, err
	}
	// The last step, so that a rollback that failed can be tried again
	if err := c.runScript(ctx, c.progress, target.ip, "touch /root/mbx-upgrades/$POINT/rolled-back", map[string]string{"POINT": id}); err != nil {
		return result, err
	}
	if target.env != nil {
		return result, c.saveRepo(target.env.Name, values["repo"])
	}
	return result, nil
}

// stopManagement stops all management servers, so that none uses the database.
func (c *Core) stopManagement(ctx context.Context, servers []upgradeMachine) error {
	return inParallel(ctx, len(servers), func(ctx context.Context, i int) error {
		c.logf("Stopping management server %s", servers[i].ip)
		return c.runScript(ctx, c.hostOutput(servers[i].ip), servers[i].ip, "systemctl stop cloudstack-management cloudstack-usage", nil)
	})
}

// startServices starts what ran on a VM before the upgrade.
func (c *Core) startServices(ctx context.Context, host, point string) error {
	return c.runScript(ctx, c.hostOutput(host), host, `set -ex
services=$(cat "/root/mbx-upgrades/$POINT/services")
[[ -z "$services" ]] || systemctl start $services
`, map[string]string{"POINT": point})
}

// startManagement starts the management server and waits for its API, which comes up
// after it has upgraded its database.
func (c *Core) startManagement(ctx context.Context, host, point string) error {
	if err := c.runScript(ctx, c.hostOutput(host), host, "systemctl start cloudstack-management", nil); err != nil {
		return err
	}
	if err := c.startServices(ctx, host, point); err != nil {
		return err
	}
	c.logf("Waiting for the management server, which can upgrade its database now")
	return c.waitForManagement(ctx, host)
}

// waitForManagement waits for the API of a management server.
func (c *Core) waitForManagement(ctx context.Context, host string) error {
	err := c.runScript(ctx, c.hostOutput(host), host, `
for _ in $(seq 360); do
  # Without a login, the API answers 401 when it is up
  code=$(curl -s -m 10 -o /dev/null -w '%{http_code}' 'http://localhost:8080/client/api?command=listCapabilities' || true)
  [[ "$code" != 401 ]] || exit 0
  restarts=$(systemctl show -p NRestarts --value cloudstack-management)
  if [[ "${restarts:-0}" -gt 0 ]] || ! systemctl is-active -q cloudstack-management; then
    echo "The management server stopped:"
    grep -E 'ERROR|Caused by|Exception' /var/log/cloudstack/management/management-server.log | tail -n 30
    exit 1
  fi
  sleep 5
done
echo "No answer in 30 minutes, see /var/log/cloudstack/management/management-server.log"
exit 1
`, nil)
	if err != nil {
		return errkind.AtStep(fmt.Errorf("the management server on %s did not start: %w", host, err), "start the management server")
	}
	c.logf("Management server %s is up", host)
	return nil
}

// afterUpgrade waits for the hosts, and installs the Marvin of the packages.
func (c *Core) afterUpgrade(ctx context.Context, system guest.System, target upgradeTarget, result *UpgradeResult) error {
	output := c.hostOutput(target.ip)
	return inParallel(ctx, 2, func(ctx context.Context, i int) error {
		if i == 0 {
			c.logf("Waiting for the hosts to connect")
			err := c.runScript(ctx, output, target.ip, `
for _ in $(seq 60); do
  down=$(mysql -u root -N -B -e "SELECT private_ip_address FROM cloud.host WHERE type='Routing' AND hypervisor_type='KVM' AND removed IS NULL AND resource_state='Enabled' AND status<>'Up'") || exit 1
  [[ -n "$down" ]] || exit 0
  sleep 5
done
echo "Not connected:" $down
exit 1
`, nil)
			if err != nil && ctx.Err() == nil {
				result.warn(c, "not all hosts are connected to the management server")
			}
			return ctx.Err()
		}
		marvin := "if [[ ! -d /usr/share/cloudstack-marvin || ! -d /marvin ]]; then exit 0; fi\n" + system.Marvin
		if err := c.runScript(ctx, output, target.ip, marvin, nil); err != nil && ctx.Err() == nil {
			result.warn(c, "could not install Marvin, so its tests cannot be run: %v", err)
		}
		return ctx.Err()
	})
}

func (r *UpgradeResult) warn(c *Core, format string, args ...any) {
	message := fmt.Sprintf(format, args...)
	c.logf("Warning: %s", message)
	c.warnings.Lock()
	defer c.warnings.Unlock()
	r.Warnings = append(r.Warnings, message)
}

// query runs a script that prints its results as lines with "mbx:<name>=<value>".
func (c *Core) query(ctx context.Context, host, script string, variables map[string]string) (map[string]string, error) {
	output := new(bytes.Buffer)
	if err := c.runScript(ctx, output, host, script, variables); err != nil {
		if message := strings.TrimSpace(output.String()); message != "" && ctx.Err() == nil {
			lines := strings.Split(message, "\n")
			return nil, fmt.Errorf("%s: %s (%w)", host, strings.Join(lines[max(0, len(lines)-5):], "; "), err)
		}
		return nil, fmt.Errorf("%s: %w", host, err)
	}
	values := map[string]string{}
	for _, line := range strings.Split(output.String(), "\n") {
		if result, ok := strings.CutPrefix(line, "mbx:"); ok {
			name, value, _ := strings.Cut(result, "=")
			values[name] = strings.TrimSpace(value)
		}
	}
	return values, nil
}

func (c *Core) hostOutput(host string) io.Writer {
	return &prefixWriter{prefix: host + ": ", w: c.progress}
}

var versionNumbers = regexp.MustCompile(`^[0-9]+(\.[0-9]+)*`)

// compareVersions compares the CloudStack versions of two packages, without their
// release, as that does not change the database.
func compareVersions(a, b string) int {
	numbers := func(version string) []int {
		list := []int{}
		for _, part := range strings.Split(versionNumbers.FindString(version), ".") {
			n, _ := strconv.Atoi(part) // 0 for a version that is not a number
			list = append(list, n)
		}
		return list
	}
	return slices.Compare(numbers(a), numbers(b))
}
