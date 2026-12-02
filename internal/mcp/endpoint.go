// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package mcp

import (
	"crypto/subtle"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mintfog/sniffy/internal/ownports"
	"github.com/mintfog/sniffy/internal/service"
)

// endpointHost 是本机 HTTP 端点监听的地址。需要从别的机器连接时用 headless。
const endpointHost = "127.0.0.1"

// HTTP 端点的状态。
const (
	HTTPOff       = "off"
	HTTPListening = "listening"
	HTTPFailed    = "failed"
)

// HTTPStatus 是本机 HTTP 端点的状态。ErrorCode 取 service.ProxyError* 的分类。
type HTTPStatus struct {
	Enabled   bool   `json:"enabled"`
	Port      int    `json:"port"`
	State     string `json:"state"`
	URL       string `json:"url,omitempty"`
	ErrorCode string `json:"errorCode,omitempty"`
	Error     string `json:"error,omitempty"`
}

// HTTPEndpoint 是桌面版在回环地址上单独监听的 /mcp，headless 的 /mcp 挂在管理 API 上。
// 设置里的开关打开且 MCP 总开关开着时才监听；监听失败只影响这个端点。
type HTTPEndpoint struct {
	// token 返回管理 API 的 token，缺失时生成，与 headless 共用同一份。
	token    func() (string, error)
	onChange func()

	mu      sync.Mutex
	handler http.Handler // MCP 总开关开着时由 Host 挂上
	enabled bool
	port    int
	srv     *http.Server
	ln      net.Listener
	tok     string // 运行中的监听校验的 token
	status  HTTPStatus
}

// NewHTTPEndpoint 构造关闭状态的端点。
func NewHTTPEndpoint(token func() (string, error)) *HTTPEndpoint {
	return &HTTPEndpoint{
		token:    token,
		onChange: func() {},
		port:     service.DefaultMCPHTTPPort,
		status:   HTTPStatus{Port: service.DefaultMCPHTTPPort, State: HTTPOff},
	}
}

// Configure 按设置打开、关闭端点或换端口。换端口时先关旧监听再绑新的。
func (e *HTTPEndpoint) Configure(enabled bool, port int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if port <= 0 {
		port = service.DefaultMCPHTTPPort
	}
	if enabled == e.enabled && port == e.port {
		return
	}
	e.enabled, e.port = enabled, port
	e.reconcileLocked()
}

// mount 由 Host 在总开关变化时调用，h 为 nil 表示 MCP 关闭。
func (e *HTTPEndpoint) mount(h http.Handler) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.handler = h
	e.reconcileLocked()
}

// Status 返回端点的当前状态。
func (e *HTTPEndpoint) Status() HTTPStatus {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.status
}

// Token 返回运行中的监听校验的 token，没在监听时为空。
func (e *HTTPEndpoint) Token() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.tok
}

// reconcileLocked 让监听与设置一致：在监听且端口没变时不动，否则关掉旧监听，需要时按新设置重新监听。
func (e *HTTPEndpoint) reconcileLocked() {
	want := e.enabled && e.handler != nil
	if e.srv != nil {
		if want && e.status.Port == e.port {
			return
		}
		// Serve 在自己的 goroutine 里登记监听，此前 Close 关不到它；自己关掉，端口立刻空出来。
		_ = e.srv.Close()
		_ = e.ln.Close()
		e.srv, e.ln, e.tok = nil, nil, ""
		log.Printf("MCP 本机 HTTP 端点已关闭")
	}
	e.status = HTTPStatus{Enabled: e.enabled, Port: e.port, State: HTTPOff}
	if want {
		e.listenLocked()
	}
	e.onChange()
}

func (e *HTTPEndpoint) listenLocked() {
	fail := func(code string, err error) {
		e.status.State, e.status.ErrorCode, e.status.Error = HTTPFailed, code, err.Error()
		log.Printf("MCP 本机 HTTP 端点未开启: %v", err)
	}
	token, err := e.token()
	if err == nil && token == "" {
		err = errors.New("token 为空")
	}
	if err != nil {
		fail(service.ProxyErrorListenFailed, fmt.Errorf("读取管理 API 的 token: %w", err))
		return
	}
	addr := net.JoinHostPort(endpointHost, strconv.Itoa(e.port))
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		fail(service.ListenErrorCode(err), err)
		return
	}
	ln = ownports.Track(ln)
	// WriteTimeout 为 0：send_request 最长等 60 秒才写出响应。
	e.srv = &http.Server{Handler: endpointHandler(token, e.handler), ReadHeaderTimeout: 10 * time.Second}
	e.ln, e.tok = ln, token
	e.status.State, e.status.URL = HTTPListening, "http://"+addr+"/mcp"
	go func(srv *http.Server) {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("MCP 本机 HTTP 端点停止服务: %v", err)
		}
	}(e.srv)
	log.Printf("MCP 本机 HTTP 端点监听于 %s", e.status.URL)
}

// endpointHandler 只认精确路径 /mcp 与 Authorization: Bearer，与 headless 的 /mcp 一致。
func endpointHandler(token string, next http.Handler) http.Handler {
	expect := []byte(token)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/mcp" {
			http.NotFound(w, r)
			return
		}
		auth := r.Header.Get("Authorization")
		if len(auth) < 7 || !strings.EqualFold(auth[:7], "bearer ") ||
			subtle.ConstantTimeCompare([]byte(strings.TrimSpace(auth[7:])), expect) != 1 {
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}
