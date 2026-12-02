// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package main

import (
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// TestRelayDependencies：中继只链接标准库与几个只依赖标准库的小包，不链接 MCP SDK。
func TestRelayDependencies(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("没有 go 命令")
	}
	out, err := exec.Command("go", "list", "-deps", "-f", "{{if not .Standard}}{{.ImportPath}}{{end}}", ".").Output()
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Fields(string(out))
	slices.Sort(got)
	want := []string{
		"github.com/mintfog/sniffy/cmd/sniffy-mcp",
		"github.com/mintfog/sniffy/internal/mcp/relay",
		"github.com/mintfog/sniffy/internal/mcp/socketpath",
		"github.com/mintfog/sniffy/internal/mcp/unixsock",
		"github.com/mintfog/sniffy/internal/version",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("中继的依赖 = %v, want %v", got, want)
	}
}
