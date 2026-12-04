// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mintfog/sniffy/internal/flow"
	"github.com/mintfog/sniffy/internal/rules"
	"github.com/mintfog/sniffy/internal/service"
)

// connectWith 与 connect 相同，但可以给客户端选项，例如声明确认对话框的处理函数。
func connectWith(t *testing.T, s *Server, version string, opts *sdk.ClientOptions) *sdk.ClientSession {
	t.Helper()
	st, ct := sdk.NewInMemoryTransports()
	ss, err := s.SDK().Connect(context.Background(), st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	c := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "0"}, opts)
	cs, err := c.Connect(context.Background(), ct, &sdk.ClientSessionOptions{ProtocolVersion: version})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

// answering 是一个确认对话框总是给出 action 的客户端，asked 记下被问了几次、最后一次的提示。
type answering struct {
	action string
	asked  atomic.Int32
	last   atomic.Value
}

func (a *answering) options() *sdk.ClientOptions {
	return &sdk.ClientOptions{ElicitationHandler: func(_ context.Context, req *sdk.ElicitRequest) (*sdk.ElicitResult, error) {
		a.asked.Add(1)
		a.last.Store(req.Params.Message)
		return &sdk.ElicitResult{Action: a.action}, nil
	}}
}

func structured[T any](t *testing.T, res *sdk.CallToolResult) T {
	t.Helper()
	var out T
	b, _ := json.Marshal(res.StructuredContent)
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatalf("结构化输出 %s: %v", b, err)
	}
	return out
}

func createRule(t *testing.T, cs *sdk.ClientSession, args map[string]any) *service.InterceptRule {
	t.Helper()
	text, res := call(t, cs, "save_rule", args)
	if res.IsError {
		t.Fatalf("save_rule: %s", text)
	}
	return structured[ruleWriteOutput](t, res).Rule
}

func onHost(host string) map[string]any {
	return map[string]any{"type": "url_host", "operator": "equals", "value": host}
}

func liveFlow() *flow.Flow {
	f := flow.New(flow.ProtoHTTPS)
	f.Request = &flow.Request{
		Method: http.MethodGet, URL: "https://api.example.com/v1/items?q=1", Host: "api.example.com", Path: "/v1/items",
		Header: map[string][]string{"X-Old": {"x"}, "User-Agent": {"curl/8"}}, Body: []byte("aaa"),
	}
	return f
}

