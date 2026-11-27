// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package mcp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIsRelay(t *testing.T) {
	for name, want := range map[string]bool{
		"sniffy-mcp": true, "sniffy-mcp.exe": true, "Sniffy-MCP.EXE": true, "sniffy": true, "sniffy.exe": true,
		"claude": false, "sniffy-mcp-old": false, "": false,
	} {
		if got := isRelay(name); got != want {
			t.Errorf("isRelay(%q) = %v", name, got)
		}
	}
}

// TestProcessInfo：查得到测试进程自己的程序名与父进程，查不到的进程返回 false。
func TestProcessInfo(t *testing.T) {
	name, ppid, ok := processInfo(os.Getpid())
	if !ok {
		t.Fatal("应查得到测试进程自己")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Base(exe); !strings.EqualFold(name, want) && !strings.HasPrefix(want, name) {
		t.Fatalf("程序名 %q，可执行文件 %q", name, want)
	}
	if ppid != os.Getppid() {
		t.Fatalf("父进程 %d，应为 %d", ppid, os.Getppid())
	}
	if _, _, ok := processInfo(-1); ok {
		t.Fatal("不存在的进程应返回 false")
	}
	if got := clientProgram(-1); got != "" {
		t.Fatalf("查不到的进程应为空: %q", got)
	}
}
