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

// mbx-web shows the environments of mbx in a browser. It is optional, and does all its
// work with the mbx command.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/shapeblue/mbx/internal/web"
)

const usage = `Usage: mbx-web [url] [options]

Serves web pages and an API for mbx, for this machine only. Open the address that it
prints, which has the access key. 'mbx-web url' prints it again.

Options:
  --port <number>  port on 127.0.0.1 (default: 8190)
  --mbx <file>     the mbx command (default: the one beside this program)
`

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "mbx-web:", err)
		os.Exit(1)
	}
}

func run() error {
	flags := flag.NewFlagSet("mbx-web", flag.ContinueOnError)
	flags.Usage = func() { fmt.Fprint(os.Stderr, usage) }
	port := flags.Int("port", 8190, "")
	mbx := flags.String("mbx", "", "")
	args, onlyURL := os.Args[1:], false
	if len(args) > 0 && args[0] == "url" {
		args, onlyURL = args[1:], true
	}
	if err := flags.Parse(args); errors.Is(err, flag.ErrHelp) {
		return nil
	} else if err != nil {
		return err
	}
	if flags.NArg() > 0 || *port < 1 || *port > 65535 {
		flags.Usage()
		return errors.New("wrong usage")
	}
	config, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	key, err := web.Key(filepath.Join(config, "mbx", "web-key"))
	if err != nil {
		return err
	}
	address := fmt.Sprintf("127.0.0.1:%d", *port)
	url := fmt.Sprintf("http://%s/?key=%s", address, key)
	if onlyURL {
		fmt.Println(url)
		return nil
	}
	if *mbx == "" {
		if *mbx, err = besideThis("mbx"); err != nil {
			return err
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return err
	}
	server := &http.Server{
		Handler:           web.New(web.Command{Path: *mbx}, key, *port),
		ReadHeaderTimeout: 10 * time.Second,
		// Logs that are followed end when the server does
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	go func() {
		<-ctx.Done()
		ending, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		server.Shutdown(ending)
	}()
	// The key is not for the journal
	if info, err := os.Stdout.Stat(); err == nil && info.Mode()&os.ModeCharDevice != 0 {
		fmt.Println("Open", url)
	} else {
		fmt.Printf("Serving http://%s, 'mbx-web url' prints the address with the key\n", address)
	}
	if err := server.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func besideThis(name string) (string, error) {
	self, err := os.Executable()
	if err != nil {
		return "", err
	}
	if self, err = filepath.EvalSymlinks(self); err != nil {
		return "", err
	}
	path := filepath.Join(filepath.Dir(self), name)
	if _, err := os.Stat(path); err != nil {
		return "", fmt.Errorf("no mbx beside this program, give it with --mbx: %w", err)
	}
	return path, nil
}
