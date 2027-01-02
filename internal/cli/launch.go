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
	"fmt"

	"github.com/shapeblue/mbx/internal/errkind"
)

func (a *app) launch(ctx context.Context, args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("%w: mbx launch <environment>, run 'mbx list' to see them", errkind.ErrUsage)
	}
	a.env = args[0]
	env, err := a.core.Env(args[0])
	if err != nil {
		return err
	}
	if env.Hypervisor != "kvm" && env.Hypervisor != "simulator" {
		return a.legacy(ctx, []string{"launch", env.Name})
	}
	server, err := a.core.Launch(ctx, env.Name)
	if err != nil {
		return err
	}
	if a.json {
		return a.printJSON(server)
	}
	fmt.Fprintf(a.stdout, "Launched zone: %s\n", server.URL)
	return nil
}
