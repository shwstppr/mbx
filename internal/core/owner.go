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
	"fmt"
	"os/user"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/shapeblue/mbx/internal/errkind"
	"github.com/shapeblue/mbx/internal/state"
)

// agentPrefix is what the names of agents start with, as owners. No user can have it.
const agentPrefix = "agent/"

// nameInEnv finds the name that was asked for in the one of an environment.
var nameInEnv = regexp.MustCompile(`^(?:qa|dev)[0-9]+-(.+)-[0-9a-f]{8}-[a-z]+$`)

// plainWord needs no quotes in a shell.
var plainWord = regexp.MustCompile(`^[A-Za-z0-9@%+=:,./_-]+$`)

func notPrintable(r rune) bool { return !unicode.IsPrint(r) }

var validAgent = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$`)

// AgentVariable is the environment variable that tells mbx which agent calls it.
const AgentVariable = "MBX_AGENT"

// OwnerOf returns the name to save as the owner, for an agent or else for the user.
func OwnerOf(agent string) (string, error) {
	if agent != "" {
		if !validAgent.MatchString(agent) {
			return "", fmt.Errorf("%w: %s must have only letters, digits, dots, dashes and underscores", errkind.ErrUsage, AgentVariable)
		}
		return agentPrefix + agent, nil
	}
	current, err := user.Current()
	if err != nil {
		return "", nil // not worth failing for
	}
	return current.Username, nil
}

// IsAgent returns whether an owner is an agent.
func IsAgent(owner string) bool {
	return strings.HasPrefix(owner, agentPrefix)
}

// CheckOwner returns an error when an agent wants to change what is not its own. People
// can change everything, as this is to prevent mistakes and not for security.
func (c *Core) CheckOwner(what, owner string) error {
	if !IsAgent(c.owner) || owner == c.owner {
		return nil
	}
	if owner == "" {
		owner = "somebody else"
	}
	return fmt.Errorf("%w: %s belongs to %s, and agents can change only their own", errkind.ErrDenied, what, owner)
}

// CheckPerson returns an error for agents, for what changes the whole machine.
func (c *Core) CheckPerson(what string) error {
	if !IsAgent(c.owner) {
		return nil
	}
	return errkind.WithFix(fmt.Errorf("%w: agents cannot use %s", errkind.ErrDenied, what), "ask a person to do it")
}

// use checks that the caller may change an environment, and marks it as in use.
func (c *Core) use(name string) (env state.Env, release func(), err error) {
	return c.useFor(name, false)
}

// useFor does that too. Final is for what cannot be undone.
func (c *Core) useFor(name string, final bool) (env state.Env, release func(), err error) {
	if env, err = c.store.Get(name); err != nil {
		return env, nil, err
	}
	if err = c.checkEnv(env, final); err != nil {
		return env, nil, err
	}
	release, err = c.store.Use(name, false)
	return env, release, err
}

// CheckVM returns an error when an agent wants to log in to a VM of somebody else.
func (c *Core) CheckVM(ctx context.Context, nameOrIP string) error {
	if !IsAgent(c.owner) {
		return nil
	}
	env, err := c.envOf(ctx, nameOrIP)
	if err != nil {
		return err
	}
	if env == nil {
		if server, ok := c.serverOfVM(nameOrIP); ok {
			return c.CheckOwner("storage server "+server.Name, server.Owner)
		}
		return fmt.Errorf("%w: %s is no running VM of an environment", errkind.ErrDenied, nameOrIP)
	}
	return c.checkEnv(*env, false)
}

// envOf returns the environment that has a VM, or nil.
func (c *Core) envOf(ctx context.Context, nameOrIP string) (*state.Env, error) {
	listing, err := c.List(ctx)
	if err != nil {
		return nil, err
	}
	for _, env := range listing.Envs {
		for _, vm := range env.VMs {
			if nameOrIP != "" && (vm.Name == nameOrIP || vm.IP == nameOrIP) {
				return &env.Env, nil
			}
		}
	}
	return nil, nil
}

// ParseLifetime reads a time such as 90m, 8h or 3d. Zero is for "never".
func ParseLifetime(text string) (time.Duration, error) {
	if text == "never" {
		return 0, nil
	}
	lifetime, err := time.ParseDuration(text)
	if days, ok := strings.CutSuffix(text, "d"); ok {
		var n int
		n, err = strconv.Atoi(days)
		if n > 3650 {
			err = errors.New("too long")
		}
		lifetime = time.Duration(n) * 24 * time.Hour
	}
	if err != nil || lifetime <= 0 {
		return 0, fmt.Errorf("%w: invalid time %q, it must be like 90m, 8h, 3d or never", errkind.ErrUsage, text)
	}
	return lifetime, nil
}

// expiry returns when an environment expires that is kept for lifetime, or nil for never.
func (c *Core) expiry(lifetime time.Duration) (*time.Time, error) {
	if IsAgent(c.owner) && (lifetime == 0 || lifetime > c.agentExpiry) {
		return nil, fmt.Errorf("%w: agents can keep an environment for %v at most, and then extend that", errkind.ErrDenied, c.agentExpiry)
	}
	if lifetime == 0 {
		return nil, nil
	}
	expires := time.Now().UTC().Add(lifetime).Truncate(time.Second)
	return &expires, nil
}

// expiryOf does the same for a new environment, where agents need not say how long.
func (c *Core) expiryOf(options DeployOptions) (*time.Time, error) {
	lifetime := options.Lifetime
	if lifetime == 0 && !options.Forever && IsAgent(c.owner) {
		lifetime = c.agentExpiry
	}
	return c.expiry(lifetime)
}

// checkLimits returns an error when an agent has an environment with that name already, or
// when one more is too much for agents.
func (c *Core) checkLimits(others []state.Env, name string, memoryGB int) error {
	if !IsAgent(c.owner) {
		return nil
	}
	count := 0
	for _, env := range others {
		// An agent can repeat a command when it did not see the end of it
		if match := nameInEnv.FindStringSubmatch(env.Name); env.Owner == c.owner && match != nil && match[1] == name {
			return errkind.WithFix(fmt.Errorf("%w: you have environment %s with that name, which is %s", errkind.ErrConflict, env.Name, env.Status), "use it, destroy it or choose another name")
		}
		if IsAgent(env.Owner) {
			count++
		}
	}
	if count >= c.agentMaxEnvs {
		return errkind.WithFix(fmt.Errorf("%w: agents have %d environment(s), and can have %d", errkind.ErrDenied, count, c.agentMaxEnvs), freeSomething)
	}
	servers, err := c.store.Servers()
	if err != nil {
		return err
	}
	return c.checkMemory(others, servers, memoryGB)
}

const freeSomething = "destroy an environment that is not needed any more"

// checkMemory returns an error when agents would use too much with memoryGB more.
func (c *Core) checkMemory(envs []state.Env, servers []state.Server, memoryGB int) error {
	if !IsAgent(c.owner) {
		return nil
	}
	for _, env := range envs {
		if IsAgent(env.Owner) {
			memoryGB += env.MemoryGB
		}
	}
	for _, server := range servers {
		if IsAgent(server.Owner) {
			memoryGB += server.MemoryGB
		}
	}
	if memoryGB <= c.agentMaxMemoryGB {
		return nil
	}
	return errkind.WithFix(fmt.Errorf("%w: what agents have would use %d GB of memory, and can use %d GB", errkind.ErrDenied, memoryGB, c.agentMaxMemoryGB), freeSomething)
}

// Expire changes how long an environment is kept, from now. Zero is for ever.
func (c *Core) Expire(name string, lifetime time.Duration) (state.Env, error) {
	env, release, err := c.useFor(name, true)
	if err != nil {
		return env, err
	}
	defer release()
	expires, err := c.expiry(lifetime)
	if err != nil {
		return env, err
	}
	err = c.store.Update(name, func(saved *state.Env) {
		saved.Expires = expires
		env = *saved
	})
	return env, err
}

// Cleaned is what Cleanup did.
type Cleaned struct {
	// Destroyed are the environments that are gone, or with a dry run would be.
	Destroyed []string `json:"destroyed"`
	// InUse have expired too, but something uses them.
	InUse []string `json:"in_use"`
}

// Cleanup destroys the environments that have expired and that nobody uses now. For an
// agent it does that only with its own.
func (c *Core) Cleanup(ctx context.Context, dryRun bool) (Cleaned, error) {
	cleaned := Cleaned{Destroyed: []string{}, InUse: []string{}}
	envs, err := c.store.List()
	if err != nil {
		return cleaned, err
	}
	var errs []error
	for _, env := range envs {
		if !expired(env) || c.CheckOwner(env.Name, env.Owner) != nil {
			continue
		}
		if ctx.Err() != nil {
			return cleaned, ctx.Err()
		}
		done, err := c.cleanUp(ctx, env.Name, dryRun)
		switch {
		case err != nil:
			errs = append(errs, fmt.Errorf("%s: %w", env.Name, err))
		case done:
			cleaned.Destroyed = append(cleaned.Destroyed, env.Name)
		default:
			cleaned.InUse = append(cleaned.InUse, env.Name)
		}
	}
	if !dryRun {
		c.cleanLeftovers(ctx)
	}
	slices.Sort(cleaned.InUse)
	return cleaned, errors.Join(errs...)
}

// cleanUp returns false when the environment is in use, or was extended just now.
func (c *Core) cleanUp(ctx context.Context, name string, dryRun bool) (bool, error) {
	release, err := c.store.Use(name, true)
	if errors.Is(err, errkind.ErrConflict) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer release()
	if env, err := c.store.Get(name); err != nil || !expired(env) {
		return false, err
	}
	if dryRun {
		return true, nil
	}
	c.logf("Destroying %s, which has expired", name)
	return true, c.destroy(ctx, name)
}

func expired(env state.Env) bool {
	return env.Expires != nil && env.Expires.Before(time.Now())
}
