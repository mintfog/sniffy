// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package app

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/mintfog/sniffy/internal/platform"
)

// isolateConfigDir 让 platform.ConfigDir 落在临时目录，返回该目录。
func isolateConfigDir(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("AppData", filepath.Join(home, "AppData"))
	t.Setenv(apiTokenEnv, "")
	dir, err := platform.ConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestMCPTokenRotatesWideToken(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 无 POSIX 权限位，不按权限轮换")
	}
	dir := isolateConfigDir(t)
	path := filepath.Join(dir, apiTokenFileName)
	if err := os.WriteFile(path, []byte("leaked-token\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	token, err := MCPToken()
	if err != nil {
		t.Fatal(err)
	}
	if token == "leaked-token" || token == "" {
		t.Fatalf("权限过宽的 token 应被轮换，got %q", token)
	}
	if onDisk := loadAPITokenFile(dir); onDisk != token {
		t.Fatalf("磁盘上的 token = %q，应为轮换后的 %q", onDisk, token)
	}
	assertPerm(t, path, 0o600)
}

func TestMCPTokenGeneratesAndReuses(t *testing.T) {
	isolateConfigDir(t)
	first, err := MCPToken()
	if err != nil || first == "" {
		t.Fatalf("缺失时应生成 token，got %q, %v", first, err)
	}
	again, err := MCPToken()
	if err != nil || again != first {
		t.Fatalf("再次调用应复用 %q，got %q, %v", first, again, err)
	}
	t.Setenv(apiTokenEnv, "from-env")
	if got, err := MCPToken(); err != nil || got != "from-env" {
		t.Fatalf("环境变量优先，got %q, %v", got, err)
	}
}