// TestCreateRuleActionsTakeEffect 每种动作经 save_rule 写入后，规则引擎在真实的请求、响应阶段照参数生效。
func TestCreateRuleActionsTakeEffect(t *testing.T) {
	cases := []struct {
		name   string
		action map[string]any
		check  func(t *testing.T, f *flow.Flow, d flow.Decision)
	}{
		{"block", map[string]any{"type": "block", "statusCode": 451, "message": "nope"}, func(t *testing.T, _ *flow.Flow, d flow.Decision) {
			if d.Kind != flow.Abort || d.StatusOnAbort != 451 || d.Reason != "nope" {
				t.Errorf("决定 %+v", d)
			}
		}},
		{"auto_respond", map[string]any{"type": "auto_respond", "statusCode": 201, "body": `{"ok":true}`, "headers": map[string]any{"x-a": "1"}}, func(t *testing.T, f *flow.Flow, d flow.Decision) {
			if d.Kind != flow.Mock || f.Response.Status != 201 || string(f.Response.Body) != `{"ok":true}` || f.Response.Header["X-A"][0] != "1" ||
				f.Response.Header["Content-Type"][0] != "application/json" {
				t.Errorf("决定 %+v，响应 %+v", d, f.Response)
			}
		}},
		{"redirect", map[string]any{"type": "redirect", "url": "https://other.test"}, func(t *testing.T, f *flow.Flow, _ flow.Decision) {
			if f.Request.URL != "https://other.test/v1/items?q=1" {
				t.Errorf("URL %s", f.Request.URL)
			}
		}},
		{"modify_url", map[string]any{"type": "modify_url", "pattern": "/v1/", "replacement": "/v2/"}, func(t *testing.T, f *flow.Flow, _ flow.Decision) {
			if f.Request.Path != "/v2/items" {
				t.Errorf("路径 %s", f.Request.Path)
			}
		}},
		{"modify_method", map[string]any{"type": "modify_method", "method": "POST"}, func(t *testing.T, f *flow.Flow, _ flow.Decision) {
			if f.Request.Method != "POST" {
				t.Errorf("方法 %s", f.Request.Method)
			}
		}},
		{"modify_headers", map[string]any{"type": "modify_headers", "set": map[string]any{"x-new": "2"}, "remove": []any{"x-old"}}, func(t *testing.T, f *flow.Flow, _ flow.Decision) {
			if f.Request.Header["X-New"][0] != "2" || f.Request.Header["X-Old"] != nil {
				t.Errorf("请求头 %v", f.Request.Header)
			}
		}},
		{"modify_body", map[string]any{"type": "modify_body", "pattern": "a", "replacement": "b"}, func(t *testing.T, f *flow.Flow, _ flow.Decision) {
			if string(f.Request.Body) != "bbb" {
				t.Errorf("请求体 %q", f.Request.Body)
			}
		}},
		{"replace_body", map[string]any{"type": "replace_body", "body": "new", "contentType": "text/plain"}, func(t *testing.T, f *flow.Flow, _ flow.Decision) {
			if string(f.Request.Body) != "new" || f.Request.Header["Content-Type"][0] != "text/plain" {
				t.Errorf("请求 %+v", f.Request)
			}
		}},
		{"delay", map[string]any{"type": "delay", "milliseconds": 1}, func(t *testing.T, f *flow.Flow, _ flow.Decision) {
			if len(f.Executions) != 1 {
				t.Errorf("执行记录 %+v", f.Executions)
			}
		}},
		{"modify_status", map[string]any{"type": "modify_status", "statusCode": 503}, func(t *testing.T, f *flow.Flow, _ flow.Decision) {
			if f.Response.Status != 503 {
				t.Errorf("状态码 %d", f.Response.Status)
			}
		}},
		{"modify_response_headers", map[string]any{"type": "modify_response_headers", "set": map[string]any{"x-c": "3"}, "remove": []any{"server"}}, func(t *testing.T, f *flow.Flow, _ flow.Decision) {
			if f.Response.Header["X-C"][0] != "3" || f.Response.Header["Server"] != nil {
				t.Errorf("响应头 %v", f.Response.Header)
			}
		}},
		{"modify_response_body", map[string]any{"type": "modify_response_body", "pattern": "prod", "replacement": "dev"}, func(t *testing.T, f *flow.Flow, _ flow.Decision) {
			if string(f.Response.Body) != "env=dev" {
				t.Errorf("响应体 %q", f.Response.Body)
			}
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			svc := newTestService(t)
			cs := connect(t, newServer(t, svc, Access{Modify: true}), "")
			createRule(t, cs, map[string]any{"name": c.name, "conditions": []any{onHost("api.example.com")}, "actions": []any{c.action}})
			engine := rules.New(svc.Rules)
			f := liveFlow()
			d := engine.OnRequest(context.Background(), f)
			if d.Kind == flow.Continue {
				f.Response = &flow.Response{Status: 200, Header: map[string][]string{"Server": {"nginx"}}, Body: []byte("env=prod")}
				engine.OnResponse(context.Background(), f)
			}
			c.check(t, f, d)
		})
	}
}

