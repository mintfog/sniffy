// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package mcp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

const initializeBody = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"t","version":"0"}}}`

func newHTTPServer(t *testing.T) *httptest.Server {
	t.Helper()
	svc := newTestService(t)
	addFlow(svc, "s1", "https://api.example.com/users")
	ts := httptest.NewServer(newServer(t, svc, Access{}).HTTPHandler())
	t.Cleanup(ts.Close)
	return ts
}

// TestHTTPBothEras 无状态的 Streamable HTTP 上两代协议都能列出并调用工具。
func TestHTTPBothEras(t *testing.T) {
	ts := newHTTPServer(t)
	for _, era := range eras {
		t.Run(era.name, func(t *testing.T) {
			c := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "0"}, nil)
			cs, err := c.Connect(context.Background(), &sdk.StreamableClientTransport{Endpoint: ts.URL, DisableStandaloneSSE: true},
				&sdk.ClientSessionOptions{ProtocolVersion: era.version})
			if err != nil {
				t.Fatal(err)
			}
			defer cs.Close()
			if got := cs.InitializeResult().ProtocolVersion; got != era.name {
				t.Errorf("协商出 %s", got)
			}
			if !strings.Contains(mustCall(t, cs, "search_sessions", nil), "api.example.com/users") {
				t.Error("search_sessions 没有列出会话")
			}
		})
	}
}

func postMCP(t *testing.T, ts *httptest.Server, body string, header http.Header) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, ts.URL, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	for k, v := range header {
		req.Header[k] = v
	}
	if host := header.Get("Host"); host != "" {
		req.Host = host
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = res.Body.Close() })
	return res
}

// TestHTTPRejects 经回环到达却带外部 Host 的请求（DNS rebinding）、浏览器发起的跨源请求与超限的请求体都被拒绝。
func TestHTTPRejects(t *testing.T) {
	ts := newHTTPServer(t)
	if res := postMCP(t, ts, initializeBody, nil); res.StatusCode != http.StatusOK {
		t.Fatalf("正常的 initialize 返回 %d", res.StatusCode)
	}
	cases := []struct {
		name   string
		body   string
		header http.Header
		want   int
	}{
		{"外部 Host", initializeBody, http.Header{"Host": {"evil.example"}}, http.StatusForbidden},
		{"跨源", initializeBody, http.Header{"Sec-Fetch-Site": {"cross-site"}}, http.StatusForbidden},
		{"跨源 Origin", initializeBody, http.Header{"Origin": {"https://evil.example"}}, http.StatusForbidden},
		{"请求体超限", `{"jsonrpc":"2.0","id":1,"method":"ping","params":{"x":"` + strings.Repeat("a", 4<<20) + `"}}`, nil, http.StatusRequestEntityTooLarge},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if res := postMCP(t, ts, tc.body, tc.header); res.StatusCode != tc.want {
				t.Errorf("返回 %d，应为 %d", res.StatusCode, tc.want)
			}
		})
	}
}
