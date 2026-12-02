// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package mcp

import (
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

const peerDialEnv = "SNIFFY_TEST_PEER_DIAL"

// TestPeerDialHelper 是 TestCheckPeerOtherUser 以另一个用户拉起的子进程：连上 socket 后等对端关闭。
func TestPeerDialHelper(t *testing.T) {
	path := os.Getenv(peerDialEnv)
	if path == "" {
		t.Skip("只作为子进程运行")
	}
	c, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, c)
}

// acceptOne 在 dir 里监听，等一个连接。
func acceptOne(t *testing.T, dir string, dial func(path string)) *net.UnixConn {
	t.Helper()
	path := filepath.Join(dir, "peer.sock")
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if err := os.Chmod(path, 0o777); err != nil {
		t.Fatal(err)
	}
	go dial(path)
	c, err := ln.AcceptUnix()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func TestCheckPeerSameUser(t *testing.T) {
	c := acceptOne(t, t.TempDir(), func(path string) {
		if c, err := net.Dial("unix", path); err == nil {
			t.Cleanup(func() { c.Close() })
		}
	})
	if pid, err := checkPeer(c); err != nil || pid != os.Getpid() {
		t.Fatalf("checkPeer = %d, %v; want %d", pid, err, os.Getpid())
	}
}

// TestCheckPeerOtherUser 以 nobody 的身份连入，须被拒绝。需要 root 才能切换用户。
func TestCheckPeerOtherUser(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("需要 root 以另一个用户拉起子进程")
	}
	// 子进程要能执行测试程序、进入 socket 所在的目录。
	dir, err := os.MkdirTemp("", "sniffy-peer-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "mcp.test")
	data, err := os.ReadFile(self)
	if err != nil || os.WriteFile(bin, data, 0o755) != nil {
		t.Fatal(err)
	}
	var cmd *exec.Cmd
	c := acceptOne(t, dir, func(path string) {
		cmd = exec.Command(bin, "-test.run=^TestPeerDialHelper$")
		cmd.Env = append(os.Environ(), peerDialEnv+"="+path)
		cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: 65534, Gid: 65534}}
		_ = cmd.Run()
	})
	_, err = checkPeer(c)
	if err == nil || !strings.Contains(err.Error(), "uid 65534") {
		t.Fatalf("另一个用户的连接应被拒绝: %v", err)
	}
	c.Close()
}
