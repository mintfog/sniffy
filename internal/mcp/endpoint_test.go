// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package mcp

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mintfog/sniffy/internal/service"
)

// freePorts 返回 n 个此刻空闲且互不相同的回环端口。
func freePorts(t *testing.T, n int) []int {
	t.Helper()
	ports := make([]int, n)
	for i := range ports {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
		ports[i] = ln.Addr().(*net.TCPAddr).Port
	}
	return ports
}

func freePort(t *testing.T) int { return freePorts(t, 1)[0] }

// newEndpoint 构造 token 固定为 tok 的端点，changes 数 onChange 的调用次数。
func newEndpoint(t *testing.T, tok string) (*HTTPEndpoint, *atomic.Int32) {
	t.Helper()
	e := NewHTTPEndpoint(func() (string, error) { return tok, nil })
	var changes atomic.Int32
	e.onChange = func() { changes.Add(1) }
	t.Cleanup(func() { e.mount(nil) })
	return e, &changes
}

var okHandler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })

func get(t *testing.T, url, auth string) int {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, url, nil)
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized && resp.Header.Get("WWW-Authenticate") != "Bearer" {
		t.Fatalf("401 应带 WWW-Authenticate: Bearer")
	}
	return resp.StatusCode
}

func refused(port int) bool {
	c, err := net.Dial("tcp", net.JoinHostPort(endpointHost, strconv.Itoa(port)))
	if err == nil {
		c.Close()
	}
	return err != nil
}

// TestEndpointNeedsSwitchAndMount：设置的开关与 MCP 总开关都开着才监听，只认精确路径与正确的 token。
func TestEndpointNeedsSwitchAndMount(t *testing.T) {
	port := freePort(t)
	e, _ := newEndpoint(t, "secret")
	e.Configure(true, port)
	if st := e.Status(); st.State != HTTPOff || !st.Enabled || !refused(port) {
		t.Fatalf("MCP 总开关关着时不应监听: %+v", st)
	}
	e.mount(okHandler)
	st := e.Status()
	want := "http://127.0.0.1:" + strconv.Itoa(port) + "/mcp"
	if st.State != HTTPListening || st.URL != want || e.Token() != "secret" {
		t.Fatalf("应在 %s 监听: %+v token %q", want, st, e.Token())
	}
	if addr := e.ln.Addr().(*net.TCPAddr); !addr.IP.IsLoopback() {
		t.Fatalf("应只监听回环地址: %v", addr)
	}
	// 经本机其他网卡的地址连不上。
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		ip, ok := a.(*net.IPNet)
		if !ok || ip.IP.IsLoopback() || ip.IP.To4() == nil {
			continue
		}
		if c, err := net.DialTimeout("tcp", net.JoinHostPort(ip.IP.String(), strconv.Itoa(port)), time.Second); err == nil {
			c.Close()
			t.Fatalf("经 %s 不应连得上", ip.IP)
		}
	}
	base := "http://127.0.0.1:" + strconv.Itoa(port)
	for _, c := range []struct {
		path, auth string
		code       int
	}{
		{"/mcp", "Bearer secret", http.StatusNoContent},
		{"/mcp", "bearer secret", http.StatusNoContent},
		{"/mcp", "", http.StatusUnauthorized},
		{"/mcp", "Bearer wrong", http.StatusUnauthorized},
		{"/mcp", "Basic secret", http.StatusUnauthorized},
		{"/mcp/", "Bearer secret", http.StatusNotFound},
		{"/", "Bearer secret", http.StatusNotFound},
	} {
		if got := get(t, base+c.path, c.auth); got != c.code {
			t.Errorf("%s %q: 状态码 %d，应为 %d", c.path, c.auth, got, c.code)
		}
	}
	e.mount(nil)
	if st := e.Status(); st.State != HTTPOff || !refused(port) || e.Token() != "" {
		t.Fatalf("MCP 关闭后应停止监听: %+v", st)
	}
	e.mount(okHandler)
	e.Configure(false, port)
	if st := e.Status(); st.State != HTTPOff || st.Enabled || !refused(port) {
		t.Fatalf("关掉开关后应停止监听: %+v", st)
	}
}