// TestCreateRuleConditions 每种条件经 save_rule 的 dryRun 在录下的会话上按预期命中或不命中。
func TestCreateRuleConditions(t *testing.T) {
	svc := newTestService(t)
	addFlow(svc, "f1", "https://api.example.com/v1/items?q=1", withRequestHeader("Authorization", "Bearer t"), withRequestHeader("User-Agent", "curl/8"),
		withRequestHeader("Content-Type", "application/json"), func(f *flow.Flow) {
			f.Request.Path = "/v1/items"
			f.Response.Header["Server"] = []string{"nginx"}
		})
	cs := connect(t, newServer(t, svc, Access{Modify: true}), "")
	cases := []struct {
		cond      map[string]any
		onRequest bool
		action    string
	}{
		{map[string]any{"type": "url", "operator": "contains", "value": "items?q"}, true, "block"},
		{map[string]any{"type": "url_host", "operator": "ends_with", "value": "example.com"}, true, "block"},
		{map[string]any{"type": "url_path", "operator": "starts_with", "value": "/v2"}, false, "block"},
		{map[string]any{"type": "url_query", "operator": "contains", "value": "q=1"}, true, "block"},
		{map[string]any{"type": "method", "operator": "in_list", "value": "POST,GET"}, true, "block"},
		{map[string]any{"type": "scheme", "operator": "equals", "value": "http"}, false, "block"},
		{map[string]any{"type": "request_header", "headerName": "authorization", "operator": "regex", "value": "^Bearer "}, true, "block"},
		{map[string]any{"type": "user_agent", "operator": "contains", "value": "curl", "negate": true}, false, "block"},
		{map[string]any{"type": "content_type", "operator": "contains", "value": "JSON", "caseSensitive": true}, false, "block"},
		{map[string]any{"type": "response_status", "operator": "between", "value": "200", "value2": "299"}, true, "modify_status"},
		{map[string]any{"type": "response_header", "headerName": "server", "operator": "exists"}, true, "modify_status"},
	}
	for _, c := range cases {
		action := map[string]any{"type": c.action}
		if c.action == "modify_status" {
			action["statusCode"] = 500
		}
		_, res := call(t, cs, "save_rule", map[string]any{"name": "probe", "dryRun": true, "conditions": []any{c.cond}, "actions": []any{action}})
		if res.IsError {
			t.Fatalf("%v: %v", c.cond, res.Content)
		}
		p := structured[ruleWriteOutput](t, res).Preview
		if got := p.Matched == 1; got != c.onRequest {
			t.Errorf("%v 命中 %+v", c.cond, p)
		}
	}
	if list := svc.Rules(); len(list) != 0 {
		t.Errorf("dryRun 不应创建规则: %d", len(list))
	}
}

// TestCreateRuleRejectsMistakes 写错的参数报出能据以改正的错误，而不是建出静默失效的规则。
func TestCreateRuleRejectsMistakes(t *testing.T) {
	svc := newTestService(t)
	cs := connect(t, newServer(t, svc, Access{Modify: true}), "")
	host := []any{onHost("a.test")}
	cases := []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"name": "n", "conditions": host, "actions": []any{map[string]any{"type": "block", "pattern": "x"}}}, "pattern does not apply to action block"},
		{map[string]any{"name": "n", "actions": []any{map[string]any{"type": "block"}}}, "at least one condition"},
		{map[string]any{"name": "n", "conditions": host, "actions": []any{map[string]any{"type": "modify_url", "pattern": "("}}}, "invalid regex"},
		{map[string]any{"name": "n", "conditions": host, "actions": []any{map[string]any{"type": "redirect"}}}, "url is required"},
		{map[string]any{"name": "n", "conditions": host, "actions": []any{map[string]any{"type": "delay", "milliseconds": 60001}}}, "milliseconds"},
		{map[string]any{"name": "n", "conditions": host, "actions": []any{map[string]any{"type": "modify_headers", "set": map[string]any{"X": "a\r\nb"}}}}, "CR or LF"},
		{map[string]any{"name": "n", "conditions": []any{map[string]any{"type": "request_header", "operator": "equals", "value": "x"}}, "actions": []any{map[string]any{"type": "block"}}}, "headerName is required"},
		{map[string]any{"name": "n", "conditions": host, "actions": []any{map[string]any{"type": "block"}}, "ttlMinutes": 10081}, "ttlMinutes"},
		{map[string]any{"conditions": host, "actions": []any{map[string]any{"type": "block"}}}, "name is required"},
		{map[string]any{"fromSession": map[string]any{"id": "nope", "kind": "mock"}}, `session "nope" not found`},
		{map[string]any{"fromSession": map[string]any{"id": "nope", "kind": "delay", "url": "https://x"}}, "url does not apply"},
	}
	for _, c := range cases {
		text, res := call(t, cs, "save_rule", c.args)
		if !res.IsError || !strings.Contains(text, c.want) {
			t.Errorf("%v: 应报 %q，得到 %s", c.args, c.want, text)
		}
	}
	if list := svc.Rules(); len(list) != 0 {
		t.Errorf("出错时不应创建规则: %d", len(list))
	}
}

