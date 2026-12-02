// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

// Package relay 是 MCP 的 stdio 中继：MCP 客户端把中继当作 stdio 服务端拉起，中继连上 Sniffy 的
// 本机 socket，在 stdin/stdout 与 socket 之间逐字节转发，不解析协议，协议与工具升级都不需要更换中继。
// 只依赖标准库，独立的中继程序 sniffy-mcp 因此不链接 MCP SDK。
//
// 中继不写任何文件：被打包的客户端拉起时，写入会被重定向。诊断信息只写 stderr，客户端的 MCP 管理
// 界面会显示它。
package relay

import (
	"errors"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"time"

	"github.com/mintfog/sniffy/internal/mcp/socketpath"
	"github.com/mintfog/sniffy/internal/mcp/unixsock"
)

// DefaultWait 是等 socket 出现的默认时长：客户端可能与 Sniffy 同时启动。
const DefaultWait = 5 * time.Second

const notRunning = "Sniffy is not running, or MCP is disabled in its settings."

// Run 连上 socket 并转发到连接断开，返回进程的退出码。socket 为空时用 socketpath.Path。
func Run(socket string, wait time.Duration, stdin io.Reader, stdout, stderr io.Writer) int {
	if socket == "" {
		path, err := socketpath.Path()
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 2
		}
		socket = path
	}
	conn, err := dial(socket, wait)
	if err != nil {
		fmt.Fprintf(stderr, "%s\n(%v)\n", notRunning, err)
		return 1
	}
	// 等待期间目录可能还不存在，连上之后再核对，核对通过前不转发任何数据。
	if err := checkSocketDir(filepath.Dir(socket)); err != nil {
		_ = conn.Close()
		fmt.Fprintln(stderr, err)
		return 1
	}
	if err := forward(conn, stdin, stdout); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}

// dial 连接 socket，连不上时每隔一会儿重试，直到 wait 用完。
func dial(path string, wait time.Duration) (*net.UnixConn, error) {
	deadline := time.Now().Add(wait)
	for {
		conn, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: path, Net: "unix"})
		if err == nil || time.Now().After(deadline) {
			return conn, err
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// forward 双向转发。stdin 结束时只半关闭写方向，等 Sniffy 读到 EOF、结束会话并关闭连接后再返回；
// socket 先断开就立即返回，不等 stdin。
func forward(conn *net.UnixConn, stdin io.Reader, stdout io.Writer) error {
	defer conn.Close()
	go func() {
		_, _ = io.Copy(conn, stdin)
		_ = conn.CloseWrite()
	}()
	if _, err := io.Copy(stdout, unixsock.Reader(conn)); err != nil && !errors.Is(err, net.ErrClosed) {
		return fmt.Errorf("relay to Sniffy: %w", err)
	}
	return nil
}