// TestEndpointReconfigure：换端口时关旧的、绑新的；设置没变或重新挂上时不重建，token 不变。
func TestEndpointReconfigure(t *testing.T) {
	ports := freePorts(t, 2)
	first, second := ports[0], ports[1]
	tok := "one"
	e := NewHTTPEndpoint(func() (string, error) { return tok, nil })
	var changes atomic.Int32
	e.onChange = func() { changes.Add(1) }
	t.Cleanup(func() { e.mount(nil) })
	e.mount(okHandler)
	e.Configure(true, first)
	e.Configure(true, second)
	if !refused(first) || refused(second) || e.Status().Port != second {
		t.Fatalf("换端口后应只在新端口监听: %+v", e.Status())
	}
	n := changes.Load()
	tok = "two"
	e.Configure(true, second)
	e.mount(okHandler)
	if changes.Load() != n || e.Token() != "one" {
		t.Fatalf("设置没变时不应重建: 通知 %d→%d，token %q", n, changes.Load(), e.Token())
	}
	e.Configure(true, 0)
	if e.Status().Port != service.DefaultMCPHTTPPort && e.Status().State == HTTPListening {
		t.Fatalf("端口为 0 时应取默认端口: %+v", e.Status())
	}
}

// TestEndpointListenFailures：端口被占用与读不到 token 时报失败与分类，不影响以后重试。
func TestEndpointListenFailures(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := busy.Addr().(*net.TCPAddr).Port
	e, _ := newEndpoint(t, "secret")
	e.mount(okHandler)
	e.Configure(true, port)
	if st := e.Status(); st.State != HTTPFailed || st.ErrorCode != service.ProxyErrorAddressInUse || st.Error == "" || e.Token() != "" {
		t.Fatalf("端口被占用时应报 address_in_use: %+v", st)
	}
	busy.Close()
	e.Configure(false, port)
	e.Configure(true, port)
	if st := e.Status(); st.State != HTTPListening {
		t.Fatalf("端口空出来后重新打开应能监听: %+v", st)
	}

	for name, token := range map[string]func() (string, error){
		"出错": func() (string, error) { return "", errors.New("磁盘坏了") },
		"为空": func() (string, error) { return "", nil },
	} {
		e := NewHTTPEndpoint(token)
		e.mount(okHandler)
		e.Configure(true, freePort(t))
		st := e.Status()
		if st.State != HTTPFailed || st.ErrorCode != service.ProxyErrorListenFailed || !strings.Contains(st.Error, "token") {
			t.Fatalf("token %s时应报失败: %+v", name, st)
		}
	}
}

// TestHostHTTPEndpoint：桌面版的 Host 把 /mcp 挂在本机端点上，客户端带 token 能调用工具，
// 总开关关掉后端点随之停止。
func TestHostHTTPEndpoint(t *testing.T) {
	port := freePort(t)
	ep := NewHTTPEndpoint(func() (string, error) { return "secret", nil })
	h := NewHost(newServer(t, newTestService(t), Access{}), HostOptions{HTTP: ep})
	t.Cleanup(func() { h.SetEnabled(false) })
	h.SetHTTP(true, port)
	h.SetEnabled(true)
	st := h.Status()
	if st.HTTP == nil || st.HTTP.State != HTTPListening {
		t.Fatalf("端点应在监听: %+v", st.HTTP)
	}
	c := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "0"}, nil)
	cs, err := c.Connect(context.Background(), &sdk.StreamableClientTransport{
		Endpoint:             st.HTTP.URL,
		HTTPClient:           &http.Client{Transport: bearerTransport("secret")},
		DisableStandaloneSSE: true,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	if text := mustCall(t, cs, "get_status", nil); text == "" {
		t.Fatal("get_status 没有输出")
	}
	h.SetEnabled(false)
	if st := h.Status(); st.HTTP.State != HTTPOff || !refused(port) {
		t.Fatalf("总开关关掉后端点应停止: %+v", st.HTTP)
	}
}

type bearerTransport string

func (b bearerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+string(b))
	return http.DefaultTransport.RoundTrip(r)
}
