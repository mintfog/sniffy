// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package app

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/mintfog/sniffy/internal/core"
	"github.com/mintfog/sniffy/internal/flow"
	"github.com/mintfog/sniffy/internal/ownports"
	"github.com/mintfog/sniffy/internal/service"
)

// ownHTTPServer 起一个登记为 Sniffy 自身端口的 HTTP 服务，返回端口与收到的请求数。
func ownHTTPServer(t *testing.T) (string, *atomic.Int32) {
	t.Helper()
	raw, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ln := ownports.Track(raw)
	hits := &atomic.Int32{}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { hits.Add(1) })}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return strconv.Itoa(ln.Addr().(*net.TCPAddr).Port), hits
}

// TestAgentRequestAvoidsOwnPorts 替 AI 助手发的请求发不到 Sniffy 自身的端口，写回环地址或解析到本机的域名都一样；
// 界面构造的请求不受限。
func TestAgentRequestAvoidsOwnPorts(t *testing.T) {
	app := newComposeApp(t)
	port, hits := ownHTTPServer(t)
	events, unsubscribe := app.Engine.Bus().Subscribe()
	t.Cleanup(unsubscribe)
	// 界面的请求不受限，先发一条确认自身端口能连上。
	id, err := app.SendRequest(flow.RequestSpec{Method: "GET", URL: "http://127.0.0.1:" + port + "/"})
	if err != nil {
		t.Fatal(err)
	}
	if dto := waitFlowSettled(t, events, id); dto.Status == "error" || hits.Load() != 1 {
		t.Fatalf("界面构造的请求: 状态 %q 错误 %q，收到 %d", dto.Status, dto.Error, hits.Load())
	}
	for _, host := range []string{"127.0.0.1", "localhost"} {
		id, err := app.SendRequest(flow.RequestSpec{Method: "GET", URL: "http://" + host + ":" + port + "/mcp", SentBy: "mcp:test"})
		if err != nil {
			t.Fatal(err)
		}
		if dto := waitFlowSettled(t, events, id); dto.Status != "error" || !strings.Contains(dto.Error, flow.ErrTextOwnPort) {
			t.Errorf("%s: 状态 %q 错误 %q", host, dto.Status, dto.Error)
		}
		raw, _ := app.Service.RawFlow(id)
		if raw.Metadata["sentBy"] != "mcp:test" || !hasTag(raw.Tags, "mcp") {
			t.Errorf("%s: 来源标记 %v %v", host, raw.Metadata, raw.Tags)
		}
	}
	if hits.Load() != 1 {
		t.Errorf("自身端口收到了 %d 个替 AI 助手发的请求", hits.Load()-1)
	}
}

// agentSend 替 AI 助手发一个 GET，等它结束后返回结果。
func agentSend(t *testing.T, app *App, events <-chan core.Event, spec flow.RequestSpec) service.HTTPSessionDTO {
	t.Helper()
	spec.SentBy = "mcp:test"
	if spec.Method == "" {
		spec.Method = "GET"
	}
	id, err := app.SendRequest(spec)
	if err != nil {
		t.Fatal(err)
	}
	return waitFlowSettled(t, events, id)
}

// TestAgentRequestCheckedAtDial 发出前的检查看到的是外部地址、拨号时域名却解析到本机时，拨号时的检查照样拦住。
func TestAgentRequestCheckedAtDial(t *testing.T) {
	app := newComposeApp(t)
	port, hits := ownHTTPServer(t)
	events, unsubscribe := app.Engine.Bus().Subscribe()
	t.Cleanup(unsubscribe)
	t.Cleanup(ownports.SwapLookup(func(context.Context, string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("203.0.113.9")}}, nil
	}))
	if dto := agentSend(t, app, events, flow.RequestSpec{URL: "http://localhost:" + port + "/mcp"}); dto.Status != "error" || !strings.Contains(dto.Error, flow.ErrTextOwnPort) {
		t.Errorf("状态 %q 错误 %q", dto.Status, dto.Error)
	}
	if hits.Load() != 0 {
		t.Errorf("自身端口收到了 %d 个请求", hits.Load())
	}
}

// TestAgentRequestRefusesOwnToken 替 AI 助手发的请求在头部、查询串或正文里带着 Sniffy 自己的 token 时不发，
// 发往哪里都一样；界面构造的请求不受限。
func TestAgentRequestRefusesOwnToken(t *testing.T) {
	const token = "own-token-5f2c9a"
	t.Setenv(apiTokenEnv, token)
	app := newComposeApp(t)
	hits := &atomic.Int32{}
	upstream := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	t.Cleanup(upstream.Close)
	events, unsubscribe := app.Engine.Bus().Subscribe()
	t.Cleanup(unsubscribe)
	for _, spec := range []flow.RequestSpec{
		{URL: upstream.URL + "/", Headers: [][2]string{{"Authorization", "Bearer " + token}}},
		{URL: upstream.URL + "/?t=own-token%2D5f2c9a"},
		{Method: "POST", URL: upstream.URL + "/", Body: `{"token":"` + token + `"}`},
	} {
		if dto := agentSend(t, app, events, spec); dto.Status != "error" || !strings.Contains(dto.Error, flow.ErrTextOwnToken) {
			t.Errorf("%+v: 状态 %q 错误 %q", spec, dto.Status, dto.Error)
		}
	}
	if hits.Load() != 0 {
		t.Errorf("上游收到了 %d 个带 token 的请求", hits.Load())
	}
	id, err := app.SendRequest(flow.RequestSpec{Method: "GET", URL: upstream.URL + "/", Headers: [][2]string{{"Authorization", "Bearer " + token}}})
	if err != nil {
		t.Fatal(err)
	}
	if dto := waitFlowSettled(t, events, id); dto.Status == "error" || hits.Load() != 1 {
		t.Errorf("界面构造的请求: 状态 %q 错误 %q", dto.Status, dto.Error)
	}
}
