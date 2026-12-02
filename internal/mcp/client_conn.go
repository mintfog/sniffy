// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package mcp

import (
	"bytes"
	"encoding/json"
	"net"
	"sync"
	"time"

	"github.com/mintfog/sniffy/internal/mcp/unixsock"
)

// clientConn 是 socket 会话的连接，从客户端发来的消息里记下它报上的名称与版本和最近一次收到消息的时间，
// 供 MCP 页列出在线的客户端。
type clientConn struct {
	conn *net.UnixConn

	mu         sync.Mutex
	buf        lineBuffer
	client     clientImpl
	lastActive time.Time
	// onClient 在客户端第一次报上名称或名称变了时调用。
	onClient func()
}

// clientImpl 是客户端在 initialize（2025-11-25）或每个请求的 _meta（2026-07-28）里报的名称与版本。
type clientImpl struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

func newClientConn(c *net.UnixConn, onClient func()) *clientConn {
	return &clientConn{conn: c, onClient: onClient, lastActive: time.Now()}
}

func (c *clientConn) Read(p []byte) (int, error) {
	n, err := unixsock.Read(c.conn, p)
	c.mu.Lock()
	renamed := false
	for _, line := range c.buf.lines(p[:n]) {
		if info := clientInfo(line); info != nil && *info != c.client {
			c.client, renamed = *info, true
		}
	}
	if n > 0 {
		c.lastActive = time.Now()
	}
	c.mu.Unlock()
	if renamed && c.onClient != nil {
		c.onClient()
	}
	return n, err
}

func (c *clientConn) Write(p []byte) (int, error) { return c.conn.Write(p) }

func (c *clientConn) Close() error { return c.conn.Close() }

// clientState 返回客户端报上的名称与版本和最近一次收到消息的时间。
func (c *clientConn) clientState() (clientImpl, time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.client, c.lastActive
}

// clientInfo 返回一帧消息里客户端报上的名称与版本，没有时为 nil。解析不了的帧 SDK 自会报错。
func clientInfo(line []byte) *clientImpl {
	var f struct {
		Params struct {
			ClientInfo *clientImpl `json:"clientInfo"`
			Meta       struct {
				ClientInfo *clientImpl `json:"io.modelcontextprotocol/clientInfo"`
			} `json:"_meta"`
		} `json:"params"`
	}
	if json.Unmarshal(line, &f) != nil {
		return nil
	}
	if f.Params.ClientInfo != nil {
		return f.Params.ClientInfo
	}
	return f.Params.Meta.ClientInfo
}

// lineBuffer 把字节流切成换行分隔的帧，跨两次读的帧先存着。
type lineBuffer struct{ partial []byte }

func (l *lineBuffer) lines(p []byte) [][]byte {
	var out [][]byte
	for {
		i := bytes.IndexByte(p, '\n')
		if i < 0 {
			l.partial = append(l.partial, p...)
			return out
		}
		line := p[:i]
		if len(l.partial) > 0 {
			line = append(l.partial, line...)
			l.partial = nil
		}
		out = append(out, line)
		p = p[i+1:]
	}
}
