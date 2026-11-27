// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package app

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mintfog/sniffy/internal/flow"
	"github.com/mintfog/sniffy/internal/mcp"
	"github.com/mintfog/sniffy/internal/rules"
)

// upstreamRequest 是上游收到的请求。
type upstreamRequest struct {
	method, host, path, query, body string
	header                          http.Header
}

// ruleHarness 是一个规则引擎接进管道的 App、一个有修改权限的 MCP 客户端与两个记录请求的上游。
type ruleHarness struct {
	app      *App
	cs       *sdk.ClientSession
	upstream *httptest.Server
	other    *httptest.Server
	got      chan upstreamRequest
}

func newRuleHarness(t *testing.T) *ruleHarness {
	t.Helper()
	h := &ruleHarness{app: newComposeApp(t), got: make(chan upstreamRequest, 4)}
	h.app.Pipeline.RegisterCore(rules.New(h.app.Service.Rules))
	record := func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		h.got <- upstreamRequest{method: r.Method, host: r.Host, path: r.URL.Path, query: r.URL.RawQuery, body: string(body), header: r.Header.Clone()}
		if r.URL.Path == "/missing" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Server", "nginx")
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, "env=prod")
	}
	h.upstream = httptest.NewServer(http.HandlerFunc(record))
	h.other = httptest.NewServer(http.HandlerFunc(record))
	t.Cleanup(h.upstream.Close)
	t.Cleanup(h.other.Close)

	srv := mcp.New(mcp.Options{Service: h.app.Service, Access: mcp.Access{Modify: true}})
	st, ct := sdk.NewInMemoryTransports()
	ss, err := srv.SDK().Connect(context.Background(), st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	cs, err := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "0"}, nil).Connect(context.Background(), ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	h.cs = cs
	return h
}

