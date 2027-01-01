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

package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/shapeblue/mbx/internal/core"
	"github.com/shapeblue/mbx/internal/errkind"
)

const packageUsage = `Usage: mbx package [options]

Builds CloudStack packages from a git repo and branch, tag, SHA or PR.

Options:
  --repo <repo>            GitHub repo (default: apache/cloudstack)
  --tag <tag>              branch, tag, SHA or PR number (default: main)
  --pr <number>            PR number
  --distro <distro>        el7, el8, el9, el10 or debian (default: el8), or simulator to get
                           what environments of that type run
  --ci                     with --distro simulator, take what the CI of CloudStack compiled
                           instead of compiling it here. It needs gh to be logged in
  --output-dir <dir>       packages go to <dir>/<tag>/<distro> or <dir>/pr/<number>/<distro>
                           (default: the builds directory in nfs_dir)
  --flags <flags>          Maven flags, separated by commas, such as -DskipTests,-T4
  --github-token <token>   token for private repos (default: $GITHUB_TOKEN)
  --maven-cache-dir <dir>  where to keep what Maven downloads
                           (default: $MBX_MAVEN_CACHE_DIR, or maven-cache in nfs_dir)
  --cache-ttl <hours>      make the Maven cache again when it is older (default: 24)
  --refresh-cache          make the Maven cache again
  --no-cache               do not use the Maven cache

Examples:
  mbx package --tag 4.22
  mbx package --tag 1234 --distro debian --flags -DskipTests
  mbx package --repo shapeblue/cloudstack --tag feature-branch --flags -DskipTests,-T4
`

var digits = regexp.MustCompile(`^[0-9]+$`)

// packageOptions reads the arguments of mbx package.
func packageOptions(args []string, nfsDir string) (core.PackageOptions, error) {
	o := core.PackageOptions{}
	var hours int
	var noCache bool
	cacheDir := os.Getenv("MBX_MAVEN_CACHE_DIR")
	if cacheDir == "" {
		cacheDir = filepath.Join(nfsDir, "maven-cache")
	}
	flags := flag.NewFlagSet("package", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.StringVar(&o.Repo, "repo", "apache/cloudstack", "")
	flags.StringVar(&o.Ref, "tag", "main", "")
	flags.StringVar(&o.PR, "pr", "", "")
	flags.StringVar(&o.Distro, "distro", "el8", "")
	flags.BoolVar(&o.CI, "ci", false, "")
	flags.StringVar(&o.OutputDir, "output-dir", filepath.Join(nfsDir, "builds"), "")
	flags.StringVar(&o.MavenFlags, "flags", "", "")
	flags.StringVar(&o.GitHubToken, "github-token", os.Getenv("GITHUB_TOKEN"), "")
	flags.StringVar(&o.CacheDir, "maven-cache-dir", cacheDir, "")
	flags.IntVar(&hours, "cache-ttl", 24, "")
	flags.BoolVar(&o.RefreshCache, "refresh-cache", false, "")
	flags.BoolVar(&noCache, "no-cache", false, "")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return o, err
		}
		return o, fmt.Errorf("%w: %w, see 'mbx package --help'", errkind.ErrUsage, err)
	}
	if flags.NArg() > 0 {
		return o, fmt.Errorf("%w: unexpected argument %q, see 'mbx package --help'", errkind.ErrUsage, flags.Arg(0))
	}
	if hours < 0 {
		return o, fmt.Errorf("%w: --cache-ttl cannot be negative", errkind.ErrUsage)
	}
	if o.PR == "" && digits.MatchString(o.Ref) {
		o.PR = o.Ref
	}
	o.MavenFlags = strings.ReplaceAll(o.MavenFlags, ",", " ")
	o.CacheTTL = time.Duration(hours) * time.Hour
	if noCache {
		o.CacheDir = ""
	}
	return o, nil
}

func (a *app) packageCommand(ctx context.Context, args []string) error {
	options, err := packageOptions(args, a.cfg.NFSDir)
	if errors.Is(err, flag.ErrHelp) {
		fmt.Fprint(a.stdout, packageUsage)
		return nil
	}
	if err != nil {
		return err
	}
	build, err := a.core.Package(ctx, options)
	if err != nil {
		return err
	}
	if a.json {
		return a.printJSON(build)
	}
	fmt.Fprintf(a.stdout, "Packages can be found at %s\n", build.Dir)
	return nil
}
