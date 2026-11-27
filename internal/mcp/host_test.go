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
	"sync/atomic"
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
	h := NewHost(newServer(t, newTestService(t), Access{}), HostOptions{Socket: path, Mount: m.mount})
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
	h := NewHost(newServer(t, newTestService(t), Access{}), HostOptions{Mount: m.mount})
	h.SetEnabled(true)
	if !m.mounted() {
		t.Fatal("开启后应挂上 /mcp")
	}
	h.SetEnabled(false)
	if m.mounted() {
		t.Fatal("关闭后应取下 /mcp")
	}
}

// TestHostStatus：状态里有 socket 的状态与在线的客户端，每次变化修订号递增并通知。
func TestHostStatus(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sniffy", "mcp.sock")
	var notified atomic.Uint64
	h := NewHost(newServer(t, newTestService(t), Access{}), HostOptions{
		Socket: path, OnChange: func(r uint64) { notified.Store(r) },
	})
	t.Cleanup(func() { h.SetEnabled(false) })
	st := h.Status()
	if st.Enabled || st.Socket.State != SocketOff || st.Socket.Path != path || st.Clients == nil || st.HTTP != nil {
		t.Fatalf("构造后的状态不对: %+v", st)
	}
	h.SetEnabled(true)
	if st := h.Status(); !st.Enabled || st.Socket.State != SocketListening || st.Revision == 0 || notified.Load() != st.Revision {
		t.Fatalf("开启后的状态不对: %+v，通知 %d", st, notified.Load())
	}
	before := h.Status().Revision
	cs := dialSocket(t, path, "")
	waitFor(t, "客户端出现在状态里", func() bool {
		st := h.Status()
		return len(st.Clients) == 1 && st.Clients[0].Name == "test" && st.Revision > before && notified.Load() == st.Revision
	})
	h.DisconnectAll()
	done := make(chan error, 1)
	go func() { done <- cs.Wait() }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("全部断开后会话没有结束")
	}
	waitFor(t, "客户端离开状态", func() bool { return len(h.Status().Clients) == 0 })
	if !h.Enabled() {
		t.Fatal("全部断开不应关闭 MCP")
	}
	h.SetEnabled(false)
	if st := h.Status(); st.Socket.State != SocketOff || len(st.Clients) != 0 {
		t.Fatalf("关闭后的状态不对: %+v", st)
	}
}

// TestHostSocketStates：路径不可用与另一个实例占用时，状态说明原因，MCP 仍然开着。
func TestHostSocketStates(t *testing.T) {
	h := NewHost(newServer(t, newTestService(t), Access{}), HostOptions{SocketErr: errors.New("没有用户目录")})
	h.SetEnabled(true)
	if st := h.Status(); !st.Enabled || st.Socket.State != SocketFailed || st.Socket.Error != "没有用户目录" {
		t.Fatalf("路径不可用时应报 failed: %+v", st.Socket)
	}
	h.SetEnabled(false)

	_, path := newSocket(t)
	h = NewHost(newServer(t, newTestService(t), Access{}), HostOptions{Socket: path})
	t.Cleanup(func() { h.SetEnabled(false) })
	h.SetEnabled(true)
	if st := h.Status(); !st.Enabled || st.Socket.State != SocketInUse || st.Socket.Error == "" {
		t.Fatalf("另一个实例占用时应报 in_use: %+v", st.Socket)
	}
}
