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
	"encoding/json"
	"encoding/xml"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/shapeblue/mbx/internal/errkind"
	"github.com/shapeblue/mbx/internal/infra"
	"github.com/shapeblue/mbx/internal/state"
	"slices"
)

// TestOptions says which Marvin tests to run.
type TestOptions struct {
	// Tests are files without .py, such as smoke/test_regions. Without a directory they
	// are smoke tests. None is allowed only with All, which is all smoke tests.
	Tests []string
	All   bool
	// Tags select tests in the files, such as advanced.
	Tags string
	// Limit is for each file.
	Limit time.Duration
}

// Results of a test.
const (
	TestPassed  = "passed"
	TestFailed  = "failed"
	TestSkipped = "skipped"
)

// TestCase is the result of one test.
type TestCase struct {
	File    string  `json:"file"`
	Name    string  `json:"name"`
	Result  string  `json:"result"`
	Seconds float64 `json:"seconds"`
	// Message is why it failed or was skipped. The report has all of it.
	Message string `json:"message,omitempty"`
}

// TestReport is the result of Test. It is also saved with the reports of the files.
type TestReport struct {
	Env     string     `json:"env"`
	Dir     string     `json:"dir"`
	Passed  int        `json:"passed"`
	Failed  int        `json:"failed"`
	Skipped int        `json:"skipped"`
	Tests   []TestCase `json:"tests"`
}

var (
	validTest = regexp.MustCompile(`^([A-Za-z0-9_]+/)*[A-Za-z0-9_]+$`)
	validTags = regexp.MustCompile(`^[A-Za-z0-9_=,]+$`)
)

// testPlace is where tests run.
type testPlace struct {
	vm     state.VM
	ip     string
	nose   string
	config string
	dir    string
}

// PastReport is a TestReport of before, or the one of tests that run now.
type PastReport struct {
	TestReport
	Time time.Time `json:"time"`
}

// Reports returns the test reports of an environment, newest first.
func (c *Core) Reports(name string) ([]PastReport, error) {
	if _, err := c.store.Get(name); err != nil {
		return nil, err
	}
	dirs, err := filepath.Glob(c.store.Path(name, filepath.Join("tests", "*", "results.json")))
	if err != nil {
		return nil, err
	}
	reports := []PastReport{}
	for _, path := range dirs {
		var report PastReport
		data, err := os.ReadFile(path)
		if err != nil || json.Unmarshal(data, &report.TestReport) != nil {
			continue
		}
		report.Time, _ = time.Parse("20060102150405", filepath.Base(filepath.Dir(path)))
		reports = append(reports, report)
	}
	slices.Reverse(reports) // Glob sorts them, and the names are times
	return reports, nil
}

// maxBroken is after how many files in a row that cannot be run Test gives up.
const maxBroken = 3

// files checks the options, and returns the files to run, without those of All.
func (options TestOptions) files() ([]string, error) {
	files := []string{}
	for _, test := range options.Tests {
		test = strings.TrimSuffix(test, ".py")
		if !validTest.MatchString(test) {
			return nil, fmt.Errorf("%w: invalid test %q", errkind.ErrUsage, test)
		}
		if !strings.Contains(test, "/") {
			test = "smoke/" + test
		}
		files = append(files, test)
	}
	if !validTags.MatchString(options.Tags) {
		return nil, fmt.Errorf("%w: invalid tags %q", errkind.ErrUsage, options.Tags)
	}
	if options.All == (len(files) > 0) {
		return nil, fmt.Errorf("%w: give the names of tests, or ask for all", errkind.ErrUsage)
	}
	return files, nil
}

