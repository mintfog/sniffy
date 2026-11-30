// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package mcp

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"sync"
	"time"
)

// drainWait 是客户端半关闭后等进行中的请求答复的最长时间。
const drainWait = 2 * time.Minute

// drainConn 让 socket 会话在客户端半关闭后答完已收到的请求再结束。中继在 stdin 结束时只关闭写方向
// （printf … | sniffy -mcp-relay 这样的一次性调用），SDK 读到 EOF 就结束会话，还没写出的答复会丢掉；
// 这里记下已收到、未答复的请求 ID，读到 EOF 时先等它们答完，再把 EOF 交给 SDK。
type drainConn struct {
	conn *net.UnixConn

	mu      sync.Mutex
	pending map[string]bool
	in, out lineBuffer
	closed  bool
	// changed 在答复了一个请求或连接关闭时收到信号，等待方据此重新检查。
	changed chan struct{}

	// client 是客户端报上的名称与版本，lastActive 是最近一次收到消息的时间，供 AI 助手页列出在线的客户端。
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

func newDrainConn(c *net.UnixConn, onClient func()) *drainConn {
	return &drainConn{conn: c, pending: map[string]bool{}, changed: make(chan struct{}, 1), onClient: onClient, lastActive: time.Now()}
}

func (d *drainConn) Read(p []byte) (int, error) {
	n, err := d.conn.Read(p)
	d.mu.Lock()
	renamed := false
	for _, line := range d.in.lines(p[:n]) {
		if info := trackFrame(line, d.pending, true); info != nil && *info != d.client {
			d.client, renamed = *info, true
		}
	}
	if n > 0 {
		d.lastActive = time.Now()
	}
	d.mu.Unlock()
	if renamed && d.onClient != nil {
		d.onClient()
	}
	if err == io.EOF {
		d.waitPending()
	}
	return n, err
}

func (d *drainConn) Write(p []byte) (int, error) {
	n, err := d.conn.Write(p)
	d.mu.Lock()
	for _, line := range d.out.lines(p[:n]) {
		trackFrame(line, d.pending, false)
	}
	d.mu.Unlock()
	d.signal()
	return n, err
}

// clientState 返回客户端报上的名称与版本和最近一次收到消息的时间。
func (d *drainConn) clientState() (clientImpl, time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.client, d.lastActive
}

func (d *drainConn) Close() error {
	d.mu.Lock()
	d.closed = true
	d.mu.Unlock()
	d.signal()
	return d.conn.Close()
}

func (d *drainConn) signal() {
	select {
	case d.changed <- struct{}{}:
	default:
	}
}

// waitPending 等到没有未答复的请求、连接被关闭或等满 drainWait。
func (d *drainConn) waitPending() {
	timeout := time.NewTimer(drainWait)
	defer timeout.Stop()
	for {
		d.mu.Lock()
		done := len(d.pending) == 0 || d.closed
		d.mu.Unlock()
		if done {
			return
		}
		select {
		case <-d.changed:
		case <-timeout.C:
			return
		}
	}
}

// frame 是判断 JSON-RPC 消息种类所需的字段。
type frame struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params struct {
		RequestID  json.RawMessage `json:"requestId"`
		ClientInfo *clientImpl     `json:"clientInfo"`
		Meta       struct {
			ClientInfo *clientImpl `json:"io.modelcontextprotocol/clientInfo"`
		} `json:"_meta"`
	} `json:"params"`
}

// trackFrame 按一帧消息更新未答复的请求：收到带 ID 的请求时记下，写出答复或收到取消通知时去掉。
// 收到的消息带着客户端的名称时返回它。解析不了的帧不影响记录，SDK 自会报错。
func trackFrame(line []byte, pending map[string]bool, inbound bool) *clientImpl {
	var f frame
	if json.Unmarshal(line, &f) != nil {
		return nil
	}
	switch {
	case inbound && f.Method == "notifications/cancelled":
		delete(pending, string(f.Params.RequestID))
	case inbound && f.Method != "" && len(f.ID) > 0:
		pending[string(f.ID)] = true
	case !inbound && f.Method == "" && len(f.ID) > 0:
		delete(pending, string(f.ID))
	}
	if !inbound {
		return nil
	}
	if f.Params.ClientInfo != nil {
		return f.Params.ClientInfo
	}
	return f.Params.Meta.ClientInfo
}

// lineBuffer 把字节流切成换行分隔的帧，跨两次读写的帧先存着。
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
