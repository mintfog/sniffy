// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

// Package unixsock 是 Sniffy 与中继 sniffy-mcp 读本机 socket 连接的共用办法，只依赖标准库。
package unixsock

import (
	"errors"
	"io"
	"net"
	"os"
	"runtime"
	"time"
)

// windowsPoll 是 Windows 上挂起的读重新发起的间隔。Windows 的 AF_UNIX 偶尔不完成对端关闭时挂起的读：
// 读一直不返回，写也照常成功，重新发起的读立刻拿到 EOF；实测约 3% 的连接会这样。
const windowsPoll = time.Second

// Read 同 c.Read，只是在 Windows 上每隔 windowsPoll 重新发起一次读，对端关闭后最迟这么久读到 EOF。
// 它占用 c 的读截止时间，调用方不能另设。
func Read(c *net.UnixConn, p []byte) (int, error) {
	if runtime.GOOS != "windows" {
		return c.Read(p)
	}
	for {
		if err := c.SetReadDeadline(time.Now().Add(windowsPoll)); err != nil {
			return 0, err
		}
		n, err := c.Read(p)
		if !errors.Is(err, os.ErrDeadlineExceeded) {
			return n, err
		}
		if n > 0 {
			return n, nil
		}
	}
}

// Reader 返回按 Read 读取 c 的 io.Reader。
func Reader(c *net.UnixConn) io.Reader { return reader{c} }

type reader struct{ c *net.UnixConn }

func (r reader) Read(p []byte) (int, error) { return Read(r.c, p) }
