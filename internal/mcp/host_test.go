// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package mcp

import (
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// mountRecorder 记下 Host 当前挂在 /mcp 上的处理器。
type mountRecorder struct {
	mu sync.Mutex
	h  http.Handler
}

func (m *mountRecorder) mount(h http.Handler) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.h = h
}

func (m *mountRecorder) mounted() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.h != nil
}

// TestHostToggle：关闭总开关立刻取下 /mcp、关闭 socket 并断开会话，再开启又能连上。
func TestHostToggle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sniffy", "mcp.sock")
	var m mountRecorder
	h := NewHost(newServer(t, newTestService(t), Access{}), path, m.mount)
	t.Cleanup(func() { h.SetEnabled(false) })
	if m.mounted() || h.Enabled() {
		t.Fatal("构造后应是关闭状态")
	}
	if _, err := net.Dial("unix", path); err == nil {
		t.Fatal("关闭状态不应监听 socket")
	}

	h.SetEnabled(true)
	if !m.mounted() {
		t.Fatal("开启后应挂上 /mcp")
	}
	cs := dialSocket(t, path, "")

	h.SetEnabled(false)
	if m.mounted() {
		t.Fatal("关闭后应取下 /mcp")
	}
	done := make(chan error, 1)
	go func() { done <- cs.Wait() }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("关闭后会话没有断开")
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("关闭后应删除 socket 文件: %v", err)
	}

	h.SetEnabled(true)
	dialSocket(t, path, "")
}

// TestHostWithoutSocket：socket 路径不可用时 /mcp 照常开关。
func TestHostWithoutSocket(t *testing.T) {
	var m mountRecorder
	h := NewHost(newServer(t, newTestService(t), Access{}), "", m.mount)
	h.SetEnabled(true)
	if !m.mounted() {
		t.Fatal("开启后应挂上 /mcp")
	}
	h.SetEnabled(false)
	if m.mounted() {
		t.Fatal("关闭后应取下 /mcp")
	}
}
