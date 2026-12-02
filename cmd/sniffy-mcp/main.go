// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

// sniffy-mcp 是随桌面版发布的 MCP stdio 中继，见 internal/mcp/relay。
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/mintfog/sniffy/internal/mcp/relay"
	"github.com/mintfog/sniffy/internal/mcp/socketpath"
	"github.com/mintfog/sniffy/internal/version"
)

func main() {
	socket := flag.String("socket", "", "path of Sniffy's MCP socket (default: $"+socketpath.EnvVar+" or the per-user location)")
	wait := flag.Duration("wait", relay.DefaultWait, "how long to wait for the socket to appear")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println(version.Get())
		return
	}
	os.Exit(relay.Run(*socket, *wait, os.Stdin, os.Stdout, os.Stderr))
}
