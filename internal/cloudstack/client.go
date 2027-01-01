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
	"time"

	"github.com/apache/cloudstack-go/v2/cloudstack"

	"github.com/shapeblue/mbx/internal/errkind"
)

// Client talks to a management server.
type Client struct {
	api *cloudstack.CloudStackClient
	// Log gets a line for each step.
	Log func(format string, args ...any)
	// pollInterval is the time between checks of something that takes long
	pollInterval time.Duration
}

// NewClient returns a client for the integration API of a management server, which
// needs no login, such as http://172.20.0.100:8096/client/api.
func NewClient(url string, log func(format string, args ...any)) *Client {
	api := cloudstack.NewAsyncClient(url, "", "", false)
	api.Timeout(10 * time.Minute) // adding a host sets up its agent before it answers
	api.AsyncTimeout(600)
	api.HTTPGETOnly = true // the integration API does not read the body of a POST
	return &Client{api: api, Log: log, pollInterval: 5 * time.Second}
}

// WaitForAPI waits until the management server answers.
func (c *Client) WaitForAPI(ctx context.Context, limit time.Duration) error {
	return c.wait(ctx, limit, "the management server to answer", func() (bool, string, error) {
		_, err := c.api.Zone.ListZones(c.api.Zone.NewListZonesParams())
		if err != nil {
			return false, err.Error(), nil
		}
		return true, "", nil
	})
}

// wait calls done until it returns true or an error. state is what is reported when
// that takes longer than limit.
func (c *Client) wait(ctx context.Context, limit time.Duration, what string, done func() (ok bool, state string, err error)) error {
	c.Log("Waiting for %s", what)
	timeout := time.After(limit)
	for {
		ok, state, err := done()
		if ok || err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timeout:
			return fmt.Errorf("waited %v for %s: %s", limit, what, state)
		case <-time.After(c.pollInterval):
		}
	}
}

// checkNew makes sure that none of the zones exist.
func (c *Client) checkNew(zones []Zone) error {
	existing, err := c.api.Zone.ListZones(c.api.Zone.NewListZonesParams())
	if err != nil {
		return err
	}
	for _, zone := range zones {
		for _, other := range existing.Zones {
			if zone.Name == other.Name {
				return fmt.Errorf("%w: zone %s already exists", errkind.ErrConflict, zone.Name)
			}
		}
	}
	return nil
}
