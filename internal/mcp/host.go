// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package mcp

import (
	"errors"
	"log"
	"net/http"
	"sync"
)

// Host 按总开关启停 MCP 的接入：开着时监听本机 socket、在管理 API 上挂 /mcp，关闭时取下两者，
// socket 上的会话随之断开（/mcp 是无状态的，没有长连的会话）。headless 与桌面共用，设置页改了总开关
// 立刻生效。
type Host struct {
	srv     *Server
	socket  string
	mount   func(http.Handler)
	handler http.Handler

	mu   sync.Mutex
	on   bool
	sock *SocketListener
}

// NewHost 构造关闭状态的 Host。socket 为空时不监听本机 socket；mount 挂上或（参数为 nil 时）取下 /mcp。
func NewHost(srv *Server, socket string, mount func(http.Handler)) *Host {
	return &Host{srv: srv, socket: socket, mount: mount, handler: srv.HTTPHandler()}
}

// Server 返回 Host 启停的 MCP 服务。
func (h *Host) Server() *Server { return h.srv }

// Enabled 报告 MCP 是否开着。
func (h *Host) Enabled() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.on
}

// SetEnabled 打开或关闭 MCP，与当前状态相同时什么也不做。socket 起不来时只记日志，/mcp 照常可用。
func (h *Host) SetEnabled(on bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if on == h.on {
		return
	}
	h.on = on
	if !on {
		h.mount(nil)
		if h.sock != nil {
			h.sock.Close()
			h.sock = nil
		}
		log.Printf("MCP 已关闭")
		return
	}
	h.mount(h.handler)
	a := h.srv.Access()
	log.Printf("MCP 已开启：修改档 %s，发请求档 %s，读取凭据原文 %s", onOffZh(a.Modify), onOffZh(a.Network), onOffZh(a.Reveal))
	if h.socket == "" {
		return
	}
	sock, err := h.srv.ListenSocket(h.socket)
	switch {
	case errors.Is(err, ErrSocketInUse):
		log.Printf("%v，本实例不监听 %s，管理 API 上的 /mcp 照常可用", err, h.socket)
	case err != nil:
		log.Printf("MCP 的本机 socket 未开启: %v", err)
	default:
		h.sock = sock
		log.Printf("MCP 本机 socket 监听于 %s", h.socket)
	}
}

// onOffZh 是日志里的「开」「关」。
func onOffZh(on bool) string {
	if on {
		return "开"
	}
	return "关"
}