// Test runs Marvin tests on a launched environment, one file after the other, as they
// can disturb each other. Tests that fail are in the report, and are no error.
func (c *Core) Test(ctx context.Context, name string, options TestOptions) (report TestReport, err error) {
	files, err := options.files()
	if err != nil {
		return report, err
	}
	env, release, err := c.use(name)
	if err != nil {
		return report, err
	}
	defer release()
	if env.Status != state.Launched {
		return report, errkind.WithFix(fmt.Errorf("%w: environment %s has no zone", errkind.ErrConflict, name), "run 'mbx launch "+name+"'")
	}
	zone, err := firstZone(c.store.Path(name, "marvin.cfg"))
	if err != nil {
		return report, err
	}
	place, err := c.findTestPlace(ctx, env)
	if err != nil {
		return report, err
	}
	tags, hypervisor := options.Tags, "KVM"
	if place.vm.Container {
		// As the CI of CloudStack does
		tags, hypervisor = tags+",required_hardware=false", "simulator"
	}

	available, err := c.testOutput(ctx, place, `cd "$DIR" && test -x "$NOSE" && find . -name "test_*.py" | sed "s#^./##; s#.py\$##" | sort`,
		map[string]string{"DIR": place.dir, "NOSE": place.nose})
	if err != nil {
		return report, errkind.WithFix(fmt.Errorf("%w: %s has no Marvin and tests", errkind.ErrConflict, place.vm.Name), "launch warns when it cannot install them, see its output")
	}
	known := map[string]bool{}
	for _, file := range strings.Fields(available) {
		known[file] = true
		if options.All && strings.HasPrefix(file, "smoke/") {
			files = append(files, file)
		}
	}
	for _, file := range files {
		if !known[file] {
			return report, fmt.Errorf("%w: test %s", errkind.ErrNotFound, file)
		}
	}

	if output, err := c.testOutput(ctx, place, adminKeys, map[string]string{"NOSE": place.nose}); err != nil {
		return report, errkind.AtStep(fmt.Errorf("%w: %s", err, strings.TrimSpace(output)), "make API keys for the tests")
	}

	c.logf("Waiting for a template for the tests")
	if output, err := c.testOutput(ctx, place, waitForTemplate, map[string]string{"NOSE": place.nose, "HYPERVISOR": hypervisor}); err != nil {
		if ctx.Err() != nil {
			return report, ctx.Err()
		}
		c.logf("Warning: no built-in template is ready, so tests that need one will fail: %s", strings.TrimSpace(output))
	}

	if !place.vm.Container {
		if output, err := c.testOutput(ctx, place, testISO, map[string]string{"NOSE": place.nose, "VM_IP": place.ip}); err != nil {
			if ctx.Err() != nil {
				return report, ctx.Err()
			}
			c.logf("Warning: could not make an ISO, so tests that need one will fail: %s", strings.TrimSpace(output))
		}
	}

	report = TestReport{Env: name, Tests: []TestCase{}, Dir: c.store.Path(name, filepath.Join("tests", time.Now().UTC().Format("20060102150405")))}
	if err := os.MkdirAll(report.Dir, 0o775); err != nil {
		return report, err
	}
	broken := 0 // files in a row that could not be run
	for i, file := range files {
		c.logf("Running %s (%d of %d)", file, i+1, len(files))
		cases, err := c.runTest(ctx, place, report.Dir, file, map[string]string{
			"DIR": place.dir, "NOSE": place.nose, "CONFIG": place.config, "FILE": file, "TAGS": tags, "ZONE": zone,
			"HYPERVISOR": hypervisor, "LIMIT": strconv.Itoa(int(options.Limit.Seconds())),
		})
		if ctx.Err() != nil {
			return report, ctx.Err()
		}
		broken++
		if err == nil {
			broken = 0
		} else {
			// Such as a lost connection, which must not end a run of many hours
			cases = []TestCase{{File: file, Name: filepath.Base(file), Result: TestFailed, Message: fmt.Sprintf("it could not be run: %v", err)}}
		}
		for _, test := range cases {
			switch test.Result {
			case TestPassed:
				report.Passed++
			case TestFailed:
				report.Failed++
			case TestSkipped:
				report.Skipped++
			}
			c.logf("%s: %s %s", test.Name, test.Result, test.Message)
		}
		report.Tests = append(report.Tests, cases...)
		// After each file, as all of them can take hours
		if err := state.WriteJSON(filepath.Join(report.Dir, "results.json"), report); err != nil {
			return report, err
		}
		if broken == maxBroken {
			return report, errkind.AtStep(fmt.Errorf("%d files in a row could not be run, so the rest was left out: %w", broken, err), "run tests")
		}
	}
	return report, nil
}

