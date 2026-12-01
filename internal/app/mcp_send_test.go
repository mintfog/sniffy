// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package app

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mintfog/sniffy/internal/flow"
	"github.com/mintfog/sniffy/internal/mcp"
	"github.com/mintfog/sniffy/internal/ownports"
)

const sendSecret = "Bearer e2e-send-secret-77"

// sendHarness 是一个真实的 App、经 NewMCP 接上的 MCP 客户端，以及记录请求的上游。
type sendHarness struct {
	app      *App
	cs       *sdk.ClientSession
	upstream *httptest.Server
	got      chan upstreamRequest
}

func newSendHarness(t *testing.T, handler http.HandlerFunc) *sendHarness {
	t.Helper()
	h := &sendHarness{app: newComposeApp(t), got: make(chan upstreamRequest, 8)}
	h.upstream = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		h.got <- upstreamRequest{method: r.Method, host: r.Host, path: r.URL.Path, query: r.URL.RawQuery, body: string(body), header: r.Header.Clone()}
		if handler != nil {
			handler(w, r)
			return
		}
		w.Header().Set("Set-Cookie", "sid=e2e-send-secret-77")
		_, _ = io.WriteString(w, "ok")
	}))
	t.Cleanup(h.upstream.Close)
	h.cs = connectMCP(t, h.app.NewMCP(mcp.Access{Modify: true, Network: true}), nil)
	return h
}

func connectMCP(t *testing.T, srv *mcp.Server, opts *sdk.ClientOptions) *sdk.ClientSession {
	t.Helper()
	st, ct := sdk.NewInMemoryTransports()
	ss, err := srv.SDK().Connect(context.Background(), st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	cs, err := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "0"}, opts).Connect(context.Background(), ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func callTool(t *testing.T, cs *sdk.ClientSession, name string, args map[string]any) (string, bool) {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &sdk.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*sdk.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String(), res.IsError
}

func (h *sendHarness) received(t *testing.T) upstreamRequest {
	t.Helper()
	select {
	case r := <-h.got:
		return r
	case <-time.After(5 * time.Second):
		t.Fatal("上游没有收到请求")
		return upstreamRequest{}
	}
}

// capture 记下一条发往上游、带凭据的会话，像代理抓到的那样。
func (h *sendHarness) capture(id string) {
	host := strings.TrimPrefix(h.upstream.URL, "http://")
	f := flow.New(flow.ProtoHTTP)
	f.ID = id
	f.Request = &flow.Request{
		Method: http.MethodPost, URL: h.upstream.URL + "/v1/me?sig=a%2Fb&page=1", Host: host, Proto: "HTTP/1.1",
		Header:     map[string][]string{"Authorization": {sendSecret}, "Proxy-Authorization": {"Basic cHJveHk6cGFzcw=="}, "Content-Type": {"application/json"}},
		RawHeaders: [][2]string{{"Host", host}, {"Authorization", sendSecret}, {"Proxy-Authorization", "Basic cHJveHk6cGFzcw=="}, {"Content-Type", "application/json"}},
		Body:       []byte(`{"user":"kia"}`),
	}
	f.Response = &flow.Response{Status: http.StatusOK, Header: map[string][]string{}}
	f.State = flow.StateCompleted
	h.app.Service.ImportFlowCompleted(f)
}

// TestSendRequestUsesStoredCredentials 以会话为蓝本重发时凭据从存储里取，上游收到原文，
// 模型看到的结果与审计里都是脱敏后的；给 Sniffy 本地代理的认证头不发给上游。
func TestSendRequestUsesStoredCredentials(t *testing.T) {
	h := newSendHarness(t, nil)
	h.capture("login")
	accept := &sdk.ClientOptions{ElicitationHandler: func(context.Context, *sdk.ElicitRequest) (*sdk.ElicitResult, error) {
		return &sdk.ElicitResult{Action: "accept"}, nil
	}}
	cs := connectMCP(t, h.app.NewMCP(mcp.Access{Network: true}), accept)
	text, isErr := callTool(t, cs, "send_request", map[string]any{"fromSession": "login", "setQuery": map[string]any{"page": "2"}})
	if isErr {
		t.Fatalf("send_request: %s", text)
	}
	got := h.received(t)
	if got.method != http.MethodPost || got.header.Get("Authorization") != sendSecret || got.header.Get("Proxy-Authorization") != "" ||
		got.query != "sig=a%2Fb&page=2" || got.body != `{"user":"kia"}` {
		t.Errorf("上游收到 %+v", got)
	}
	if strings.Contains(text, "e2e-send-secret-77") || !strings.Contains(text, "Authorization: Bearer [REDACTED") || !strings.Contains(text, "→ 200 OK") {
		t.Errorf("输出:\n%s", text)
	}
	id := strings.TrimSuffix(strings.Fields(strings.SplitN(text, "Sent as session ", 2)[1])[0], ".")
	if raw, ok := h.app.Service.RawFlow(id); !ok || raw.Metadata["resentFrom"] != "login" || raw.Metadata["sentBy"] != "mcp:test" {
		t.Errorf("新会话 %s 的来源 %+v", id, raw)
	}
}

// listenAllOwn 在所有网卡上起一个登记为 Sniffy 自身端口的服务，返回端口与收到的请求数。
func listenAllOwn(t *testing.T) (string, *atomic.Int32) {
	t.Helper()
	raw, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	ln := ownports.Track(raw)
	hits := &atomic.Int32{}
	srv := &http.Server{Handler: http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) })}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return strconv.Itoa(ln.Addr().(*net.TCPAddr).Port), hits
}