// TestCreateRuleFromSession 从会话生成 mock 并按 JSON Pointer 改正文；默认排在所有规则之前。
func TestCreateRuleFromSession(t *testing.T) {
	svc := newTestService(t)
	addFlow(svc, "f1", "https://api.example.com/orders", withResponseBody("application/json", []byte(`{"data":[{"name":"a"}],"n":1}`)),
		func(f *flow.Flow) { f.Request.Path = "/orders" })
	svc.CreateRule(&service.InterceptRule{Name: "user", Priority: -5, Enabled: true})
	cs := connect(t, newServer(t, svc, Access{Modify: true}), "")
	rule := createRule(t, cs, map[string]any{"fromSession": map[string]any{
		"id": "f1", "kind": "mock", "status": 500, "jsonSet": map[string]any{"/data/0/name": "<b>", "/data/-": 2, "/new": true},
	}})
	if rule.Name != "mock from session f1" || rule.CreatedBy != "mcp:test" {
		t.Errorf("规则 %+v", rule)
	}
	for _, r := range svc.Rules() {
		if r.ID != rule.ID && r.Priority <= rule.Priority {
			t.Errorf("新规则（优先级 %d）应排在 %s（%d）之前", rule.Priority, r.Name, r.Priority)
		}
	}
	f := liveFlow()
	f.Request.Path, f.Request.URL = "/orders", "https://api.example.com/orders"
	if d := rules.New(svc.Rules).OnRequest(context.Background(), f); d.Kind != flow.Mock {
		t.Fatalf("决定 %+v", d)
	}
	if got := string(f.Response.Body); f.Response.Status != 500 || got != `{"data":[{"name":"<b>"},2],"n":1,"new":true}` {
		t.Errorf("mock %d %s", f.Response.Status, got)
	}
}