// adminKeys makes the API keys of the admin. Marvin does that too, but then keeps using
// the port without a login for all of that run, where many tests fail.
const adminKeys = `"$(dirname "$NOSE")/python3" - <<'EOF'
import json, urllib.parse, urllib.request
def call(command, **args):
    args.update(command=command, response="json")
    with urllib.request.urlopen("http://localhost:8096/client/api?" + urllib.parse.urlencode(args), timeout=60) as answer:
        return next(iter(json.load(answer).values()))
admin = call("listUsers", username="admin", account="admin")["user"][0]["id"]
if not call("getUserKeys", id=admin).get("userkeys", {}).get("apikey"):
    call("registerUserKeys", id=admin)
    print("made the keys")
EOF
`

// waitForTemplate waits until CloudStack has downloaded its built-in template, which
// starts only when the system VMs are up. Tests fail at once without it.
const waitForTemplate = `"$(dirname "$NOSE")/python3" - <<'EOF'
import json, os, sys, time, urllib.parse, urllib.request
query = urllib.parse.urlencode(dict(command="listTemplates", templatefilter="all", hypervisor=os.environ["HYPERVISOR"], response="json"))
end = time.time() + 15 * 60
while True:
    with urllib.request.urlopen("http://localhost:8096/client/api?" + query, timeout=60) as answer:
        templates = [t for t in json.load(answer)["listtemplatesresponse"].get("template", []) if t.get("templatetype") == "BUILTIN"]
    if any(t.get("isready") for t in templates):
        break
    if time.time() > end:
        sys.exit("; ".join(t["name"] + ": " + t.get("status", "not started") for t in templates) or "there is none")
    time.sleep(5)
EOF
`

// testISO makes the ISO of the tests and serves it from the management server, as the one
// that Marvin has the address of does not exist any more.
const testISO = `exec 2>&1
set -e
data=$("$(dirname "$NOSE")/python3" -c 'import marvin.config.test_data as t; print(t.__file__)')
file=mbx-test.iso
web=/usr/share/cloudstack-management/webapp
if [[ ! -f $web/$file ]]; then
  dir=$(mktemp -d)
  trap 'rm -rf "$dir"' EXIT
  head -c 1M /dev/urandom > "$dir/data"
  make=$(command -v genisoimage || command -v mkisofs || command -v xorrisofs)
  "$make" -quiet -R -J -V MBXTEST -o "$dir/$file" "$dir/data"
  install -m 644 "$dir/$file" "$web/$file"
fi
curl -sSf --max-time 20 -o /dev/null "http://$VM_IP:8080/client/$file"
sed -i "s#http://people.apache.org/~tsp/dummy.iso#http://$VM_IP:8080/client/$file#" "$data"
`

func (c *Core) findTestPlace(ctx context.Context, env state.Env) (testPlace, error) {
	servers := env.With(state.Management)
	if len(servers) == 0 {
		return testPlace{}, fmt.Errorf("%w: %s has no management server", errkind.ErrUsage, env.Name)
	}
	defined, err := c.vms(ctx, env)
	if err != nil {
		return testPlace{}, err
	}
	server := c.vmStatus(ctx, servers[0], defined)
	if server.IP == "" {
		return testPlace{}, errkind.WithFix(fmt.Errorf("%w: %s is not running", errkind.ErrConflict, server.Name), "run 'mbx start "+env.Name+"'")
	}
	place := testPlace{vm: servers[0], ip: server.IP, nose: "/marvin/venv/bin/nosetests", config: "/marvin/marvin.cfg", dir: "/marvin/tests"}
	if place.vm.Container {
		place.nose, place.config, place.dir = "/opt/marvin/bin/nosetests", "/root/marvin.cfg", "/artifacts/test/integration"
	}
	return place, nil
}

