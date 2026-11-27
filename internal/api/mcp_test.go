// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mintfog/sniffy/internal/core"
	"github.com/mintfog/sniffy/internal/mcp"
	"github.com/mintfog/sniffy/internal/service"
)

const mcpTestToken = "mcp-test-token"

// newMCPAPI 起一个挂了 /mcp 的管理 API，鉴权与线上一致。
func newMCPAPI(t *testing.T) *httptest.Server {
	ts, _ := newMCPAPIServer(t)
	return ts
}

func newMCPAPIServer(t *testing.T) (*httptest.Server, *Server) {
	t.Helper()
	svc := service.New(nil, core.NewEventBus(), t.TempDir(), t.TempDir())
	s := New(svc, nil, nil, nil, "127.0.0.1:0", mcpTestToken)
	s.SetMCPHandler(mcp.New(mcp.Options{Service: svc, Version: "1.0.0", CAFile: func() (string, error) { return "/cache/public/sniffy-ca.pem", nil }}).HTTPHandler())
	mux := http.NewServeMux()
	s.routes(mux)
	ts := httptest.NewServer(s.authMiddleware(mux))
	t.Cleanup(ts.Close)
	return ts, s
}

// bearer 给每个请求加上 token。
type bearer struct{ token string }

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return http.DefaultTransport.RoundTrip(r)
}

// TestMCPEndpointWithToken 带 token 的客户端经 /mcp 连上并调用工具。
func TestMCPEndpointWithToken(t *testing.T) {
	ts := newMCPAPI(t)
	c := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "0"}, nil)
	cs, err := c.Connect(context.Background(), &sdk.StreamableClientTransport{
		Endpoint:             ts.URL + "/mcp",
		HTTPClient:           &http.Client{Transport: bearer{mcpTestToken}},
		DisableStandaloneSSE: true,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	res, err := cs.CallTool(context.Background(), &sdk.CallToolParams{Name: "get_status"})
	if err != nil || res.IsError {
		t.Fatalf("get_status: %v %+v", err, res)
	}
}

// TestMCPEndpointAuth /mcp 只认 Authorization: Bearer，路径须精确匹配。
func TestMCPEndpointAuth(t *testing.T) {
	ts := newMCPAPI(t)
	body := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"t","version":"0"}}}`
	cases := []struct {
		name, path, auth string
		want             int
	}{
		{"带 token", "/mcp", "Bearer " + mcpTestToken, http.StatusOK},
		{"没有 token", "/mcp", "", http.StatusUnauthorized},
		{"token 不对", "/mcp", "Bearer wrong", http.StatusUnauthorized},
		{"查询参数里的 token", "/mcp?token=" + mcpTestToken, "", http.StatusUnauthorized},
		{"多余的路径段", "/mcp/extra", "Bearer " + mcpTestToken, http.StatusNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req, _ := http.NewRequest(http.MethodPost, ts.URL+tc.path, strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Accept", "application/json, text/event-stream")
			if tc.auth != "" {
				req.Header.Set("Authorization", tc.auth)
			}
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			res.Body.Close()
			if res.StatusCode != tc.want {
				t.Errorf("返回 %d，应为 %d", res.StatusCode, tc.want)
			}
		})
	}
}

// TestMCPEndpointOnlyWhenEnabled 没开 MCP 时 /mcp 返回 404。
func TestMCPEndpointOnlyWhenEnabled(t *testing.T) {
	_, mux := newTestServer(t)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, testHost+"/mcp", strings.NewReader("{}")))
	if rec.Code != http.StatusNotFound {
		t.Errorf("没开 MCP 时 /mcp 返回 %d", rec.Code)
	}
}

// TestMCPEndpointUnmounted：MCP 关闭后 /mcp 返回 404，重新挂上后照常可用。
func TestMCPEndpointUnmounted(t *testing.T) {
	ts, s := newMCPAPIServer(t)
	handler := s.mcp.Load()
	post := func() int {
		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		resp, err := (&http.Client{Transport: bearer{mcpTestToken}}).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	s.SetMCPHandler(nil)
	if code := post(); code != http.StatusNotFound {
		t.Fatalf("取下后 /mcp 返回 %d", code)
	}
	s.SetMCPHandler(*handler)
	if code := post(); code == http.StatusNotFound {
		t.Fatalf("重新挂上后 /mcp 返回 %d", code)
	}
}