// TestSaveRuleUpdates 给出 id 时改动那条规则：省略的字段保持原值，MCP 建的与用户建的规则改动后来源都不变；
// fromSession 与 dryRun 只用于新建。
func TestSaveRuleUpdates(t *testing.T) {
	svc := newTestService(t)
	user := svc.CreateRule(&service.InterceptRule{Name: "user", Enabled: true,
		Conditions: []service.InterceptCondition{{Type: "url_host", Operator: "equals", Value: "a.test"}},
		Actions:    []service.InterceptAction{{Type: "block", Enabled: true, Parameters: map[string]any{}}}})
	s := newServer(t, svc, Access{Modify: true})
	cs := connect(t, s, "")
	mine := createRule(t, cs, map[string]any{"name": "mine", "conditions": []any{onHost("b.test")}, "actions": []any{map[string]any{"type": "block"}}, "ttlMinutes": 30})
	_, res := call(t, cs, "save_rule", map[string]any{"id": mine.ID, "enabled": false})
	updated := structured[ruleWriteOutput](t, res).Rule
	if res.IsError || updated.Enabled || updated.Name != "mine" || updated.CreatedBy != "mcp:test" || updated.ExpiresAt != mine.ExpiresAt || mine.ExpiresAt == "" {
		t.Errorf("更新后 %+v（原 %+v）", updated, mine)
	}
	_, res = call(t, cs, "save_rule", map[string]any{"id": mine.ID, "ttlMinutes": 0})
	if r := structured[ruleWriteOutput](t, res).Rule; r.ExpiresAt != "" {
		t.Errorf("ttlMinutes 0 应取消到期: %s", r.ExpiresAt)
	}
	for _, args := range []map[string]any{
		{"id": mine.ID, "dryRun": true},
		{"id": mine.ID, "fromSession": map[string]any{"id": "f1", "kind": "mock"}},
	} {
		if text, res := call(t, cs, "save_rule", args); !res.IsError || !strings.Contains(text, "only to new rules") {
			t.Errorf("%v: %s", args, text)
		}
	}
	if text, res := call(t, cs, "save_rule", map[string]any{"id": user.ID, "name": "renamed"}); res.IsError {
		t.Fatalf("改用户的规则: %s", text)
	}
	if r, _ := svc.AgentRule(user.ID); r.Name != "renamed" || r.CreatedBy != "" {
		t.Errorf("用户的规则 %+v", r)
	}
	mustCall(t, cs, "delete_rule", map[string]any{"id": user.ID})
	if _, err := svc.AgentRule(user.ID); err == nil {
		t.Error("应已删除")
	}
	if text, res := call(t, cs, "delete_rule", map[string]any{"id": user.ID}); !res.IsError || !strings.Contains(text, "not found") {
		t.Errorf("再删一次: %s", text)
	}
	if text, res := call(t, cs, "save_rule", map[string]any{"id": "missing", "name": "x"}); !res.IsError || !strings.Contains(text, "list_rules") {
		t.Errorf("不存在的规则: %s", text)
	}
}

// TestDeleteRuleConfirms 删除规则先经客户端的确认对话框：两代协议都问，拒绝时不删；不支持确认的客户端照常删除。
func TestDeleteRuleConfirms(t *testing.T) {
	for _, e := range eras {
		for _, action := range []string{"accept", "decline"} {
			t.Run(e.name+"/"+action, func(t *testing.T) {
				svc := newTestService(t)
				s := newServer(t, svc, Access{Modify: true})
				a := &answering{action: action}
				cs := connectWith(t, s, e.version, a.options())
				rule := createRule(t, cs, map[string]any{"name": "doomed", "conditions": []any{onHost("a.test")}, "actions": []any{map[string]any{"type": "block"}}})
				text, res := call(t, cs, "delete_rule", map[string]any{"id": rule.ID})
				msg, _ := a.last.Load().(string)
				if a.asked.Load() != 1 || !strings.Contains(msg, `"doomed"`) {
					t.Errorf("确认对话框 %d 次: %q", a.asked.Load(), msg)
				}
				_, err := svc.AgentRule(rule.ID)
				if action == "accept" && (res.IsError || err == nil) {
					t.Errorf("答应后应删除: %s", text)
				}
				if action == "decline" && (!res.IsError || !strings.Contains(text, "declined") || err != nil) {
					t.Errorf("拒绝后不应删除: %s", text)
				}
				want := map[string]string{"accept": AuditOK, "decline": AuditDeclined}[action]
				if got := s.Activity(); len(got) != 2 || got[0].Tool != "delete_rule" || got[0].Result != want {
					t.Errorf("审计 %+v", got)
				}
			})
		}
	}
	t.Run("unsupported", func(t *testing.T) {
		svc := newTestService(t)
		cs := connect(t, newServer(t, svc, Access{Modify: true}), "")
		rule := createRule(t, cs, map[string]any{"name": "doomed", "conditions": []any{onHost("a.test")}, "actions": []any{map[string]any{"type": "block"}}})
		mustCall(t, cs, "delete_rule", map[string]any{"id": rule.ID})
		if _, err := svc.AgentRule(rule.ID); err == nil {
			t.Error("不支持确认的客户端照常删除")
		}
	})
}

