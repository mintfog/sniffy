// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package mcp

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mintfog/sniffy/internal/platform"
)

// socketPath 返回测试用的 socket 路径，所在的 sniffy 目录尚未创建，测试结束时删除。t.TempDir() 的路径带着
// 测试名，在 macOS 的临时目录下会超过 Unix socket 路径 104 字节的上限，故另建在 /tmp 下的短目录里。
func socketPath(t *testing.T) string {
	t.Helper()
	base := os.TempDir()
	if runtime.GOOS != "windows" {
		base = "/tmp"
	}
	dir, err := os.MkdirTemp(base, "sniffy-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return filepath.Join(dir, "sniffy", "mcp.sock")
}

// newSocket 在新建的目录里监听，返回监听器与 socket 路径。
func newSocket(t *testing.T) (*SocketListener, string) {
	t.Helper()
	path := socketPath(t)
	l, err := newServer(t, newTestService(t), Access{}).ListenSocket(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(l.Close)
	return l, path
}

func dialSocket(t *testing.T, path, version string) *sdk.ClientSession {
	t.Helper()
	conn, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	c := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "0"}, nil)
	cs, err := c.Connect(context.Background(), &sdk.IOTransport{Reader: conn, Writer: conn}, &sdk.ClientSessionOptions{ProtocolVersion: version})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func (l *SocketListener) sessionCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.sessions)
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !cond(); {
		if time.Now().After(deadline) {
			t.Fatalf("等待超时: %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestSocketSessionsOnBothEras(t *testing.T) {
	_, path := newSocket(t)
	for _, era := range eras {
		cs := dialSocket(t, path, era.version)
		if got := cs.InitializeResult().ProtocolVersion; got != era.name {
			t.Fatalf("%s: 协商出 %q", era.name, got)
		}
		if !slices.Contains(toolNames(t, cs), "get_status") {
			t.Fatalf("%s: 工具列表里没有 get_status", era.name)
		}
		if text := mustCall(t, cs, "get_status", nil); text == "" {
			t.Fatalf("%s: get_status 没有输出", era.name)
		}
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(filepath.Dir(path))
		if err != nil || info.Mode().Perm() != 0o700 {
			t.Fatalf("socket 目录应为 0700: %v, %v", info.Mode(), err)
		}
	}
}

func TestSocketDirChecks(t *testing.T) {
	srv := newServer(t, newTestService(t), Access{})
	base := t.TempDir()
	file := filepath.Join(base, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	cases := map[string]string{"不是目录": file}
	if err := os.Symlink(base, filepath.Join(base, "link")); err == nil {
		cases["链接"] = filepath.Join(base, "link")
	}
	// 已存在的目录不替用户收紧。Windows 上新建的目录继承父目录的权限，别的用户可能也能访问。
	wide := filepath.Join(base, "wide")
	if err := os.Mkdir(wide, 0o700); err != nil || os.Chmod(wide, 0o755) != nil {
		t.Fatal(err)
	}
	cases["权限过宽"] = wide
	if runtime.GOOS != "windows" {
		if os.Getuid() == 0 {
			other := filepath.Join(base, "other")
			if err := os.Mkdir(other, 0o700); err != nil || os.Chown(other, 65534, 65534) != nil {
				t.Fatal(err)
			}
			cases["属主不是当前用户"] = other
		}
	}
	for name, dir := range cases {
		if l, err := srv.ListenSocket(filepath.Join(dir, "mcp.sock")); err == nil {
			l.Close()
			t.Errorf("%s: 不应在其中监听", name)
		}
	}
}

// TestSocketReusesOwnDir：新建的目录收紧为只有当前用户能访问，下次启动沿用它。
func TestSocketReusesOwnDir(t *testing.T) {
	l, path := newSocket(t)
	if only, err := platform.OwnerOnly(filepath.Dir(path)); err != nil || !only {
		t.Fatalf("新建的目录应只有当前用户能访问: %v, %v", only, err)
	}
	l.Close()
	again, err := newServer(t, newTestService(t), Access{}).ListenSocket(path)
	if err != nil {
		t.Fatalf("应沿用上次建的目录: %v", err)
	}
	again.Close()
}

func TestSocketStaleAndInUse(t *testing.T) {
	path := socketPath(t)
	if err := os.Mkdir(filepath.Dir(path), 0o700); err != nil || platform.RestrictToOwner(filepath.Dir(path)) != nil {
		t.Fatal(err)
	}
	stale, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	stale.SetUnlinkOnClose(false)
	stale.Close()

	srv := newServer(t, newTestService(t), Access{})
	l, err := srv.ListenSocket(path)
	if err != nil {
		t.Fatalf("残留的 socket 应被替换: %v", err)
	}
	defer l.Close()
	if second, err := srv.ListenSocket(path); !errors.Is(err, ErrSocketInUse) {
		if second != nil {
			second.Close()
		}
		t.Fatalf("socket 有人服务时应报 ErrSocketInUse: %v", err)
	}
	dialSocket(t, path, "")
}

// TestSocketKeepsOtherFiles socket 的位置上是普通文件时报错，不删它。
func TestSocketKeepsOtherFiles(t *testing.T) {
	path := socketPath(t)
	if err := os.Mkdir(filepath.Dir(path), 0o700); err != nil || platform.RestrictToOwner(filepath.Dir(path)) != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if l, err := newServer(t, newTestService(t), Access{}).ListenSocket(path); err == nil {
		l.Close()
		t.Fatal("位置上是普通文件时应报错")
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "keep" {
		t.Fatalf("普通文件不应被删: %q %v", b, err)
	}
}

func TestSocketRepair(t *testing.T) {
	l, path := newSocket(t)
	cs := dialSocket(t, path, "")
	if err := os.RemoveAll(filepath.Dir(path)); err != nil {
		t.Fatal(err)
	}
	l.repair()
	dialSocket(t, path, "")
	if _, err := cs.ListTools(context.Background(), nil); err != nil {
		t.Fatalf("重建 socket 不应影响已在的会话: %v", err)
	}
}

func TestSocketClose(t *testing.T) {
	l, path := newSocket(t)
	cs := dialSocket(t, path, "")
	waitFor(t, "会话建立", func() bool { return l.sessionCount() == 1 })
	l.Close()
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("关闭后应删除 socket 文件: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- cs.Wait() }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("关闭后会话没有断开")
	}
	l.Close()
}

// TestSocketCloseKeepsOthersFile：socket 文件被换成另一个实例的之后，关闭时不删别人的。
func TestSocketCloseKeepsOthersFile(t *testing.T) {
	l, path := newSocket(t)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	other, err := newServer(t, newTestService(t), Access{}).ListenSocket(path)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	l.Close()
	dialSocket(t, path, "")
}

func TestSocketSessionLimit(t *testing.T) {
	l, path := newSocket(t)
	for range socketSessionLimit {
		c, err := net.Dial("unix", path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
	}
	waitFor(t, "会话达到上限", func() bool { return l.sessionCount() == socketSessionLimit })
	extra, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer extra.Close()
	_ = extra.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := extra.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatalf("超出上限的连接应被关闭: %v", err)
	}
	if n := l.sessionCount(); n != socketSessionLimit {
		t.Fatalf("会话数 %d", n)
	}
}

// TestSocketClients：两代协议的客户端名称都能报上来（旧版在 initialize 里，新版在每个请求的 _meta 里），
// 连上的进程就是测试进程本身。
func TestSocketClients(t *testing.T) {
	l, path := newSocket(t)
	for i, era := range eras {
		dialSocket(t, path, era.version)
		waitFor(t, era.name+" 的客户端报上名称", func() bool {
			c := l.Clients()
			return len(c) == i+1 && c[i].Name == "test"
		})
	}
	clients := l.Clients()
	if clients[0].ID >= clients[1].ID {
		t.Fatalf("应按连上的先后排列: %+v", clients)
	}
	for _, c := range clients {
		if c.Version != "0" || c.PID != os.Getpid() || c.ConnectedAt.IsZero() || c.LastActive.Before(c.ConnectedAt) {
			t.Fatalf("客户端信息不对: %+v", c)
		}
		if runtime.GOOS == "linux" && c.Program == "" {
			t.Fatalf("Linux 上应查到连上来的程序: %+v", c)
		}
	}
}

// TestSocketDisconnectAll：全部断开后会话都结束，socket 照常可连。
func TestSocketDisconnectAll(t *testing.T) {
	l, path := newSocket(t)
	cs := dialSocket(t, path, "")
	waitFor(t, "会话建立", func() bool { return l.sessionCount() == 1 })
	l.DisconnectAll()
	done := make(chan error, 1)
	go func() { done <- cs.Wait() }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("全部断开后会话没有结束")
	}
	waitFor(t, "会话移除", func() bool { return l.sessionCount() == 0 })
	dialSocket(t, path, "")
}
