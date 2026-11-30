// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package mcp

import (
	"errors"
	"log"
	"net/http"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

// socket 的状态。
const (
	SocketOff       = "off"
	SocketListening = "listening"
	// SocketInUse 表示另一个 Sniffy 实例已在同一路径上提供 MCP。
	SocketInUse  = "in_use"
	SocketFailed = "failed"
)

// HostOptions 是 Host 接入 MCP 的方式。
type HostOptions struct {
	// Socket 是本机 socket 的路径；SocketErr 是路径不可用的原因，此时不监听 socket。
	Socket    string
	SocketErr error
	// Mount 挂上或（参数为 nil 时）取下管理 API 上的 /mcp，供 headless 使用。
	Mount func(http.Handler)
	// HTTP 是桌面版单独监听的本机端点。
	HTTP *HTTPEndpoint
	// OnChange 在状态变化时收到新的修订号。
	OnChange func(revision uint64)
}

// Host 按总开关启停 MCP 的接入：开着时监听本机 socket、挂上 /mcp（headless 在管理 API 上，桌面在本机
// HTTP 端点上），关闭时取下两者、取消进行中的调用，socket 上的会话随之断开（/mcp 是无状态的，没有长连的会话）。
// headless 与桌面共用，改了总开关立刻生效。
type Host struct {
	srv      *Server
	opts     HostOptions
	mount    func(http.Handler)
	handler  http.Handler
	revision atomic.Uint64

	mu        sync.Mutex
	on        bool
	sock      *SocketListener
	sockState string
	sockErr   string
	// retryStop 在 socket 被另一个实例占着、等着接手时不为空，关闭它即停止检查，见 retrySocketLocked。
	retryStop chan struct{}
}

// Status 是 AI 助手页显示的 MCP 接入状态。Revision 随每次变化递增，供调用方丢弃迟到的旧快照。
type Status struct {
	Revision uint64       `json:"revision"`
	Enabled  bool         `json:"enabled"`
	Socket   SocketStatus `json:"socket"`
	// HTTP 是桌面版的本机端点，headless 没有。
	HTTP    *HTTPStatus `json:"http,omitempty"`
	Clients []Client    `json:"clients"`
}

// SocketStatus 是本机 socket 的状态。
type SocketStatus struct {
	Path  string `json:"path,omitempty"`
	State string `json:"state"`
	Error string `json:"error,omitempty"`
}

// NewHost 构造关闭状态的 Host。
func NewHost(srv *Server, opts HostOptions) *Host {
	h := &Host{srv: srv, opts: opts, handler: srv.HTTPHandler(), sockState: SocketOff}
	srv.audit.setOnRecord(h.NotifyChanged)
	switch {
	case opts.HTTP != nil:
		h.mount = opts.HTTP.mount
		opts.HTTP.onChange = h.NotifyChanged
	case opts.Mount != nil:
		h.mount = opts.Mount
	default:
		h.mount = func(http.Handler) {}
	}
	return h
}

// Server 返回 Host 启停的 MCP 服务。
func (h *Host) Server() *Server { return h.srv }

// Enabled 报告 MCP 是否开着。
func (h *Host) Enabled() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.on
}

// NotifyChanged 递增修订号并通知 OnChange；Host 之外的状态（如中继的安装）变了也用它通知界面。
func (h *Host) NotifyChanged() {
	r := h.revision.Add(1)
	if h.opts.OnChange != nil {
		h.opts.OnChange(r)
	}
}

// SetHTTP 按设置配置本机 HTTP 端点，没有端点时什么也不做。
func (h *Host) SetHTTP(enabled bool, port int) {
	if h.opts.HTTP != nil {
		h.opts.HTTP.Configure(enabled, port)
	}
}

// HTTPToken 返回本机 HTTP 端点正在校验的 token，没有端点或没在监听时为空。
func (h *Host) HTTPToken() string {
	if h.opts.HTTP == nil {
		return ""
	}
	return h.opts.HTTP.Token()
}