// TestDeleteRuleMultiRoundTrip 2026-07-28 的客户端收到的是 inputRequests，带着答复重发同一个调用。
func TestDeleteRuleMultiRoundTrip(t *testing.T) {
	svc := newTestService(t)
	a := &answering{action: "accept"}
	opts := a.options()
	opts.MultiRoundTrip = &sdk.MultiRoundTripOptions{Disabled: true}
	cs := connectWith(t, newServer(t, svc, Access{Modify: true}), "", opts)
	rule := createRule(t, cs, map[string]any{"name": "doomed", "conditions": []any{onHost("a.test")}, "actions": []any{map[string]any{"type": "block"}}})
	_, res := call(t, cs, "delete_rule", map[string]any{"id": rule.ID})
	ask, ok := res.InputRequests[confirmKey].(*sdk.ElicitParams)
	if !ok || !strings.Contains(ask.Message, "doomed") {
		t.Fatalf("应返回确认请求: %+v", res)
	}
	if _, err := svc.AgentRule(rule.ID); err != nil {
		t.Fatal("确认之前不应删除")
	}
	retry, err := cs.CallTool(context.Background(), &sdk.CallToolParams{Name: "delete_rule", Arguments: map[string]any{"id": rule.ID},
		InputResponses: sdk.InputResponseMap{confirmKey: &sdk.ElicitResult{Action: "accept"}}, RequestState: res.RequestState})
	if err != nil || retry.IsError {
		t.Fatalf("重发: %v %+v", err, retry)
	}
	if _, err := svc.AgentRule(rule.ID); err == nil {
		t.Error("答应后应删除")
	}
}

// TestRevealConfirms reveal 在设置允许之后，每次还要用户在确认对话框里答应。
func TestRevealConfirms(t *testing.T) {
	svc := newTestService(t)
	addFlow(svc, "f1", "https://api.example.com/", withRequestHeader("Authorization", "Bearer s3cret"))
	for _, c := range []struct {
		action string
		want   string
	}{{"decline", "declined"}, {"accept", "s3cret"}} {
		a := &answering{action: c.action}
		cs := connectWith(t, newServer(t, svc, Access{Reveal: true}), "", a.options())
		text, _ := call(t, cs, "get_session", map[string]any{"id": "f1", "reveal": true})
		if !strings.Contains(text, c.want) || a.asked.Load() != 1 {
			t.Errorf("%s: 问了 %d 次，输出 %.300s", c.action, a.asked.Load(), text)
		}
		mustCall(t, cs, "get_session", map[string]any{"id": "f1"})
		if a.asked.Load() != 1 {
			t.Errorf("不要 reveal 时不应询问")
		}
	}
}

// TestAuditRecordsCalls 修改档的每次调用记下客户端、结果、对象与脱敏的参数；读取档的不记。
func TestAuditRecordsCalls(t *testing.T) {
	svc := newTestService(t)
	s := newServer(t, svc, Access{Modify: true})
	var notified atomic.Int32
	s.audit.setOnRecord(func() { notified.Add(1) })
	cs := connect(t, s, "")
	mustCall(t, cs, "list_rules", nil)
	rule := createRule(t, cs, map[string]any{"name": "auth", "conditions": []any{onHost("a.test")},
		"actions": []any{map[string]any{"type": "modify_headers", "set": map[string]any{"Authorization": "Bearer s3cret-token"}}}})
	call(t, cs, "save_rule", map[string]any{"id": "missing", "name": "x"})
	// 动作写错时，条件里的凭据照样脱敏。
	call(t, cs, "save_rule", map[string]any{"name": "bad", "conditions": []any{map[string]any{
		"type": "request_header", "headerName": "Authorization", "operator": "equals", "value": "Bearer s3cret-cond",
	}}, "actions": []any{map[string]any{"type": "block", "url": "https://x"}}})
	got := s.Activity()
	if len(got) != 3 || notified.Load() != 3 {
		t.Fatalf("审计 %d 条，通知 %d 次: %+v", len(got), notified.Load(), got)
	}
	if bad := got[0]; bad.Result != AuditError || strings.Contains(bad.Args, "s3cret-cond") || !strings.Contains(bad.Args, "REDACTED") {
		t.Errorf("出错的调用 %+v", bad)
	}
	got = got[1:]
	if len(got) != 2 {
		t.Fatalf("审计 %d 条，通知 %d 次: %+v", len(got), notified.Load(), got)
	}
	created, failed := got[1], got[0]
	if created.Tool != "save_rule" || created.Result != AuditOK || created.Client != "test" || created.ClientVersion != "0" ||
		created.Transport != "http" || !slices.Equal(created.Objects, []string{rule.ID}) || time.Since(created.Time) > time.Minute {
		t.Errorf("创建 %+v", created)
	}
	if strings.Contains(created.Args, "s3cret-token") || !strings.Contains(created.Args, "REDACTED") {
		t.Errorf("参数应脱敏: %s", created.Args)
	}
	if failed.Tool != "save_rule" || failed.Result != AuditError || !strings.Contains(failed.Error, "not found") || failed.Objects != nil {
		t.Errorf("失败 %+v", failed)
	}
}