func (h *ruleHarness) createRule(t *testing.T, cond, action map[string]any) {
	t.Helper()
	res, err := h.cs.CallTool(context.Background(), &sdk.CallToolParams{Name: "create_rule", Arguments: map[string]any{
		"name": "e2e", "conditions": []any{cond}, "actions": []any{action},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("create_rule: %v", res.Content[0].(*sdk.TextContent).Text)
	}
}

// send 经管道发一个请求，返回录下的会话与上游收到的请求（没到上游时为 nil）。
func (h *ruleHarness) send(t *testing.T, spec flow.RequestSpec) (*flow.Flow, *upstreamRequest) {
	t.Helper()
	events, unsubscribe := h.app.Engine.Bus().Subscribe()
	defer unsubscribe()
	spec.ViaPipeline = true
	id, err := h.app.SendRequest(spec)
	if err != nil {
		t.Fatal(err)
	}
	waitFlowSettled(t, events, id)
	f, ok := h.app.Service.RawFlow(id)
	if !ok {
		t.Fatal("会话未记录")
	}
	select {
	case got := <-h.got:
		return f, &got
	default:
		return f, nil
	}
}

func (h *ruleHarness) itemsRequest() flow.RequestSpec {
	return flow.RequestSpec{Method: "GET", URL: h.upstream.URL + "/v1/items?q=1", Body: "aaa", Headers: [][2]string{
		{"Authorization", "Bearer t"}, {"User-Agent", "curl/8"}, {"Content-Type", "application/json"}, {"X-Old", "x"},
	}}
}

func status(f *flow.Flow) int {
	if f.Response == nil {
		return 0
	}
	return f.Response.Status
}

// TestRuleActionsEndToEnd 每种动作经 create_rule 写入，构造器经管道发请求，上游收到的请求与客户端收到的响应照参数改变。
func TestRuleActionsEndToEnd(t *testing.T) {
	cases := []struct {
		name   string
		action map[string]any
		check  func(t *testing.T, h *ruleHarness, f *flow.Flow, up *upstreamRequest)
	}{
		{"block", map[string]any{"type": "block", "statusCode": 451, "message": "nope"}, func(t *testing.T, _ *ruleHarness, f *flow.Flow, up *upstreamRequest) {
			// 构造器的请求被阻断时没有响应，阻断原因记在会话里。
			if up != nil || f.State != flow.StateBlocked || !strings.Contains(f.Error, "nope") {
				t.Errorf("上游 %v，状态 %s，原因 %q", up, f.State, f.Error)
			}
		}},
		{"auto_respond", map[string]any{"type": "auto_respond", "statusCode": 201, "body": `{"ok":true}`, "headers": map[string]any{"x-a": "1"}}, func(t *testing.T, _ *ruleHarness, f *flow.Flow, up *upstreamRequest) {
			if up != nil || status(f) != 201 || string(f.Response.Body) != `{"ok":true}` || f.Response.Header["X-A"][0] != "1" ||
				f.Response.Header["Content-Type"][0] != "application/json" {
				t.Errorf("上游 %v，响应 %+v", up, f.Response)
			}
		}},
		{"redirect", nil, func(t *testing.T, h *ruleHarness, _ *flow.Flow, up *upstreamRequest) {
			if up == nil || up.host != strings.TrimPrefix(h.other.URL, "http://") || up.path != "/v1/items" || up.query != "q=1" {
				t.Errorf("上游 %+v", up)
			}
		}},
		{"modify_url", map[string]any{"type": "modify_url", "pattern": "/v1/", "replacement": "/v2/"}, func(t *testing.T, _ *ruleHarness, _ *flow.Flow, up *upstreamRequest) {
			if up == nil || up.path != "/v2/items" {
				t.Errorf("上游 %+v", up)
			}
		}},
		{"modify_method", map[string]any{"type": "modify_method", "method": "POST"}, func(t *testing.T, _ *ruleHarness, _ *flow.Flow, up *upstreamRequest) {
			if up == nil || up.method != "POST" {
				t.Errorf("上游 %+v", up)
			}
		}},
		{"modify_headers", map[string]any{"type": "modify_headers", "set": map[string]any{"x-new": "2", "Host": "staging.test"}, "remove": []any{"x-old"}}, func(t *testing.T, _ *ruleHarness, _ *flow.Flow, up *upstreamRequest) {
			if up == nil || up.header.Get("X-New") != "2" || up.header.Get("X-Old") != "" || up.host != "staging.test" {
				t.Errorf("上游 %+v", up)
			}
		}},
		{"modify_body", map[string]any{"type": "modify_body", "pattern": "a", "replacement": "b"}, func(t *testing.T, _ *ruleHarness, _ *flow.Flow, up *upstreamRequest) {
			if up == nil || up.body != "bbb" {
				t.Errorf("上游 %+v", up)
			}
		}},
		{"replace_body", map[string]any{"type": "replace_body", "body": "new", "contentType": "text/plain"}, func(t *testing.T, _ *ruleHarness, _ *flow.Flow, up *upstreamRequest) {
			if up == nil || up.body != "new" || up.header.Get("Content-Type") != "text/plain" {
				t.Errorf("上游 %+v", up)
			}
		}},
		{"delay", map[string]any{"type": "delay", "milliseconds": 300}, nil},
		{"modify_status", map[string]any{"type": "modify_status", "statusCode": 503}, func(t *testing.T, _ *ruleHarness, f *flow.Flow, up *upstreamRequest) {
			if up == nil || status(f) != 503 {
				t.Errorf("上游 %v，状态 %d", up, status(f))
			}
		}},
		{"modify_response_headers", map[string]any{"type": "modify_response_headers", "set": map[string]any{"x-c": "3"}, "remove": []any{"server"}}, func(t *testing.T, _ *ruleHarness, f *flow.Flow, _ *upstreamRequest) {
			if f.Response.Header["X-C"][0] != "3" || f.Response.Header["Server"] != nil {
				t.Errorf("响应头 %v", f.Response.Header)
			}
		}},
		{"modify_response_body", map[string]any{"type": "modify_response_body", "pattern": "prod", "replacement": "dev"}, func(t *testing.T, _ *ruleHarness, f *flow.Flow, _ *upstreamRequest) {
			if string(f.Response.Body) != "env=dev" {
				t.Errorf("响应体 %q", f.Response.Body)
			}
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newRuleHarness(t)
			action := c.action
			if c.name == "redirect" {
				action = map[string]any{"type": "redirect", "url": h.other.URL}
			}
			h.createRule(t, map[string]any{"type": "url_path", "operator": "starts_with", "value": "/v1"}, action)
			start := time.Now()
			f, up := h.send(t, h.itemsRequest())
			if c.name == "delay" {
				if elapsed := time.Since(start); elapsed < 300*time.Millisecond || up == nil {
					t.Errorf("耗时 %v，上游 %v", elapsed, up)
				}
				return
			}
			c.check(t, h, f, up)
		})
	}
}

// TestRuleConditionsEndToEnd 每种条件类型经 create_rule 写入后，管道里的请求按条件命中或不命中。
// hit 是带认证头的 GET /v1/items?q=1，上游答 200 并带 Server 头；miss 是 POST /missing，上游答 404。
func TestRuleConditionsEndToEnd(t *testing.T) {
	cases := []struct {
		cond      map[string]any
		hit, miss bool
	}{
		{map[string]any{"type": "url", "operator": "contains", "value": "items?q"}, true, false},
		{map[string]any{"type": "url_host", "operator": "starts_with", "value": "127.0.0."}, true, true},
		{map[string]any{"type": "url_host", "operator": "equals", "value": "example.com"}, false, false},
		{map[string]any{"type": "url_path", "operator": "starts_with", "value": "/v1"}, true, false},
		{map[string]any{"type": "url_query", "operator": "contains", "value": "q=1"}, true, false},
		{map[string]any{"type": "method", "operator": "in_list", "value": "PATCH,GET"}, true, false},
		{map[string]any{"type": "scheme", "operator": "equals", "value": "http"}, true, true},
		{map[string]any{"type": "scheme", "operator": "equals", "value": "https"}, false, false},
		{map[string]any{"type": "request_header", "headerName": "authorization", "operator": "regex", "value": "^Bearer "}, true, false},
		{map[string]any{"type": "user_agent", "operator": "contains", "value": "curl"}, true, false},
		{map[string]any{"type": "content_type", "operator": "contains", "value": "json"}, true, false},
		{map[string]any{"type": "response_status", "operator": "between", "value": "200", "value2": "299"}, true, false},
		{map[string]any{"type": "response_header", "headerName": "server", "operator": "exists"}, true, false},
	}
	for _, c := range cases {
		h := newRuleHarness(t)
		h.createRule(t, c.cond, map[string]any{"type": "modify_status", "statusCode": 299})
		hit, _ := h.send(t, h.itemsRequest())
		miss, _ := h.send(t, flow.RequestSpec{Method: "POST", URL: h.upstream.URL + "/missing", Headers: [][2]string{{"User-Agent", "go"}}})
		if got := status(hit) == 299; got != c.hit {
			t.Errorf("%v 对 hit 请求：状态 %d", c.cond, status(hit))
		}
		if got := status(miss) == 299; got != c.miss {
			t.Errorf("%v 对 miss 请求：状态 %d", c.cond, status(miss))
		}
	}
}