// interfaceIP 是本机一块网卡上的非回环 IPv4 地址，没有时返回空串。
func interfaceIP() string {
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && !n.IP.IsLoopback() && n.IP.To4() != nil {
			return n.IP.String()
		}
	}
	return ""
}

// TestSendRequestAvoidsOwnPorts 回环地址、解析到本机的域名与本机网卡地址上的自身端口都在拨号前被拒，
// 本机其它端口照常能发。
func TestSendRequestAvoidsOwnPorts(t *testing.T) {
	h := newSendHarness(t, nil)
	port, hits := listenAllOwn(t)
	hosts := []string{"127.0.0.1", "localhost", "[::1]"}
	if ip := interfaceIP(); ip != "" {
		hosts = append(hosts, ip)
	} else {
		t.Log("没有非回环的网卡地址，跳过网卡地址一项")
	}
	for _, host := range hosts {
		text, isErr := callTool(t, h.cs, "send_request", map[string]any{"url": fmt.Sprintf("http://%s:%s/mcp", host, port)})
		if isErr || !strings.Contains(text, "refused to connect to one of Sniffy's own listening ports") {
			t.Errorf("%s: %s", host, text)
		}
	}
	if hits.Load() != 0 {
		t.Errorf("自身端口收到了 %d 个请求", hits.Load())
	}
	if text, _ := callTool(t, h.cs, "send_request", map[string]any{"url": h.upstream.URL + "/local"}); !strings.Contains(text, "→ 200 OK") {
		t.Errorf("本机其它端口: %s", text)
	}
	h.received(t)
}

// TestSendRequestReturnsAtBreakpoint 请求被用户设的断点暂停时立刻返回暂停的 flow，不等到超时；get_status 报出暂停中的请求，
// 用户在 Sniffy 里放行后上游照常收到。
func TestSendRequestReturnsAtBreakpoint(t *testing.T) {
	h := newSendHarness(t, nil)
	bp := h.app.Pipeline.Breakpoints()
	bp.AddRule(h.upstream.URL+"/held", true, false)
	start := time.Now()
	text, isErr := callTool(t, h.cs, "send_request", map[string]any{"url": h.upstream.URL + "/held", "timeoutSeconds": 30})
	if isErr || !strings.Contains(text, "a breakpoint in Sniffy paused it before its request was sent") ||
		!strings.Contains(text, "continue or abort it in Sniffy") || time.Since(start) > 10*time.Second {
		t.Fatalf("用时 %s: %s", time.Since(start), text)
	}
	if status, _ := callTool(t, h.cs, "get_status", nil); !strings.Contains(status, "breakpoints: 1 enabled breakpoint rule, 1 request paused now") {
		t.Errorf("get_status:\n%s", status)
	}
	id := strings.TrimSuffix(strings.Fields(strings.SplitN(text, "Sent as session ", 2)[1])[0], ";")
	if err := bp.Resume(id, nil); err != nil {
		t.Fatalf("放行 %s: %v", id, err)
	}
	if got := h.received(t); got.path != "/held" {
		t.Errorf("上游收到 %+v", got)
	}
}

// TestSendRequestTimesOut 超时后说明请求还在等，不把它当失败。
func TestSendRequestTimesOut(t *testing.T) {
	release := make(chan struct{})
	h := newSendHarness(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	})
	defer close(release)
	text, isErr := callTool(t, h.cs, "send_request", map[string]any{"url": h.upstream.URL + "/slow", "timeoutSeconds": 1})
	if isErr || !strings.Contains(text, "No response within 1s; it is still waiting") {
		t.Errorf("输出:\n%s", text)
	}
}

// TestSendRequestSummarizesSSE 事件流结束后给出收到的消息。
func TestSendRequestSummarizesSSE(t *testing.T) {
	h := newSendHarness(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, data := range []string{"first", "second"} {
			_, _ = fmt.Fprintf(w, "data: %s\n\n", data)
			w.(http.Flusher).Flush()
		}
	})
	text, isErr := callTool(t, h.cs, "send_request", map[string]any{"url": h.upstream.URL + "/events"})
	if isErr || !strings.Contains(text, "stream") || !strings.Contains(text, "first") || !strings.Contains(text, "second") || strings.Contains(text, "still open") {
		t.Errorf("输出:\n%s", text)
	}
}

// TestSendRequestClosesOpenStream 超时后还开着的事件流由 Sniffy 关掉，结果里有已收到的消息，构造器的名额随之释放。
func TestSendRequestClosesOpenStream(t *testing.T) {
	release := make(chan struct{})
	h := newSendHarness(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: first\n\n")
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
		case <-release:
		}
	})
	t.Cleanup(func() { close(release) })
	text, isErr := callTool(t, h.cs, "send_request", map[string]any{"url": h.upstream.URL + "/events", "timeoutSeconds": 1})
	if isErr || !strings.Contains(text, "so Sniffy closed it") || !strings.Contains(text, "first") {
		t.Fatalf("输出:\n%s", text)
	}
	id := strings.TrimSuffix(strings.Fields(strings.SplitN(text, "Sent as session ", 2)[1])[0], ".")
	deadline := time.Now().Add(5 * time.Second)
	for {
		h.app.outStreams.mu.Lock()
		_, held := h.app.outStreams.streams[id]
		h.app.outStreams.mu.Unlock()
		raw, _ := h.app.Service.RawFlow(id)
		if !held && raw != nil && raw.State == flow.StateCompleted {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("事件流没有关掉：占着名额 %v，状态 %v", held, raw.State)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