// TestModifyToolsFollowAccess 修改档的工具只在用户开启修改后出现。
func TestModifyToolsFollowAccess(t *testing.T) {
	s := newServer(t, newTestService(t), Access{})
	cs := connect(t, s, "")
	if names := toolNames(t, cs); slices.Contains(names, "save_rule") {
		t.Fatalf("未开启修改: %v", names)
	}
	s.SetAccess(Access{Modify: true})
	names := toolNames(t, cs)
	for _, want := range []string{"save_rule", "delete_rule", "import_rules", "save_plugin", "delete_plugin"} {
		if !slices.Contains(names, want) {
			t.Errorf("开启修改后缺少 %s: %v", want, names)
		}
	}
}

// TestWriteBackRejectsShownOnlyValues 照抄 list_rules 读到的脱敏占位、扣下或截断标记写回规则时报错，原规则不变。
func TestWriteBackRejectsShownOnlyValues(t *testing.T) {
	svc := newTestService(t)
	cs := connect(t, newServer(t, svc, Access{Modify: true}), "")
	rule := createRule(t, cs, map[string]any{"name": "auth", "conditions": []any{onHost("a.test")},
		"actions": []any{map[string]any{"type": "modify_headers", "set": map[string]any{"Authorization": "Bearer s3cret-token"}}}})
	placeholder := regexp.MustCompile(`\[REDACTED len=\d+ #[0-9a-f]+\]`).FindString(mustCall(t, cs, "list_rules", nil))
	if placeholder == "" {
		t.Fatal("list_rules 里应有脱敏占位")
	}
	host := []any{onHost("a.test")}
	header := func(v string) []any {
		return []any{map[string]any{"type": "modify_headers", "set": map[string]any{"Authorization": v}}}
	}
	for _, c := range []struct {
		tool string
		args map[string]any
	}{
		{"save_rule", map[string]any{"id": rule.ID, "actions": header("Bearer " + placeholder)}},
		{"save_rule", map[string]any{"id": rule.ID, "conditions": []any{map[string]any{
			"type": "request_header", "headerName": "Authorization", "operator": "equals", "value": placeholder}}}},
		{"save_rule", map[string]any{"name": "mock", "conditions": host, "actions": []any{map[string]any{
			"type": "auto_respond", "statusCode": 200, "body": `{"a":1} … [5000 bytes in all]`}}}},
		{"save_rule", map[string]any{"name": "mock", "conditions": host, "actions": []any{map[string]any{
			"type": "auto_respond", "statusCode": 200, "body": "[withheld: 5000 bytes of binary]"}}}},
	} {
		text, res := call(t, cs, c.tool, c.args)
		if !res.IsError || !strings.Contains(text, "redacted, withheld or cut") {
			t.Errorf("%s %v: 应拒绝写回，得到 %s", c.tool, c.args, text)
		}
	}
	got := svc.Rules()
	if b, _ := json.Marshal(got); len(got) != 1 || !strings.Contains(string(b), "Bearer s3cret-token") {
		t.Errorf("原规则不应变: %+v", got)
	}
}
