// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package service

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mintfog/sniffy/internal/flow"
)

func TestPathTemplate(t *testing.T) {
	cases := map[string]string{
		"/v1/users/123/orders?page=2":                 "/v1/users/{id}/orders",
		"/items/550e8400-e29b-41d4-a716-446655440000": "/items/{id}",
		"/blobs/0123456789abcdef0123/raw":             "/blobs/{id}/raw",
		"/t/aB3dEfGhIjKlMnOpQrStUv":                   "/t/{id}",
		"/v1/users/me":                                "/v1/users/me",
		"/docs/getting-started":                       "/docs/getting-started",
		"/ABCDEFGHIJKLMNOPQRSTUVWX":                   "/ABCDEFGHIJKLMNOPQRSTUVWX",
		"/v2/abcdef":                                  "/v2/abcdef",
		"/":                                           "/",
	}
	for in, want := range cases {
		if got := PathTemplate(in); got != want {
			t.Errorf("PathTemplate(%q) = %q，应为 %q", in, got, want)
		}
	}
}

func TestSummarizeSessions(t *testing.T) {
	s := newTestService(t)
	base := time.Now()
	for i, d := range []int64{10, 20, 30, 40, 1000} {
		putCompleted(s, "u"+string(rune('a'+i)), base.Add(time.Duration(i)*time.Millisecond),
			withRequest(http.MethodGet, "https://api.example.com/v1/users/"+string(rune('1'+i))+"?x=1"),
			withResponse(200, "application/json", []byte(`{}`)), withDuration(d))
	}
	putCompleted(s, "fail", base.Add(10*time.Millisecond), withRequest(http.MethodPost, "https://api.example.com/v1/login"),
		withResponse(500, "text/plain", []byte("boom")), withDuration(5))
	res, err := s.SummarizeSessions(SummaryQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Matched != 6 || res.TotalGroups != 2 || len(res.Groups) != 2 {
		t.Fatalf("summary = %+v", res)
	}
	users := res.Groups[0]
	if users.Key != "GET api.example.com/v1/users/{id}" || users.Count != 5 || users.Errors != 0 || users.Statuses["200"] != 5 {
		t.Errorf("users 分组 = %+v", users)
	}
	if users.P50Ms == nil || *users.P50Ms != 30 || users.P95Ms == nil || *users.P95Ms != 1000 {
		t.Errorf("p50/p95 = %v/%v", users.P50Ms, users.P95Ms)
	}
	if len(users.Samples) != 2 || users.Samples[0] != "ue" {
		t.Errorf("样本应是最新的两条: %v", users.Samples)
	}
	res, _ = s.SummarizeSessions(SummaryQuery{Sort: SummarySortErrors})
	if res.Groups[0].Key != "POST api.example.com/v1/login" || res.Groups[0].Errors != 1 {
		t.Errorf("按错误排序 = %+v", res.Groups[0])
	}
	res, _ = s.SummarizeSessions(SummaryQuery{GroupBy: GroupByStatus})
	if keys := []string{res.Groups[0].Key, res.Groups[1].Key}; !slices.Equal(keys, []string{"200", "500"}) {
		t.Errorf("按状态分组 = %v", keys)
	}
	if _, err := s.SummarizeSessions(SummaryQuery{GroupBy: "path"}); err == nil {
		t.Error("未知的 groupBy 应报错")
	}
}

func TestCompareSessions(t *testing.T) {
	s := newTestService(t)
	putCompleted(s, "a", time.Now(),
		withRequest(http.MethodPost, "https://api.example.com/v1/orders?token=same-secret&page=1"),
		withRequestHeader("Authorization", "Bearer token-one"), withRequestHeader("X-Trace", "1"),
		withRequestBody([]byte(`{"qty":1,"items":["a"],"password":"p1"}`)),
		withResponse(200, "text/plain", []byte("line1\nline2\nline3")))
	putCompleted(s, "b", time.Now(),
		withRequest(http.MethodPost, "https://api.example.com/v1/orders?token=same-secret&page=2"),
		withRequestHeader("authorization", "Bearer token-two"),
		withRequestBody([]byte(`{"qty":2,"items":["a","b"],"password":"p1"}`)),
		withResponse(401, "text/plain", []byte("line1\nchanged\nline3")))
	c, err := s.CompareSessions("a", "b", AgentDetailOptions{})
	if err != nil {
		t.Fatal(err)
	}
	find := func(changes []FieldChange, name string) *FieldChange {
		for i := range changes {
			if changes[i].Name == name {
				return &changes[i]
			}
		}
		return nil
	}
	if len(c.Request.Line) != 0 {
		t.Errorf("请求行相同: %+v", c.Request.Line)
	}
	if find(c.Request.Query, "token") != nil || find(c.Request.Query, "page") == nil {
		t.Errorf("同值的脱敏参数指纹相同，不应算不同: %+v", c.Request.Query)
	}
	auth := find(c.Request.Headers, "Authorization")
	if auth == nil || auth.Change != ChangeChanged || auth.A == auth.B || strings.Contains(auth.A+auth.B, "token-") {
		t.Errorf("不同值的 Authorization 应按指纹显示为不同: %+v", auth)
	}
	if x := find(c.Request.Headers, "X-Trace"); x == nil || x.Change != ChangeRemoved {
		t.Errorf("X-Trace 只有 A 有: %+v", c.Request.Headers)
	}
	body := c.Request.Body
	if body == nil || body.Mode != BodyCompareJSON || find(body.Changes, "/qty") == nil || find(body.Changes, "/items/1") == nil || find(body.Changes, "/password") != nil {
		t.Errorf("JSON 正文按 JSON Pointer 对比: %+v", body)
	}
	if c.Response == nil || find(c.Response.Line, "status") == nil {
		t.Fatalf("响应状态不同: %+v", c.Response)
	}
	if lines := c.Response.Body.Lines; !slices.Equal(lines, []string{"-2| line2", "+2| changed"}) {
		t.Errorf("文本正文按行对比: %q", lines)
	}

	putCompleted(s, "c", time.Now(), withRequest(http.MethodPost, "https://api.example.com/v1/orders?token=other-secret&page=1"))
	c, _ = s.CompareSessions("a", "c", AgentDetailOptions{})
	if tok := find(c.Request.Query, "token"); tok == nil || tok.A == tok.B {
		t.Errorf("不同值的脱敏参数指纹不同: %+v", c.Request.Query)
	}
	storeFlow(s, newFlow("pending", withState(flow.StatePending)))
	if _, err := s.CompareSessions("a", "pending", AgentDetailOptions{}); err == nil {
		t.Error("进行中的会话不能对比")
	}
	if _, err := s.CompareSessions("a", "missing", AgentDetailOptions{}); err == nil {
		t.Error("不存在的会话应报错")
	}
}

func TestCompareSessionsEdgeCases(t *testing.T) {
	s := newTestService(t)
	putCompleted(s, "fmtA", time.Now(), withRequestBody([]byte(`{"a":1,"b":2}`)))
	putCompleted(s, "fmtB", time.Now(), withRequestBody([]byte("{\n  \"b\": 2,\n  \"a\": 1\n}")))
	c, _ := s.CompareSessions("fmtA", "fmtB", AgentDetailOptions{})
	if b := c.Request.Body; b == nil || b.Same || len(b.Changes) != 0 || !strings.Contains(b.Note, "JSON values are equal") {
		t.Errorf("只差格式的 JSON 应说明值相同: %+v", b)
	}

	putCompleted(s, "binA", time.Now(), withResponse(200, "image/png", []byte{0x89, 'P', 'N', 'G', 0}))
	putCompleted(s, "binB", time.Now(), withResponse(200, "image/png", []byte{0x89, 'P', 'N', 'G', 0, 1}))
	c, _ = s.CompareSessions("binA", "binB", AgentDetailOptions{})
	if b := c.Response.Body; b == nil || b.Same || b.Mode != BodyCompareBinary {
		t.Errorf("长度不同的二进制正文不同: %+v", b)
	}

	var qa, qb []string
	for i := range maxCompareChanges + 5 {
		qa = append(qa, fmt.Sprintf("q%d=a", i))
		qb = append(qb, fmt.Sprintf("q%d=b", i))
	}
	putCompleted(s, "qA", time.Now(), withRequest(http.MethodGet, "https://h.example/?"+strings.Join(qa, "&")), withRequestHeader("X-A", "1"))
	putCompleted(s, "qB", time.Now(), withRequest(http.MethodGet, "https://h.example/?"+strings.Join(qb, "&")), withRequestHeader("X-A", "2"))
	c, _ = s.CompareSessions("qA", "qB", AgentDetailOptions{})
	if p := c.Request; len(p.Query) != maxCompareChanges || p.QueryMore != 5 || len(p.Headers) != 0 || p.HeadersMore != 1 {
		t.Errorf("查询参数与头各自计没列出的条数: query %d more %d, headers %d more %d", len(p.Query), p.QueryMore, len(p.Headers), p.HeadersMore)
	}
}

func sseSession(id string, events ...[2]string) *flow.StreamSession {
	ss := &flow.StreamSession{ID: id, URL: "https://api.example.com/v1/stream", Kind: flow.StreamSSE, Status: "closed"}
	for i, e := range events {
		ss.Messages = append(ss.Messages, flow.StreamMessage{
			FlowID: id, Direction: flow.WSServerToClient, Kind: flow.StreamSSE, EventType: e[0], Data: []byte(e[1]), Seq: i,
			Timestamp: time.Now(),
		})
	}
	ss.MessageCount = len(ss.Messages)
	return ss
}

func TestAssembleSSEFormats(t *testing.T) {
	cases := []struct {
		name       string
		events     [][2]string
		format     string
		text       string
		toolName   string
		toolArgs   string
		usageField string
	}{
		{
			name: "openai-chat",
			events: [][2]string{
				{"", `{"choices":[{"delta":{"role":"assistant","content":"Hel"}}]}`},
				{"", `{"choices":[{"delta":{"content":"lo"}}]}`},
				{"", `{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","function":{"name":"lookup","arguments":"{\"q\":"}}]}}]}`},
				{"", `{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"x\"}"}}]}}],"usage":{"total_tokens":9}}`},
				{"", `[DONE]`},
			},
			format: SSEFormatOpenAIChat, text: "Hello", toolName: "lookup", toolArgs: `{"q":"x"}`, usageField: "total_tokens",
		},
		{
			name: "openai-responses",
			events: [][2]string{
				{"response.output_text.delta", `{"type":"response.output_text.delta","delta":"Hi "}`},
				{"response.output_text.delta", `{"type":"response.output_text.delta","delta":"there"}`},
				{"response.completed", `{"type":"response.completed","response":{"usage":{"output_tokens":2}}}`},
			},
			format: SSEFormatOpenAIResponses, text: "Hi there", usageField: "output_tokens",
		},
		{
			name: "anthropic",
			events: [][2]string{
				{"message_start", `{"type":"message_start","message":{"usage":{"input_tokens":5}}}`},
				{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Sure"}}`},
				{"content_block_start", `{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"tu_1","name":"search"}}`},
				{"content_block_delta", `{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"k\":"}}`},
				{"content_block_delta", `{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"1}"}}`},
				{"message_delta", `{"type":"message_delta","usage":{"output_tokens":3}}`},
			},
			format: SSEFormatAnthropic, text: "Sure", toolName: "search", toolArgs: `{"k":1}`, usageField: "output_tokens",
		},
		{
			name:   "raw",
			events: [][2]string{{"", "plain "}, {"", "chunks"}},
			format: SSEFormatRaw, text: "plain chunks",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := newTestService(t)
			s.stream.put(sseSession("s1", c.events...))
			res, err := s.AgentMessages(MessagesQuery{ID: "s1", Assemble: true})
			if err != nil {
				t.Fatal(err)
			}
			a := res.Assembled
			if a == nil || a.Format != c.format || a.Text != c.text || a.Partial != "" {
				t.Fatalf("拼接结果 %+v", a)
			}
			if c.toolName != "" && (len(a.ToolCalls) != 1 || a.ToolCalls[0].Name != c.toolName || a.ToolCalls[0].Arguments != c.toolArgs) {
				t.Errorf("工具调用 %+v", a.ToolCalls)
			}
			if c.usageField != "" && !strings.Contains(a.Usage, c.usageField) {
				t.Errorf("usage %q 缺少 %s", a.Usage, c.usageField)
			}
		})
	}
}

func TestAssembleSSERedactsAndReportsDrops(t *testing.T) {
	s := newTestService(t)
	ss := sseSession("s1",
		[2]string{"", `{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c","function":{"name":"login","arguments":"{\"password\":\"tool-secret\"}"}}]}}]}`},
	)
	ss.MessageCount = 600
	s.stream.put(ss)
	res, err := s.AgentMessages(MessagesQuery{ID: "s1", Assemble: true})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(res.Assembled.ToolCalls[0].Arguments, "tool-secret") {
		t.Errorf("工具参数应脱敏: %s", res.Assembled.ToolCalls[0].Arguments)
	}
	if !strings.Contains(res.Assembled.Partial, "599") {
		t.Errorf("应说明丢掉的消息: %q", res.Assembled.Partial)
	}
}

func TestAgentMessagesFilterAndPage(t *testing.T) {
	s := newTestService(t)
	ws := &flow.WSSession{ID: "w1", URL: "wss://api.example.com/socket", Status: "open"}
	for i, d := range []string{`{"op":"ping"}`, `{"op":"sub","token":"ws-secret"}`, `{"op":"data"}`, `{"op":"data"}`} {
		dir := flow.WSClientToServer
		if i >= 2 {
			dir = flow.WSServerToClient
		}
		ws.Messages = append(ws.Messages, flow.WSMessage{FlowID: "w1", Direction: dir, Type: "text", Data: []byte(d), Timestamp: time.Now()})
	}
	ws.MessageCount = len(ws.Messages)
	s.ws.put(ws)
	res, err := s.AgentMessages(MessagesQuery{ID: "w1", Direction: flow.WSServerToClient, Limit: 1})
	if err != nil || res.Matched != 2 || len(res.Messages) != 1 || res.Messages[0].Index != 2 || res.NextOffset != 1 {
		t.Fatalf("方向过滤与分页 %+v, err=%v", res, err)
	}
	res, _ = s.AgentMessages(MessagesQuery{ID: "w1", Pattern: "token"})
	if res.Matched != 1 || strings.Contains(res.Messages[0].Data, "ws-secret") {
		t.Errorf("正则匹配脱敏后的文本，输出也脱敏: %+v", res.Messages)
	}
	if res, _ = s.AgentMessages(MessagesQuery{ID: "w1", Pattern: "ws-secret"}); res.Matched != 0 {
		t.Errorf("正则不应匹配到凭据原文")
	}
	if _, err := s.AgentMessages(MessagesQuery{ID: "w1", Assemble: true}); err == nil {
		t.Error("WebSocket 不能拼接 SSE")
	}
	putCompleted(s, "h1", time.Now())
	if _, err := s.AgentMessages(MessagesQuery{ID: "h1"}); err == nil || !strings.Contains(err.Error(), "get_session") {
		t.Errorf("普通 HTTP 会话应指向 get_session: %v", err)
	}
}

func TestAgentRulesRedacts(t *testing.T) {
	s := newTestService(t)
	rule := s.CreateRule(&InterceptRule{
		Name: "auth",
		Conditions: []InterceptCondition{
			{Type: "request_header", HeaderName: "Authorization", Operator: "equals", Value: "Bearer cond-secret"},
			{Type: "url_query", Operator: "contains", Value: "api_key=query-secret&page=1"},
			{Type: "url", Operator: "contains", Value: "access_token=bare-secret&page=1"},
			{Type: "url", Operator: "contains", Value: "/cb/token=path-secret"},
			{Type: "url", Operator: "equals", Value: "https://u:userinfo-secret@api.example.com/x"},
			{Type: "url", Operator: "contains", Value: "https://api.example.com/x?sig=full-secret"},
			{Type: "url", Operator: "contains", Value: "?token=lead-secret"},
			{Type: "url", Operator: "contains", Value: "/cb/token=hash-secret#x"},
			{Type: "url", Operator: "contains", Value: "/cb/token=mixed-secret?x=1"},
			{Type: "url", Operator: "contains", Value: "https://h/cb#access_token=frag-secret"},
		},
		Actions: []InterceptAction{
			{Type: "modify_headers", Parameters: map[string]any{"headers": map[string]any{"add": map[string]any{"Authorization": "Bearer action-secret"}}}},
			{Type: "auto_respond", Parameters: map[string]any{"response": map[string]any{"body": `{"token":"body-secret"}`, "status": 200.0}}},
		},
	})
	out := s.AgentRules(nil, false)
	text := mustJSON(t, out)
	if v, _ := out[0].Conditions[6].Value.(string); !regexp.MustCompile(`^\?token=\[REDACTED len=11 #[0-9a-f]+\]$`).MatchString(v) {
		t.Errorf("带 ? 的值只脱敏一次: %s", v)
	}
	for _, secret := range []string{"cond-secret", "query-secret", "bare-secret", "path-secret", "userinfo-secret", "full-secret", "lead-secret", "hash-secret", "mixed-secret", "frag-secret", "action-secret", "body-secret"} {
		if strings.Contains(text, secret) {
			t.Errorf("规则输出含 %s: %s", secret, text)
		}
	}
	if !strings.Contains(text, "page=1") || !strings.Contains(text, "/cb/token=[REDACTED") || !strings.Contains(text, `"status":200`) {
		t.Errorf("非凭据的参数应原样保留: %s", text)
	}
	if stored := mustJSON(t, s.Rules()); !strings.Contains(stored, "cond-secret") || !strings.Contains(stored, "body-secret") {
		t.Errorf("脱敏不应改到存储里的规则 %s: %s", rule.ID, stored)
	}
	if revealed := mustJSON(t, s.AgentRules(nil, true)); !strings.Contains(revealed, "action-secret") {
		t.Errorf("reveal 应输出原文")
	}
}

func TestAgentRulesSummarizesBodies(t *testing.T) {
	s := newTestService(t)
	long := strings.Repeat("x", 300) + "tail-secret"
	s.CreateRule(&InterceptRule{
		Name: "mock",
		Actions: []InterceptAction{
			{Type: "replace_body", Parameters: map[string]any{"body": long}},
			{Type: "modify_response_body", Parameters: map[string]any{"responseBodyReplacement": "short"}},
			{Type: "replace_body", Parameters: map[string]any{"body": `{"access_token":"json-secret", "n": {{count}}}`}},
			{Type: "modify_body", Parameters: map[string]any{"bodyReplacement": "user=a&password=form-secret"}},
			{Type: "auto_respond", Parameters: map[string]any{"response": map[string]any{"body": "access_token=nl-secret\n"}}},
			{Type: "replace_body", Parameters: map[string]any{"body": "line one\ntoken: text-secret\n"}},
		},
	})
	params := s.AgentRules(nil, false)[0].Actions
	got := params[0].Parameters["body"].(string)
	if strings.Contains(got, "tail-secret") || !strings.HasSuffix(got, fmt.Sprintf("[%d bytes in all]", len(long))) {
		t.Errorf("长正文应只留开头并注明原长: %q", got)
	}
	if short := params[1].Parameters["responseBodyReplacement"]; short != "short" {
		t.Errorf("短正文原样保留: %q", short)
	}
	if got := params[2].Parameters["body"].(string); strings.Contains(got, "json-secret") || !strings.Contains(got, "could not be redacted") {
		t.Errorf("解析不了的 JSON 只给长度: %q", got)
	}
	if got := params[3].Parameters["bodyReplacement"].(string); strings.Contains(got, "form-secret") || !strings.HasPrefix(got, "user=a&password=[REDACTED") {
		t.Errorf("表单按字段脱敏: %q", got)
	}
	if got := params[4].Parameters["response"].(map[string]any)["body"].(string); strings.Contains(got, "nl-secret") || !strings.HasPrefix(got, "access_token=[REDACTED") {
		t.Errorf("首尾带空白的表单同样脱敏: %q", got)
	}
	if got := params[5].Parameters["body"].(string); strings.Contains(got, "text-secret") || !strings.Contains(got, "names a credential field") {
		t.Errorf("提到敏感字段的文本只给长度: %q", got)
	}
}

// TestRedactedCopyCoversEveryCredential 给插件的副本里，URL、错误、有序头、尾部与正文的凭据都已替换。
func TestRedactedCopyCoversEveryCredential(t *testing.T) {
	f := newFlow("c1",
		withRequest(http.MethodPost, "https://api.example.com/?access_token=s-url"),
		withRequestHeader("Authorization", "Bearer s-header"),
		withRequestBody([]byte(`{"password":"s-body"}`)),
		withResponse(200, "application/json", []byte(`{"token":"s-resp"}`)),
		withError("dial https://api.example.com/?access_token=s-url failed"))
	f.Request.RawHeaders = [][2]string{{"authorization", "Bearer s-raw"}}
	f.Response.RawHeaders = [][2]string{{"Set-Cookie", "sid=s-cookie"}}
	f.Response.Trailer = map[string][]string{"Authorization": {"Bearer s-trailer"}}
	var notes []string
	c := redactedCopy(f, NewAgentRedactor(nil, false), &notes)
	if text := mustJSON(t, c); regexp.MustCompile(`s-(url|header|body|resp|raw|cookie|trailer)`).MatchString(text) {
		t.Errorf("副本里还有凭据: %s", text)
	}
	if !strings.Contains(f.Request.Header["Authorization"][0], "s-header") {
		t.Error("不应改到原会话")
	}
}

// recordingHooks 记下钩子拿到的对象，并改写请求头与正文。
type recordingHooks struct{ requests int }

func (h *recordingHooks) OnRequest(_ context.Context, f *flow.Flow) flow.Decision {
	h.requests++
	f.Request.Header["X-Added"] = []string{"1"}
	f.Request.Body = []byte(`{"qty":9}`)
	return flow.Decision{}
}
func (h *recordingHooks) OnResponse(_ context.Context, f *flow.Flow) flow.Decision {
	f.Response.Status = 418
	return flow.Decision{}
}
func (h *recordingHooks) OnWebSocketMessage(_ context.Context, m *flow.WSMessage) flow.Decision {
	m.Data = []byte("changed")
	return flow.Decision{}
}
func (h *recordingHooks) OnStreamMessage(context.Context, *flow.StreamMessage) flow.Decision {
	return flow.Decision{}
}

func TestTestPluginLeavesStoreUntouched(t *testing.T) {
	s := newTestService(t)
	putCompleted(s, "f1", time.Now(), withRequest(http.MethodPost, "https://api.example.com/v1/orders"),
		withRequestBody([]byte(`{"qty":1}`)), withResponse(200, "application/json", []byte(`{}`)))
	res, err := s.TestPlugin(context.Background(), PluginTestQuery{ID: "f1"}, &recordingHooks{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Phases) != 2 || res.Phases[0].Decision != "continue" || res.Phases[1].Phase != "response" {
		t.Fatalf("处置 %+v", res.Phases)
	}
	if len(res.Changes.Request.Headers) != 1 || res.Changes.Request.Body == nil || res.Changes.Response == nil || len(res.Changes.Response.Line) != 1 {
		t.Errorf("改动 %+v", res.Changes)
	}
	stored, _ := s.sessions.get("f1")
	if stored.Response.Status != 200 || len(stored.Request.Header["X-Added"]) != 0 || string(stored.Request.Body) != `{"qty":1}` {
		t.Errorf("存储里的会话被改了: %+v", stored)
	}

	ws := &flow.WSSession{ID: "w1", URL: "wss://api.example.com/socket", Status: "open",
		Messages: []flow.WSMessage{{FlowID: "w1", Direction: flow.WSClientToServer, Type: "text", Data: []byte("orig"), Timestamp: time.Now()}}}
	s.ws.put(ws)
	i := 0
	res, err = s.TestPlugin(context.Background(), PluginTestQuery{ID: "w1", Message: &i}, &recordingHooks{})
	if err != nil || res.Message == nil || !res.Message.Changed || res.Message.Before != "orig" || res.Message.After != "changed" {
		t.Fatalf("消息试运行 %+v, err=%v", res, err)
	}
	if got, _ := s.ws.get("w1"); string(got.Messages[0].Data) != "orig" {
		t.Errorf("存储里的消息被改了: %q", got.Messages[0].Data)
	}
	i = 5
	if _, err := s.TestPlugin(context.Background(), PluginTestQuery{ID: "w1", Message: &i}, &recordingHooks{}); err == nil {
		t.Error("越界的消息序号应报错")
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Socket.IO 的包在 JSON 前带数字前缀（连接包 40、事件包 42、命名空间、确认号），前缀保留，JSON 部分脱敏。
func TestAgentMessagesRedactSocketIOPackets(t *testing.T) {
	s := newTestService(t)
	cut := `42["upload",{"token":"cut-secret","data":"`
	ws := &flow.WSSession{ID: "w", URL: "wss://api.example.com/socket.io/?EIO=4&transport=websocket", Status: "open"}
	for _, d := range []string{
		`40{"token":"eyJhbGciOiJIUzI1NiJ9.jwt-secret"}`,
		`42["auth",{"password":"hunter2"}]`,
		`40/admin,{"token":"ns-secret"}`,
		`421["reply",{"apiKey":"ack-secret"}]`,
		cut,
		`2`,
		`2024[report] ready`,
	} {
		ws.Messages = append(ws.Messages, flow.WSMessage{Direction: flow.WSClientToServer, Type: "text", Data: []byte(d), Timestamp: time.Now()})
	}
	ws.Messages[4].Size = int64(len(cut)) + 100
	// 二进制帧不认 Socket.IO 前缀：恰以 "0{" 开头的 protobuf 仍按二进制给出，而不是当成解析失败的 JSON 扣下。
	ws.Messages = append(ws.Messages, flow.WSMessage{Direction: flow.WSServerToClient, Type: "binary", Data: []byte{'0', '{', 0x08, 0x96, 0x01}, Timestamp: time.Now()})
	ws.MessageCount = len(ws.Messages)
	s.ws.put(ws)
	res, err := s.AgentMessages(MessagesQuery{ID: "w"})
	if err != nil || len(res.Messages) != 8 {
		t.Fatalf("%+v %v", res, err)
	}
	got := res.Messages
	for _, m := range got {
		for _, secret := range []string{"jwt-secret", "hunter2", "ns-secret", "ack-secret", "cut-secret"} {
			if strings.Contains(m.Data, secret) {
				t.Errorf("凭据交给了 AI 助手: %+v", m)
			}
		}
	}
	for i, prefix := range []string{`40{"token":"`, `42["auth",{"password":"`, `40/admin,{"token":"`, `421["reply",{"apiKey":"`} {
		if !strings.HasPrefix(got[i].Data, prefix) || !strings.Contains(got[i].Data, "REDACTED") {
			t.Errorf("第 %d 条应保留前缀并脱敏: %q", i, got[i].Data)
		}
	}
	if got[4].Withheld == "" || got[4].Data != "" {
		t.Errorf("截断的 Socket.IO 包应扣下: %+v", got[4])
	}
	if got[5].Data != "2" || got[6].Data != "2024[report] ready" {
		t.Errorf("不带 JSON 的包与普通文本应原样给出: %+v %+v", got[5], got[6])
	}
	if !got[7].Binary || got[7].Withheld != "" {
		t.Errorf("二进制帧应按二进制给出: %+v", got[7])
	}
}

// TestAgentMessagesNoHexOfJSON 截在半个字符处的文本、二进制帧里的 JSON 不按二进制给出十六进制，凭据不会原样出现。
func TestAgentMessagesNoHexOfJSON(t *testing.T) {
	s := newTestService(t)
	cut := []byte(`{"token":"cut-secret","note":"é`)
	cut = cut[:len(cut)-1] // 留在 é 的第一个字节上
	ws := &flow.WSSession{ID: "w", URL: "wss://api.example.com/socket", Status: "closed", Messages: []flow.WSMessage{
		{Direction: flow.WSClientToServer, Type: "text", Data: cut, Size: int64(len(cut)) + 100},
		{Direction: flow.WSClientToServer, Type: "binary", Data: []byte(`{"token":"bin-secret"}`)},
		{Direction: flow.WSClientToServer, Type: "text", Data: []byte("plain é")[:7], Size: 50},
	}}
	ws.MessageCount = len(ws.Messages)
	s.ws.put(ws)
	res, err := s.AgentMessages(MessagesQuery{ID: "w"})
	if err != nil || len(res.Messages) != 3 {
		t.Fatalf("%+v %v", res, err)
	}
	got := res.Messages
	for _, secret := range []string{"cut-secret", "bin-secret"} {
		for _, m := range got {
			if strings.Contains(m.Data, secret) || strings.Contains(m.Data, hex.EncodeToString([]byte(secret))[:8]) {
				t.Errorf("凭据出现在消息里: %+v", m)
			}
		}
	}
	if got[0].Binary || got[0].Withheld == "" {
		t.Errorf("截断的 JSON 应扣下: %+v", got[0])
	}
	if got[1].Binary || !strings.Contains(got[1].Data, "REDACTED") {
		t.Errorf("二进制帧里的 JSON 应脱敏后给出: %+v", got[1])
	}
	if got[2].Binary || got[2].Data != "plain " {
		t.Errorf("截在半个字符处的文本应去掉半个字符后给出: %+v", got[2])
	}
}
