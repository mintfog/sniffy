// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package mcp

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mintfog/sniffy/internal/service"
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

// ServeHTTP 交给当前挂上的处理器，与管理 API 的 /mcp 一样，取下后返回 404。
func (m *mountRecorder) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	h := m.h
	m.mu.Unlock()
	if h == nil {
		http.NotFound(w, r)
		return
	}
	h.ServeHTTP(w, r)
}

func (h *Host) pendingRetry() chan struct{} {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.retryStop
}

// TestHostToggle：关闭总开关立刻取下 /mcp、关闭 socket 并断开会话，再开启又能连上。
func TestHostToggle(t *testing.T) {
	path := socketPath(t)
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
	path := socketPath(t)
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

// blockInput 是测试工具 block 的参数。
type blockInput struct {
	Seconds int `json:"seconds"`
}

// newBlockingServer 是多了一个读取档工具 block 的服务：调用开始时往 started 发信号，之后等到调用取消或 seconds 秒后返回。
func newBlockingServer(t *testing.T, svc *service.Service) (s *Server, started <-chan struct{}) {
	t.Helper()
	s = newServer(t, svc, Access{})
	ch := make(chan struct{}, 1)
	block := &sdk.Tool{Name: "block", InputSchema: mustSchema[blockInput]()}
	s.tools = append(s.tools, defineTool(tierRead, block, func(ctx context.Context, _ *sdk.CallToolRequest, in blockInput) (*sdk.CallToolResult, any, error) {
		select {
		case ch <- struct{}{}:
		default:
		}
		select {
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		case <-time.After(time.Duration(in.Seconds) * time.Second):
			return textResult("done"), nil, nil
		}
	}))
	s.SetAccess(Access{})
	return s, ch
}

// startLongCall 发起一次要等 30 秒的 block 调用，等它开始执行后返回；调用结束时 ended 关闭。
func startLongCall(t *testing.T, started <-chan struct{}, cs *sdk.ClientSession) (ended chan struct{}) {
	t.Helper()
	ended = make(chan struct{})
	go func() {
		defer close(ended)
		_, _ = cs.CallTool(context.Background(), &sdk.CallToolParams{Name: "block", Arguments: map[string]any{"seconds": 30}})
	}()
	within(t, "调用开始", started)
	return ended
}

func within(t *testing.T, what string, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("%s 在等进行中的调用到时限", what)
	}
}

func runAsync(fn func()) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn()
	}()
	return done
}

// TestHostDisableCancelsCalls：关闭 MCP 时进行中的长调用随之取消，socket 与 HTTP、两代协议上
// 关闭与 HTTP 服务的 Shutdown 都不等它到时限；再开启后调用照常执行。
func TestHostDisableCancelsCalls(t *testing.T) {
	for _, era := range eras {
		t.Run("socket/"+era.name, func(t *testing.T) {
			s, started := newBlockingServer(t, newTestService(t))
			path := socketPath(t)
			h := NewHost(s, HostOptions{Socket: path})
			t.Cleanup(func() { h.SetEnabled(false) })
			h.SetEnabled(true)
			ended := startLongCall(t, started, dialSocket(t, path, era.version))
			within(t, "关闭 MCP", runAsync(func() { h.SetEnabled(false) }))
			within(t, "调用结束", ended)

			h.SetEnabled(true)
			if out := mustCall(t, dialSocket(t, path, era.version), "block", map[string]any{"seconds": 0}); out != "done" {
				t.Errorf("再开启后的调用: %s", out)
			}
		})
		t.Run("http/"+era.name, func(t *testing.T) {
			s, started := newBlockingServer(t, newTestService(t))
			var m mountRecorder
			h := NewHost(s, HostOptions{Mount: m.mount})
			t.Cleanup(func() { h.SetEnabled(false) })
			h.SetEnabled(true)
			ts := httptest.NewServer(&m)
			t.Cleanup(ts.Close)
			c := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "0"}, nil)
			cs, err := c.Connect(context.Background(), &sdk.StreamableClientTransport{Endpoint: ts.URL, DisableStandaloneSSE: true},
				&sdk.ClientSessionOptions{ProtocolVersion: era.version})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = cs.Close() })
			ended := startLongCall(t, started, cs)
			within(t, "关闭 MCP 并停止 HTTP 服务", runAsync(func() {
				h.SetEnabled(false)
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				_ = ts.Config.Shutdown(ctx)
			}))
			within(t, "调用结束", ended)
		})
	}
}

// settledConns 是 h 正在监听的 socket 上处理完的连接数，没在监听时为 -1。
func settledConns(h *Host) int64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.sock == nil {
		return -1
	}
	return h.sock.settled.Load()
}

// TestHostTakesOverSocket：socket 被另一个实例占着时，那个实例关闭 MCP、删掉 socket 文件后由本实例接手；
// 文件还在时不去试连它。本实例关闭 MCP 后，等着接手的检查随之停止。
func TestHostTakesOverSocket(t *testing.T) {
	path := socketPath(t)
	first := NewHost(newServer(t, newTestService(t), Access{}), HostOptions{Socket: path})
	second := NewHost(newServer(t, newTestService(t), Access{}), HostOptions{Socket: path})
	t.Cleanup(func() {
		first.SetEnabled(false)
		second.SetEnabled(false)
	})
	first.SetEnabled(true)
	second.SetEnabled(true)
	stop := second.pendingRetry()
	if st := second.Status().Socket.State; st != SocketInUse || stop == nil {
		t.Fatalf("另一个实例占用时应报 in_use 并等着接手: %s", st)
	}

	// 判断占用时的那次试连要等 first 处理完再计数：Linux 与 Windows 上它建了会话又断开，
	// macOS 上对端已断开、取不到 PID，连接没建会话就关掉。
	waitFor(t, "试连处理完", func() bool { return settledConns(first) >= 1 })
	settled := settledConns(first)
	if second.takeOverSocket(stop) {
		t.Fatal("socket 文件还在时不应接手")
	}
	time.Sleep(200 * time.Millisecond)
	if got := settledConns(first); got != settled {
		t.Fatalf("文件还在时不应试连另一个实例（处理过的连接 %d → %d）", settled, got)
	}

	first.SetEnabled(false)
	if !second.takeOverSocket(stop) || second.pendingRetry() != nil {
		t.Fatal("另一个实例关闭 MCP 后应接手并停止检查")
	}
	if st := second.Status().Socket.State; st != SocketListening {
		t.Fatalf("接手后应在监听: %s", st)
	}
	mustCall(t, dialSocket(t, path, ""), "get_status", nil)

	// second 占着时 first 重新开启，随后先关闭 MCP：second 再删掉 socket 文件，first 的检查也不接手。
	first.SetEnabled(true)
	stale := first.pendingRetry()
	first.SetEnabled(false)
	second.SetEnabled(false)
	if !first.takeOverSocket(stale) || first.Status().Socket.State != SocketOff {
		t.Fatalf("关闭 MCP 后检查应停止、不接手: %+v", first.Status().Socket)
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("关闭 MCP 后检查不应重新监听: %v", err)
	}
}