// SetEnabled 打开或关闭 MCP，与当前状态相同时什么也不做。socket 起不来时记下原因供 AI 助手页显示，/mcp 照常可用。
func (h *Host) SetEnabled(on bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if on == h.on {
		return
	}
	h.on = on
	defer h.NotifyChanged()
	if !on {
		h.mount(nil)
		h.srv.stopCalls()
		if h.retryStop != nil {
			close(h.retryStop)
			h.retryStop = nil
		}
		if h.sock != nil {
			h.sock.Close()
			h.sock = nil
		}
		h.sockState, h.sockErr = SocketOff, ""
		log.Printf("MCP 已关闭")
		return
	}
	h.srv.resumeCalls()
	h.mount(h.handler)
	a := h.srv.Access()
	log.Printf("MCP 已开启：修改档 %s，发请求档 %s，读取凭据原文 %s，管理全部规则与插件 %s", onOffZh(a.Modify), onOffZh(a.Network), onOffZh(a.Reveal), onOffZh(a.ManageAll))
	h.listenSocketLocked()
}

func (h *Host) listenSocketLocked() {
	if h.opts.Socket == "" {
		if h.opts.SocketErr != nil {
			h.sockState, h.sockErr = SocketFailed, h.opts.SocketErr.Error()
			log.Printf("MCP 的本机 socket 不可用: %v", h.opts.SocketErr)
		}
		return
	}
	if errors.Is(h.trySocketLocked(), ErrSocketInUse) {
		h.retrySocketLocked()
	}
}

// trySocketLocked 在 socket 上监听，结果记进 sockState 与日志。
func (h *Host) trySocketLocked() error {
	sock, err := h.srv.listenSocket(h.opts.Socket, h.NotifyChanged)
	switch {
	case errors.Is(err, ErrSocketInUse):
		h.sockState, h.sockErr = SocketInUse, err.Error()
		log.Printf("%v，本实例不监听 %s，它关闭 MCP 或退出后由本实例接手", err, h.opts.Socket)
	case err != nil:
		h.sockState, h.sockErr = SocketFailed, err.Error()
		log.Printf("MCP 的本机 socket 未开启: %v", err)
	default:
		h.sock, h.sockState, h.sockErr = sock, SocketListening, ""
		log.Printf("MCP 本机 socket 监听于 %s", h.opts.Socket)
	}
	return err
}

// retrySocketLocked 在另一个实例占着 socket 时定时检查，它关闭 MCP 或退出时删掉 socket 文件，本实例随即接手。
func (h *Host) retrySocketLocked() {
	stop := make(chan struct{})
	h.retryStop = stop
	go func() {
		t := time.NewTicker(socketCheckInterval)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
			}
			if h.takeOverSocket(stop) {
				return
			}
		}
	}()
}

// takeOverSocket 在 socket 文件不见了时接手监听，不必再检查时返回 true。文件还在时不试连：试连会在
// 那个实例上建一个空会话、记两行日志；它异常退出留下的文件，要等本实例重新开启 MCP 时才认出是残留。
func (h *Host) takeOverSocket(stop chan struct{}) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.retryStop != stop {
		return true
	}
	if _, err := os.Lstat(h.opts.Socket); err == nil {
		return false
	}
	if errors.Is(h.trySocketLocked(), ErrSocketInUse) {
		return false
	}
	h.retryStop = nil
	h.NotifyChanged()
	return true
}

// Status 返回当前的接入状态与在线的客户端。
func (h *Host) Status() Status {
	// 先取修订号：快照至少与它一样新，调用方按修订号丢弃旧快照时不会丢掉新的。
	st := Status{Revision: h.revision.Load(), Clients: []Client{}}
	h.mu.Lock()
	defer h.mu.Unlock()
	st.Enabled = h.on
	st.Socket = SocketStatus{Path: h.opts.Socket, State: h.sockState, Error: h.sockErr}
	if h.sock != nil {
		st.Clients = h.sock.Clients()
	}
	if h.opts.HTTP != nil {
		hs := h.opts.HTTP.Status()
		st.HTTP = &hs
	}
	return st
}

// DisconnectAll 断开 socket 上的全部会话，MCP 照常开着，客户端可以重连。
func (h *Host) DisconnectAll() {
	h.mu.Lock()
	sock := h.sock
	h.mu.Unlock()
	if sock != nil {
		sock.DisconnectAll()
	}
}

// onOffZh 是日志里的「开」「关」。
func onOffZh(on bool) string {
	if on {
		return "开"
	}
	return "关"
}
