// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package relay

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mintfog/sniffy/internal/mcp/socketpath"
)

// socketPath 返回只有当前用户能访问的目录里的 socket 路径：umask 为 002 时 t.TempDir() 组可写，
// 中继不连其中的 socket。
func socketPath(t *testing.T) string {
	return filepath.Join(privateDir(t), "mcp.sock")
}

func privateDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func listen(t *testing.T, path string) *net.UnixListener {
	t.Helper()
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	return ln
}

func TestRunWithoutSniffy(t *testing.T) {
	var stdout, stderr bytes.Buffer
	start := time.Now()
	code := Run(socketPath(t), 300*time.Millisecond, strings.NewReader(""), &stdout, &stderr)
	if code != 1 || !strings.HasPrefix(stderr.String(), notRunning+"\n") {
		t.Fatalf("code %d, stderr %q", code, stderr.String())
	}
	if elapsed := time.Since(start); elapsed < 300*time.Millisecond {
		t.Fatalf("应等满 wait 才放弃，只等了 %v", elapsed)
	}
	if stdout.Len() != 0 {
		t.Fatalf("stdout 只能有协议数据: %q", stdout.String())
	}
}

func TestRunBadOverride(t *testing.T) {
	t.Setenv(socketpath.EnvVar, "relative.sock")
	var stderr bytes.Buffer
	if code := Run("", time.Second, strings.NewReader(""), io.Discard, &stderr); code != 2 || !strings.Contains(stderr.String(), socketpath.EnvVar) {
		t.Fatalf("code %d, stderr %q", code, stderr.String())
	}
}

// TestRunWaitsForSocket：客户端比 Sniffy 先启动时，socket 在等待期间出现即可连上。
func TestRunWaitsForSocket(t *testing.T) {
	path := socketPath(t)
	go func() {
		time.Sleep(300 * time.Millisecond)
		ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
		if err != nil {
			return
		}
		defer ln.Close()
		c, err := ln.Accept()
		if err == nil {
			_, _ = c.Write([]byte("ready\n"))
			c.Close()
		}
	}()
	var stdout, stderr bytes.Buffer
	if code := Run(path, 3*time.Second, strings.NewReader(""), &stdout, &stderr); code != 0 || stdout.String() != "ready\n" {
		t.Fatalf("code %d, stdout %q, stderr %q", code, stdout.String(), stderr.String())
	}
}

// TestRunHalfClose：stdin 结束后中继只半关闭写方向，服务端读到 EOF 后发出的数据仍能送达。
func TestRunHalfClose(t *testing.T) {
	path := socketPath(t)
	ln := listen(t, path)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		in := bufio.NewScanner(c)
		var n int
		for in.Scan() {
			n++
			_, _ = c.Write([]byte("echo " + in.Text() + "\n"))
		}
		time.Sleep(100 * time.Millisecond)
		_, _ = fmt.Fprintf(c, "bye after %d\n", n)
	}()
	var stdout, stderr bytes.Buffer
	code := Run(path, time.Second, strings.NewReader("a\nb\n"), &stdout, &stderr)
	if want := "echo a\necho b\nbye after 2\n"; code != 0 || stdout.String() != want {
		t.Fatalf("code %d, stdout %q, want %q, stderr %q", code, stdout.String(), want, stderr.String())
	}
}

// TestRunExitsWhenSniffyCloses：socket 先断开时立即退出，不等仍开着的 stdin。
func TestRunExitsWhenSniffyCloses(t *testing.T) {
	path := socketPath(t)
	ln := listen(t, path)
	go func() {
		if c, err := ln.Accept(); err == nil {
			c.Close()
		}
	}()
	stdin, w := io.Pipe()
	defer w.Close()
	done := make(chan int)
	go func() { done <- Run(path, time.Second, stdin, io.Discard, io.Discard) }()
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("code %d", code)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Sniffy 断开后中继没有退出")
	}
}
