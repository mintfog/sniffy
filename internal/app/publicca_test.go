// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package app

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"

	"github.com/mintfog/sniffy/ca"
	"github.com/mintfog/sniffy/internal/core"
	"github.com/mintfog/sniffy/internal/service"
)

// TestExportPublicCA 导出的文件内容是证书本身，所有人可读；内容变化时重写，并发导出不留下临时文件。
func TestExportPublicCA(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "public")
	first, second := []byte("-----BEGIN CERTIFICATE-----\nA\n"), []byte("-----BEGIN CERTIFICATE-----\nB\n")
	path, err := exportPublicCA(dir, first)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); path != filepath.Join(dir, publicCAFileName) || !bytes.Equal(got, first) {
		t.Fatalf("导出到 %s，内容 %q", path, got)
	}
	if st, _ := os.Stat(path); runtime.GOOS != "windows" && st.Mode().Perm() != 0o644 {
		t.Errorf("证书权限 %v", st.Mode().Perm())
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if _, err := exportPublicCA(dir, second); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if got, _ := os.ReadFile(path); !bytes.Equal(got, second) {
		t.Errorf("证书变化后内容 %q", got)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Errorf("目录里留下 %d 个文件", len(entries))
	}
	if _, err := exportPublicCA(dir, nil); err == nil {
		t.Error("证书未就绪时应返回错误")
	}
}

// TestPublicCAFileAbsolute 取不到用户缓存目录时缓存区是相对路径，交给 Agent 的路径仍是绝对路径。
func TestPublicCAFileAbsolute(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("只有 Linux 能用相对的 XDG_CACHE_HOME 让 os.UserCacheDir 失败")
	}
	t.Chdir(t.TempDir())
	t.Setenv("XDG_CACHE_HOME", "relative")
	c, err := ca.NewInMemorySelfSignedCA()
	if err != nil {
		t.Fatal(err)
	}
	a := &App{Service: service.New(c, core.NewEventBus(), "", "")}
	path, err := a.PublicCAFile()
	if err != nil || !filepath.IsAbs(path) {
		t.Fatalf("PublicCAFile() = %q, %v", path, err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
}