// runTest runs the tests of a file, and saves its report and log.
func (c *Core) runTest(ctx context.Context, place testPlace, dir, file string, variables map[string]string) ([]TestCase, error) {
	path := filepath.Join(dir, strings.ReplaceAll(file, "/", "."))
	log, err := os.Create(path + ".log")
	if err != nil {
		return nil, err
	}
	defer log.Close()
	started := time.Now()
	// The exit code says only whether tests failed, which the report does too
	err = c.runOn(ctx, log, place, `cd "$DIR"
rm -f /tmp/mbx-test.xml
timeout --kill-after=30 "$LIMIT" "$NOSE" --with-xunit --xunit-file=/tmp/mbx-test.xml --with-marvin --marvin-config="$CONFIG" \
  -s -a "tags=$TAGS" --zone="$ZONE" --hypervisor="$HYPERVISOR" "$FILE.py" </dev/null
echo "nosetests ended with code $?"
`, variables)
	if err != nil {
		return nil, err
	}
	data, err := c.testOutput(ctx, place, "cat /tmp/mbx-test.xml", nil)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err == nil {
		if err := os.WriteFile(path+".xml", []byte(data), 0o664); err != nil {
			return nil, err
		}
		var cases []TestCase
		if cases, err = parseTests(file, []byte(data)); err == nil {
			return cases, nil
		}
	}
	return []TestCase{{File: file, Name: filepath.Base(file), Result: TestFailed, Seconds: time.Since(started).Seconds(),
		Message: "the tests did not finish, see " + path + ".log"}}, nil
}

// runOn is runScript, also for containers.
func (c *Core) runOn(ctx context.Context, output *os.File, place testPlace, script string, variables map[string]string) error {
	command := c.scriptOn(place, script, variables)
	command.Output = output
	return c.runner.Run(ctx, command)
}

func (c *Core) testOutput(ctx context.Context, place testPlace, script string, variables map[string]string) (string, error) {
	command := c.scriptOn(place, script, variables)
	output := new(bytes.Buffer)
	command.Output = output
	err := c.runner.Run(ctx, command)
	return output.String(), err
}

func (c *Core) scriptOn(place testPlace, script string, variables map[string]string) infra.Command {
	args := []string{}
	for name, value := range variables {
		args = append(args, name+"="+infra.Quote(value))
	}
	command := infra.SSH(place.ip, append(args, "bash -s")...)
	if place.vm.Container {
		args = []string{"exec", "-i"}
		for name, value := range variables {
			args = append(args, "-e", name+"="+value)
		}
		command = infra.Command{Name: "docker", Args: append(args, place.vm.Name, "bash", "-s")}
	}
	command.Stdin = strings.NewReader(script)
	return command
}

// firstZone returns the name of the first zone in a Marvin config, which can start with
// comments.
func firstZone(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	lines := strings.Split(string(data), "\n")
	for i, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			lines[i] = ""
		}
	}
	var config struct {
		Zones []struct {
			Name string `json:"name"`
		} `json:"zones"`
	}
	if err := json.Unmarshal([]byte(strings.Join(lines, "\n")), &config); err != nil {
		return "", fmt.Errorf("reading %s: %w", path, err)
	}
	if len(config.Zones) == 0 {
		return "", fmt.Errorf("%s has no zones", path)
	}
	return config.Zones[0].Name, nil
}

// parseTests reads an xunit report.
func parseTests(file string, data []byte) ([]TestCase, error) {
	type problem struct {
		Message string `xml:"message,attr"`
		Text    string `xml:",chardata"`
	}
	var suite struct {
		Cases []struct {
			Name    string   `xml:"name,attr"`
			Time    float64  `xml:"time,attr"`
			Failure *problem `xml:"failure"`
			Error   *problem `xml:"error"`
			Skipped *problem `xml:"skipped"`
		} `xml:"testcase"`
	}
	if err := xml.Unmarshal(data, &suite); err != nil {
		return nil, err
	}
	cases := []TestCase{}
	for _, test := range suite.Cases {
		result := TestCase{File: file, Name: test.Name, Result: TestPassed, Seconds: test.Time}
		reason := test.Skipped
		if reason != nil {
			result.Result = TestSkipped
		}
		for _, failure := range []*problem{test.Failure, test.Error} {
			if failure != nil {
				result.Result, reason = TestFailed, failure
			}
		}
		if reason != nil {
			message := strings.TrimSpace(reason.Message)
			if message == "" {
				message = strings.TrimSpace(reason.Text)
			}
			message, _, _ = strings.Cut(message, "\n")
			if runes := []rune(message); len(runes) > 300 {
				message = string(runes[:300]) + "…"
			}
			result.Message = message
		}
		cases = append(cases, result)
	}
	return cases, nil
}
