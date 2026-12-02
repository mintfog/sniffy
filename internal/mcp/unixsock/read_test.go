// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package unixsock

import (
	"io"
	"net"
	"path/filepath"
	"testing"
	"time"
)

// TestReaderSeesPeerClose：对端写完就关闭，读的一方收全数据并读到 EOF。多建几十个连接，Windows 上
// 总有几个挂起的读收不到对端关闭，要靠重新发起的读发现。
func TestReaderSeesPeerClose(t *testing.T) {
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(t.TempDir(), "s.sock"), Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_, _ = c.Write([]byte("hello"))
			_ = c.Close()
		}
	}()
	for i := range 50 {
		c, err := net.DialUnix("unix", nil, ln.Addr().(*net.UnixAddr))
		if err != nil {
			t.Fatal(err)
		}
		got := make(chan string, 1)
		go func() {
			b, _ := io.ReadAll(Reader(c))
			got <- string(b)
		}()
		select {
		case s := <-got:
			if s != "hello" {
				t.Fatalf("第 %d 个连接读到 %q", i, s)
			}
		case <-time.After(3 * windowsPoll):
			t.Fatalf("第 %d 个连接在对端关闭后没有读到 EOF", i)
		}
		_ = c.Close()
	}
}
