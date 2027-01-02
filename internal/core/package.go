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
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/shapeblue/mbx/internal/errkind"
	"github.com/shapeblue/mbx/internal/guest"
	"github.com/shapeblue/mbx/internal/infra"
	"github.com/shapeblue/mbx/internal/state"
	"io/fs"
	"slices"
)

// builderImages has the image that builds the packages for each distribution. Images
// without a registry are made here, from files/builders.
var builderImages = map[string]string{
	"el7":           "ghcr.io/shapeblue/centos7-cloudstack-builder",
	"el8":           "ghcr.io/shapeblue/centos8-cloudstack-builder",
	"el9":           "ghcr.io/shapeblue/centos8-cloudstack-builder", // same packaging as el8
	"el10":          "ghcr.io/shapeblue/centos8-cloudstack-builder", // same packaging as el8
	"debian":        localImage + "debian",
	simulatorDistro: localImage + "debian", // no packages, but what the simulator runs
}

const localImage = "mbx-builder-"

// prepareBuilder gets the newest image of a distribution.
func (c *Core) prepareBuilder(ctx context.Context, image string) error {
	if name, local := strings.CutPrefix(image, localImage); local {
		return c.docker(ctx, "build", "--network=host", "-t", image, filepath.Join(c.root, "files", "builders", name))
	}
	return c.docker(ctx, "pull", image)
}

// PackageOptions says what to build, and how.
type PackageOptions struct {
	Repo   string // such as apache/cloudstack
	Ref    string // branch, tag or SHA
	PR     string // PR number, instead of Ref
	Distro string
	// CI takes what the CI of CloudStack compiled, for simulator builds.
	CI bool
	// OutputDir gets a subdirectory for each branch or PR, and distribution.
	OutputDir   string
	MavenFlags  string
	GitHubToken string
	// CacheDir keeps what Maven downloads, or is empty for no cache.
	CacheDir     string
	CacheTTL     time.Duration
	RefreshCache bool
}

// Build is the result of Package. It is also saved with the packages, without Dir.
type Build struct {
	Dir string `json:"dir,omitempty"`
	// Repo, Ref and PR say what was asked for, and Commit what that was.
	Repo     string    `json:"repo"`
	Ref      string    `json:"ref,omitempty"`
	PR       string    `json:"pr,omitempty"`
	Commit   string    `json:"commit"`
	Distro   string    `json:"distro"`
	Version  string    `json:"version"`
	Release  string    `json:"release"`
	Flags    string    `json:"flags,omitempty"`
	Built    time.Time `json:"built"`
	Packages []string  `json:"packages"`
}

// buildFile describes a build, in the directory with its packages.
const buildFile = "build.json"

// buildDir is where the builds of a branch, tag, SHA or PR go, for all distributions.
func buildDir(builds, ref, pr string) string {
	if pr != "" {
		return filepath.Join(builds, "pr", pr)
	}
	return filepath.Join(builds, ref)
}

// FindBuild returns the directory of an earlier build in the default place, to use as
// a repo. The name is the branch, tag or SHA, or the number of a PR.
func (c *Core) FindBuild(name string) (string, error) {
	pr := ""
	if validPR.MatchString(name) {
		pr = name
	} else if !validRef.MatchString(name) || strings.Contains(name, "..") {
		return "", fmt.Errorf("%w: invalid build %q", errkind.ErrUsage, name)
	}
	dir := buildDir(c.BuildsDir(), name, pr)
	found := false
	for _, system := range []guest.System{guest.EL, guest.Ubuntu} {
		if _, err := findPackages(dir, system); err != nil {
			continue
		}
		found = true
		var build Build
		data, err := os.ReadFile(filepath.Join(dir, system.Name, buildFile))
		if err == nil && json.Unmarshal(data, &build) == nil {
			c.logf("The %s build is %s at %s, made %s", system.Name, build.Repo, build.Commit, build.Built.Local().Format(time.DateTime))
		}
	}
	if jars, _ := filepath.Glob(filepath.Join(dir, simulatorDistro, simulatorJar)); len(jars) > 0 {
		found = true
	}
	if !found {
		return "", fmt.Errorf("%w: no build of %s in %s, make one with 'mbx package --tag %s'", errkind.ErrNotFound, name, dir, name)
	}
	return dir, nil
}

