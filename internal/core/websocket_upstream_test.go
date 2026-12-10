// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package core

import (
	"bufio"
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	gws "github.com/gorilla/websocket"

	httpproc "github.com/mintfog/sniffy/capture/processors/http"
)

// connectRecorder 是只支持 CONNECT 的上游代理：记下每次 CONNECT 的目标，把目标映射到 origin 后
// 双向转发。
type connectRecorder struct {
	addr   string
	origin string

	mu      sync.Mutex
	targets []string
}

func newConnectRecorder(t *testing.T, origin string) *connectRecorder {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	r := &connectRecorder{addr: ln.Addr().String(), origin: origin}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go r.serve(conn)
		}
	}()
	return r
}

func (r *connectRecorder) serve(conn net.Conn) {
	defer conn.Close()
	br := bufio.NewReader(conn)
	req, err := http.ReadRequest(br)
	if err != nil {
		return
	}
	r.mu.Lock()
	r.targets = append(r.targets, req.Host)
	r.mu.Unlock()
	if req.Method != http.MethodConnect {
		_, _ = io.WriteString(conn, "HTTP/1.1 405 Method Not Allowed\r\nContent-Length: 0\r\n\r\n")
		return
	}
	up, err := net.Dial("tcp", r.origin)
	if err != nil {
		return
	}
	defer up.Close()
	if _, err := io.WriteString(conn, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
		return
	}
	go func() {
		_, _ = io.Copy(up, br)
		_ = up.Close()
	}()
	_, _ = io.Copy(conn, up)
}

func (r *connectRecorder) seen() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.targets...)
}

func newEchoWSOrigin(t *testing.T, secure bool) *httptest.Server {
	t.Helper()
	upgrader := gws.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		for {
			mt, data, err := c.ReadMessage()
			if err != nil {
				return
			}
			if err := c.WriteMessage(mt, append([]byte("echo:"), data...)); err != nil {
				return
			}
		}
	})
	var origin *httptest.Server
	if secure {
		origin = httptest.NewTLSServer(handler)
	} else {
		origin = httptest.NewServer(handler)
	}
	t.Cleanup(origin.Close)
	return origin
}

func wsEcho(t *testing.T, dialer *gws.Dialer, target string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, resp, err := dialer.DialContext(ctx, target, nil)
	if err != nil {
		status := 0
		if resp != nil {
			status = resp.StatusCode
		}
		t.Fatalf("WebSocket 握手失败（status=%d）: %v", status, err)
	}
	defer c.Close()
	_ = c.NetConn().SetDeadline(time.Now().Add(10 * time.Second))
	if err := c.WriteMessage(gws.TextMessage, []byte("hi")); err != nil {
		t.Fatalf("发送: %v", err)
	}
	if _, data, err := c.ReadMessage(); err != nil || string(data) != "echo:hi" {
		t.Fatalf("回显 = %q, err = %v", data, err)
	}
}

// TestEngineDecryptedWebSocketUsesUpstreamProxy：解密路径上的 ws:// 与 wss:// 和其余出站一样经上游
// 代理 CONNECT 到源站；透明连接遇到本机上游时直连原始目标。
func TestEngineDecryptedWebSocketUsesUpstreamProxy(t *testing.T) {
	proxyDialer := func(engine *Engine) *gws.Dialer {
		proxyURL, _ := url.Parse("http://" + engine.Listener().GetAddress())
		return &gws.Dialer{
			Proxy:           http.ProxyURL(proxyURL),
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
		}
	}
	transparentDialer := func(engine *Engine, dst net.Addr) *gws.Dialer {
		return &gws.Dialer{NetDialContext: func(context.Context, string, string) (net.Conn, error) {
			return dialTransparent(t, engine, dst), nil
		}}
	}

	for _, tc := range []struct {
		name   string
		secure bool
	}{{"ws", false}, {"wss", true}} {
		t.Run("代理模式 "+tc.name, func(t *testing.T) {
			origin := newEchoWSOrigin(t, tc.secure)
			originAddr := origin.Listener.Addr().String()
			proxy := newConnectRecorder(t, originAddr)
			engine := newProbeEngine(t)
			if err := engine.SetTLSInsecureHosts([]string{"127.0.0.1"}); err != nil {
				t.Fatalf("SetTLSInsecureHosts: %v", err)
			}
			if err := engine.SetUpstreamProxy("http://" + proxy.addr); err != nil {
				t.Fatalf("SetUpstreamProxy: %v", err)
			}
			t.Cleanup(func() { _ = engine.SetUpstreamProxy("") })
			startProbeEngine(t, engine)

			wsEcho(t, proxyDialer(engine), tc.name+"://"+originAddr+"/chat")

			// 客户端到 Sniffy 的 wss 隧道不经上游；上游只应看到 Sniffy 为 WebSocket 建的那一条。
			if targets := proxy.seen(); len(targets) != 1 || targets[0] != originAddr {
				t.Fatalf("上游代理收到的 CONNECT 目标 = %v，期望 [%s]", targets, originAddr)
			}
		})
	}

	// 经远端上游时 CONNECT 的是请求的主机名，由代理解析，不换成原始目标。
	t.Run("透明连接经远端上游", func(t *testing.T) {
		origin := newEchoWSOrigin(t, false)
		proxy := newConnectRecorder(t, origin.Listener.Addr().String())
		t.Cleanup(httpproc.TreatUpstreamAsRemote())
		engine := newProbeEngine(t)
		if err := engine.SetUpstreamProxy("http://" + proxy.addr); err != nil {
			t.Fatalf("SetUpstreamProxy: %v", err)
		}
		t.Cleanup(func() { _ = engine.SetUpstreamProxy("") })
		startProbeEngine(t, engine)

		wsEcho(t, transparentDialer(engine, origin.Listener.Addr()), "ws://pinned.invalid/chat")

		if targets := proxy.seen(); len(targets) != 1 || targets[0] != "pinned.invalid:80" {
			t.Fatalf("上游代理收到的 CONNECT 目标 = %v，期望 [pinned.invalid:80]", targets)
		}
	})

	t.Run("透明连接遇本机上游", func(t *testing.T) {
		origin := newEchoWSOrigin(t, false)
		proxy := newConnectRecorder(t, origin.Listener.Addr().String())
		engine := newProbeEngine(t)
		if err := engine.SetUpstreamProxy("http://" + proxy.addr); err != nil {
			t.Fatalf("SetUpstreamProxy: %v", err)
		}
		t.Cleanup(func() { _ = engine.SetUpstreamProxy("") })
		startProbeEngine(t, engine)

		wsEcho(t, transparentDialer(engine, origin.Listener.Addr()), "ws://pinned.invalid/chat")

		if targets := proxy.seen(); len(targets) != 0 {
			t.Fatalf("本机上游代理收到 CONNECT %v，透明连接应直连原始目标", targets)
		}
	})
}