// Builds returns the builds in BuildsDir, newest first.
func (c *Core) Builds() ([]Build, error) {
	builds := []Build{}
	err := filepath.WalkDir(c.BuildsDir(), func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil // also when a build is replaced just now
			}
			return err
		}
		// The names of builds that are being made have a dot and a word at the end
		if entry.IsDir() {
			if name := entry.Name(); strings.Contains(name, ".building-") || strings.Contains(name, ".previous-") {
				return fs.SkipDir
			}
			return nil
		}
		if entry.Name() != buildFile {
			return nil
		}
		build := Build{}
		data, err := os.ReadFile(path)
		if err != nil || json.Unmarshal(data, &build) != nil {
			return nil
		}
		build.Dir = filepath.Dir(path)
		builds = append(builds, build)
		return fs.SkipDir
	})
	slices.SortStableFunc(builds, func(a, b Build) int { return b.Built.Compare(a.Built) })
	return builds, err
}

// BuildsDir is where packages go by default.
func (c *Core) BuildsDir() string {
	return filepath.Join(c.nfsDir, "builds")
}

var (
	validRepo = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
	validRef  = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_./+-]*$`)
	validPR   = regexp.MustCompile(`^[0-9]+$`)
)

func (o PackageOptions) check() error {
	switch {
	case !validRepo.MatchString(o.Repo):
		return fmt.Errorf("%w: invalid repo %q", errkind.ErrUsage, o.Repo)
	case o.PR != "" && !validPR.MatchString(o.PR):
		return fmt.Errorf("%w: invalid PR number %q", errkind.ErrUsage, o.PR)
	case o.PR == "" && (!validRef.MatchString(o.Ref) || strings.Contains(o.Ref, "..")):
		return fmt.Errorf("%w: invalid branch, tag or SHA %q", errkind.ErrUsage, o.Ref)
	case builderImages[o.Distro] == "":
		return fmt.Errorf("%w: unknown distro %q", errkind.ErrUsage, o.Distro)
	case o.CI && o.Distro != simulatorDistro:
		return fmt.Errorf("%w: the CI makes no packages, only what the simulator needs", errkind.ErrUsage)
	}
	return nil
}

// Package builds CloudStack packages in a container. The previous packages are
// replaced only when the build works.
func (c *Core) Package(ctx context.Context, options PackageOptions) (_ *Build, err error) {
	if err := options.check(); err != nil {
		return nil, err
	}
	source := options.Ref
	if options.PR != "" {
		source = "PR " + options.PR
	}
	output, err := filepath.Abs(filepath.Join(buildDir(options.OutputDir, options.Ref, options.PR), options.Distro))
	if err != nil {
		return nil, err
	}
	image := builderImages[options.Distro]
	c.logf("Building %s of %s for %s, packages go to %s", source, options.Repo, options.Distro, output)
	if err := c.prepareBuilder(ctx, image); err != nil {
		return nil, err
	}

	cacheArgs := []string{}
	if options.CacheDir != "" {
		name := options.Distro
		if name == simulatorDistro {
			name = "debian" // has the same image, and nearly the same dependencies
		}
		cache, err := filepath.Abs(filepath.Join(options.CacheDir, name))
		if err != nil {
			return nil, err
		}
		if err := c.prepareCache(ctx, cache, image, options); err != nil {
			return nil, fmt.Errorf("preparing the Maven cache: %w", err)
		}
		cacheArgs = []string{"-v", cache + ":/root/.m2/repository"}
	}

	random := make([]byte, 6)
	if _, err := rand.Read(random); err != nil {
		return nil, err
	}
	b := build{core: c, image: image, id: hex.EncodeToString(random)}
	b.container = "builder-" + b.id
	b.staging = output + ".building-" + b.id
	// Runs after success, failure and interrupts
	defer func() {
		if cleanErr := b.cleanUp(context.WithoutCancel(ctx)); cleanErr != nil {
			c.logf("Warning: could not clean up after the build: %v", cleanErr)
		}
		if err != nil {
			c.logf("The build failed, any previous packages were kept")
		}
	}()
	if b.work, err = os.MkdirTemp("", "mbx-build-"); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(b.staging, 0o775); err != nil {
		return nil, err
	}
	if options.CI {
		if err := c.downloadCIBuild(ctx, options, filepath.Join(b.staging, "ci.zip")); err != nil {
			return nil, errkind.AtStep(err, "download the build of the CI")
		}
	}
	if err := b.run(ctx, options, cacheArgs); err != nil {
		return nil, err
	}
	return b.publish(ctx, options, output)
}

// build is one run of Package.
type build struct {
	core      *Core
	id        string
	image     string
	container string
	work      string // the build happens here
	staging   string // new packages, until they are published
}

func (b *build) run(ctx context.Context, options PackageOptions, cacheArgs []string) error {
	args := append([]string{"run", "-d", "-v", b.work + ":/jenkins", "-v", b.staging + ":/output"}, cacheArgs...)
	args = append(args, "--name", b.container, b.image, "/usr/sbin/sshd", "-D", "-p", "22")
	if err := b.core.docker(ctx, args...); err != nil {
		return err
	}
	out, err := b.core.runner.Output(ctx, "docker", "inspect", "-f",
		"{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}", b.container)
	if err != nil {
		return err
	}
	host := strings.TrimSpace(out)
	if err := b.core.waitForSSH(ctx, host, time.Minute); err != nil {
		return err
	}

	// Through stdin to a file it stays out of the build log, the process list and the
	// container's metadata
	if options.GitHubToken != "" {
		ssh := infra.SSH(host, "umask 077 && cat > /root/.netrc")
		ssh.Stdin = strings.NewReader(fmt.Sprintf(
			"machine github.com login x-access-token password %[1]s\nmachine api.github.com login x-access-token password %[1]s\n",
			options.GitHubToken))
		if err := b.core.runner.Run(ctx, ssh); err != nil {
			return err
		}
	}

	files := []string{}
	for _, name := range []string{"build.sh", "build-version.sh", "apt-index.sh"} {
		files = append(files, filepath.Join(b.core.root, "files", name))
	}
	if err := b.core.stream(ctx, infra.SCP(host, "/jenkins/", files...)); err != nil {
		return err
	}
	ref := options.Ref
	if options.PR != "" {
		ref = "main" // build.sh finds the branch of the PR
	}
	remote := []string{}
	for _, variable := range [][2]string{
		{"GIT_REPO", options.Repo}, {"PR_ID", options.PR}, {"ACS_BRANCH", ref},
		{"DISTRO", options.Distro}, {"FLAGS", options.MavenFlags},
	} {
		remote = append(remote, variable[0]+"="+infra.Quote(variable[1]))
	}
	remote = append(remote, "bash -x /jenkins/build.sh")
	return b.core.stream(ctx, infra.SSH(host, remote...))
}

// publish replaces the previous packages with the new ones.
func (b *build) publish(ctx context.Context, options PackageOptions, output string) (*Build, error) {
	result := &Build{Repo: options.Repo, Ref: options.Ref, PR: options.PR, Distro: options.Distro,
		Flags: options.MavenFlags, Built: time.Now().UTC().Truncate(time.Second), Packages: []string{}}
	if options.PR != "" {
		result.Ref = ""
	}
	infoFile := filepath.Join(b.staging, "build-info")
	info, err := os.ReadFile(infoFile)
	if err != nil {
		return nil, err
	}
	if err := os.Remove(infoFile); err != nil {
		return nil, err
	}
	fields := strings.Fields(string(info))
	if len(fields) != 3 {
		return nil, fmt.Errorf("the build gave wrong information about itself: %q", info)
	}
	result.Commit, result.Version, result.Release = fields[0], fields[1], fields[2]
	for _, pattern := range []string{"*.rpm", "*.deb"} {
		files, err := filepath.Glob(filepath.Join(b.staging, pattern))
		if err != nil {
			return nil, err
		}
		for _, file := range files {
			result.Packages = append(result.Packages, filepath.Base(file))
		}
	}
	if options.Distro == simulatorDistro {
		if result.Packages, err = simulatorPackages(b.staging); err != nil {
			return nil, err
		}
	}
	if len(result.Packages) == 0 {
		return nil, errors.New("the build finished but made no packages")
	}
	me, err := user.Current()
	if err != nil {
		return nil, err
	}
	if err := b.core.docker(ctx, "exec", b.container, "chown", "-R", me.Uid+":"+me.Gid, "/output"); err != nil {
		return nil, err
	}
	if err := state.WriteJSON(filepath.Join(b.staging, buildFile), result); err != nil {
		return nil, err
	}
	result.Dir = output

	previous := output + ".previous-" + b.id
	hadPrevious := true
	if err := os.Rename(output, previous); errors.Is(err, os.ErrNotExist) {
		hadPrevious = false
	} else if err != nil {
		return nil, err
	}
	if err := os.Rename(b.staging, output); err != nil {
		if hadPrevious {
			err = errors.Join(err, os.Rename(previous, output))
		}
		return nil, err
	}
	if hadPrevious {
		if err := b.remove(ctx, previous); err != nil {
			b.core.logf("Warning: could not remove the previous packages: %v", err)
		}
	}
	return result, nil
}

func (b *build) cleanUp(ctx context.Context) error {
	errs := []error{b.core.protected(ctx, "docker", "rm", "-f", b.container)}
	for _, dir := range []string{b.staging, b.work} {
		if dir != "" {
			errs = append(errs, b.remove(ctx, dir))
		}
	}
	return errors.Join(errs...)
}

// remove deletes a directory. The container's root user can own what is in it, so
// that is deleted from a container.
func (b *build) remove(ctx context.Context, dir string) error {
	if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	err := b.core.protected(ctx, "docker", "run", "--rm", "-v", dir+":/dir", "--entrypoint", "find", b.image, "/dir", "-mindepth", "1", "-delete")
	return errors.Join(err, os.Remove(dir))
}

const cacheMarker = ".mbx-cache-created"

// prepareCache makes the cache again when it is missing, too old or a refresh is
// asked for. A new one starts with what is in the builder image.
func (c *Core) prepareCache(ctx context.Context, cache, image string, options PackageOptions) error {
	if err := os.MkdirAll(cache, 0o775); err != nil {
		return err
	}
	if !options.RefreshCache {
		info, err := os.Stat(filepath.Join(cache, cacheMarker))
		if err == nil && time.Since(info.ModTime()) < options.CacheTTL {
			c.logf("Using the Maven cache in %s", cache)
			return nil
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	c.logf("Creating the Maven cache in %s", cache)
	return c.docker(ctx, "run", "--rm", "-v", cache+":/cache", "--entrypoint", "bash", image, "-c",
		"find /cache -mindepth 1 -delete && cp -a /root/.m2/repository/. /cache/ && date > /cache/"+cacheMarker)
}

func (c *Core) docker(ctx context.Context, args ...string) error {
	return c.stream(ctx, infra.Command{Name: "docker", Args: args})
}

// stream runs a program with its output going to the progress.
func (c *Core) stream(ctx context.Context, command infra.Command) error {
	command.Output = c.progress
	return c.runner.Run(ctx, command)
}

// protected runs a program that cleans up, which Ctrl-C must not stop.
func (c *Core) protected(ctx context.Context, name string, args ...string) error {
	return c.runner.Run(ctx, infra.Command{Name: name, Args: args, Output: c.progress, Protected: true})
}

func (c *Core) waitForSSH(ctx context.Context, host string, limit time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	for {
		err := c.runner.Run(ctx, infra.SSH(host, "true"))
		if err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("waiting for SSH on %s: %w", host, err)
		case <-time.After(time.Second):
		}
	}
}
