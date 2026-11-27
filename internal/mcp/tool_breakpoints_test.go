// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package mcp

import (
	"context"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mintfog/sniffy/internal/flow"
	"github.com/mintfog/sniffy/internal/pipeline"
)

type bpFixture struct {
	pipe *pipeline.Pipeline
	bp   *pipeline.BreakpointManager
	s    *Server
}

func newBreakpointFixture(t *testing.T, access Access) bpFixture {
	t.Helper()
	setWaitRescan(t, 10*time.Millisecond)
	pipe := pipeline.New(nil, nil)
	s := New(Options{Service: newTestService(t), Version: "1.2.3", Access: access, Breakpoints: pipe.Breakpoints()})
	return bpFixture{pipe: pipe, bp: pipe.Breakpoints(), s: s}
}

const bpSecret = "Bearer bp-secret-4711"

// pausedFlow 是在管道里跑着的一个 flow，done 在它放行或阻断后收到处置。
type pausedFlow struct {
	f    *flow.Flow
	done chan flow.Decision
}

// sendRequest 让一个请求经过请求阶段，命中断点时在后台挂着。
func (fx bpFixture) sendRequest(rawURL string) pausedFlow {
	f := flow.New(flow.ProtoHTTPS)
	f.Request = &flow.Request{
		Method: http.MethodGet, URL: rawURL, Host: "api.example.com",
		Header:     map[string][]string{"Authorization": {bpSecret}, "X-Drop": {"1"}, "Accept": {"*/*", "text/html"}},
		RawHeaders: [][2]string{{"Host", "api.example.com"}, {"Authorization", bpSecret}, {"X-Drop", "1"}, {"Accept", "*/*"}, {"Accept", "text/html"}},
	}
	p := pausedFlow{f: f, done: make(chan flow.Decision, 1)}
	go func() { p.done <- fx.pipe.OnRequest(context.Background(), f) }()
	return p
}

// sendResponse 让一个已有响应的 flow 经过响应阶段，tweak 在进入管道前改动它。
func (fx bpFixture) sendResponse(rawURL string, tweak ...func(*flow.Flow)) pausedFlow {
	f := flow.New(flow.ProtoHTTPS)
	f.Request = &flow.Request{Method: http.MethodGet, URL: rawURL, Host: "api.example.com", Header: map[string][]string{}}
	f.Response = &flow.Response{
		Status: http.StatusOK, StatusText: "200 OK", Body: []byte(`{"ok":true}`),
		Header:     map[string][]string{"Content-Type": {"application/json"}, "Set-Cookie": {"sid=bp-secret-4711"}},
		RawHeaders: [][2]string{{"Content-Type", "application/json"}, {"Set-Cookie", "sid=bp-secret-4711"}},
	}
	for _, fn := range tweak {
		fn(f)
	}
	p := pausedFlow{f: f, done: make(chan flow.Decision, 1)}
	go func() { p.done <- fx.pipe.OnResponse(context.Background(), f) }()
	return p
}

func (p pausedFlow) finished(t *testing.T) flow.Decision {
	t.Helper()
	select {
	case d := <-p.done:
		return d
	case <-time.After(5 * time.Second):
		t.Fatal("flow 没有放行")
		return flow.Decision{}
	}
}

func (p pausedFlow) stillPaused(t *testing.T) {
	t.Helper()
	select {
	case <-p.done:
		t.Fatal("flow 不应放行")
	case <-time.After(20 * time.Millisecond):
	}
}

func (fx bpFixture) waitPaused(t *testing.T) *pipeline.BreakpointFlow {
	t.Helper()
	waitFor(t, "flow 暂停", func() bool { return len(fx.bp.List()) > 0 })
	return fx.bp.List()[0]
}

func addBreakpoint(t *testing.T, cs *sdk.ClientSession, args map[string]any) breakpointRow {
	t.Helper()
	text, res := call(t, cs, "add_breakpoint", args)
	if res.IsError {
		t.Fatalf("add_breakpoint: %s", text)
	}
	return structured[addBreakpointOutput](t, res).Breakpoint
}

// TestBreakpointPauseEditContinue 建断点、等到暂停、改了再放行；once 的断点只停一次。
func TestBreakpointPauseEditContinue(t *testing.T) {
	fx := newBreakpointFixture(t, Access{Modify: true})
	cs := connect(t, fx.s, "")
	rule := addBreakpoint(t, cs, map[string]any{"url": "https://api.example.com/orders"})
	if !rule.Once || !rule.Temporary || rule.Phase != phaseRequest || rule.CreatedBy != "mcp:test" || time.Until(rule.ExpiresAt) > 5*time.Minute {
		t.Fatalf("断点 %+v", rule)
	}
	p := fx.sendRequest("https://api.example.com/orders?page=1")
	text := mustCall(t, cs, "wait_for_breakpoint", map[string]any{"breakpointId": rule.ID, "timeoutSeconds": 5})
	for _, want := range []string{"Paused flow " + p.f.ID + " before its request was sent, by breakpoint " + rule.ID, "continues unedited at", "Authorization: Bearer [REDACTED"} {
		if !strings.Contains(text, want) {
			t.Errorf("等到的暂停缺少 %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "bp-secret-4711") {
		t.Errorf("凭据没有脱敏:\n%s", text)
	}
	if strings.Index(text, "Authorization") > strings.Index(text, "X-Drop") {
		t.Errorf("头部不是线上顺序:\n%s", text)
	}

	_, res := call(t, cs, "resolve_breakpoint", map[string]any{"id": p.f.ID, "action": "continue", "request": map[string]any{
		"method": "POST", "setHeaders": map[string]any{"accept": "application/json", "X-New": "1"}, "removeHeaders": []string{"x-drop"}, "body": `{"n":2}`,
	}})
	if out := structured[resolveBreakpointOutput](t, res); res.IsError || !out.Edited {
		t.Fatalf("放行 %+v", out)
	}
	if d := p.finished(t); d.Kind == flow.Abort {
		t.Fatalf("处置 %+v", d)
	}
	r := p.f.Request
	wantHeaders := [][2]string{{"Host", "api.example.com"}, {"Authorization", bpSecret}, {"Accept", "application/json"}, {"X-New", "1"}}
	if r.Method != http.MethodPost || string(r.Body) != `{"n":2}` || !slices.Equal(r.RawHeaders, wantHeaders) {
		t.Errorf("改后的请求 %s %q %v", r.Method, r.Body, r.RawHeaders)
	}

	again := fx.sendRequest("https://api.example.com/orders")
	if d := again.finished(t); d.Kind == flow.Abort {
		t.Errorf("第二个请求 %+v", d)
	}
}

// TestBreakpointResponseEdits 停在响应阶段时改状态码、头部与正文。
func TestBreakpointResponseEdits(t *testing.T) {
	fx := newBreakpointFixture(t, Access{Modify: true})
	cs := connect(t, fx.s, "")
	addBreakpoint(t, cs, map[string]any{"url": "api.example.com", "phase": "response"})
	p := fx.sendResponse("https://api.example.com/x")
	if text := mustCall(t, cs, "wait_for_breakpoint", map[string]any{"url": "example.com/x", "timeoutSeconds": 5}); !strings.Contains(text, "after its response arrived") || strings.Contains(text, "bp-secret-4711") {
		t.Fatalf("等到的暂停:\n%s", text)
	}
	if text, res := call(t, cs, "resolve_breakpoint", map[string]any{"id": p.f.ID, "action": "continue", "request": map[string]any{"method": "POST"}}); !res.IsError || !strings.Contains(text, "already sent") {
		t.Errorf("响应阶段改请求: %s", text)
	}
	mustCall(t, cs, "resolve_breakpoint", map[string]any{"id": p.f.ID, "action": "continue", "response": map[string]any{
		"status": 503, "setHeaders": map[string]any{"Retry-After": "5"}, "removeHeaders": []string{"Set-Cookie"}, "body": "down",
	}})
	p.finished(t)
	res := p.f.Response
	if res.Status != 503 || string(res.Body) != "down" || !slices.Equal(res.RawHeaders, [][2]string{{"Content-Type", "application/json"}, {"Retry-After", "5"}}) {
		t.Errorf("改后的响应 %d %q %v", res.Status, res.Body, res.RawHeaders)
	}
}

// TestResolveRejectsBadEdits 不合规的编辑报错，flow 仍然暂停。
func TestResolveRejectsBadEdits(t *testing.T) {
	fx := newBreakpointFixture(t, Access{Modify: true})
	cs := connect(t, fx.s, "")
	addBreakpoint(t, cs, map[string]any{"url": "api.example.com"})
	p := fx.sendRequest("https://api.example.com/x")
	paused := fx.waitPaused(t)
	for _, c := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"response": map[string]any{"status": 500}}, "response hasn't arrived"},
		{map[string]any{"request": map[string]any{"setHeaders": map[string]any{"Authorization": "Bearer [REDACTED len=21 #abc123]"}}}, "redacted value"},
		{map[string]any{"request": map[string]any{"url": "https://api.example.com/?token=[REDACTED len=3 #abc123]"}}, "redacted value"},
		{map[string]any{"request": map[string]any{"body": `{"token":"[REDACTED len=3 #abc123]"}`}}, "redacted value"},
		{map[string]any{"request": map[string]any{"setHeaders": map[string]any{"X-A": "1"}, "removeHeaders": []string{"x-a"}}}, "both set and removed"},
		{map[string]any{"request": map[string]any{"setHeaders": map[string]any{"X-A": "1", "x-a": "2"}}}, "twice"},
		{map[string]any{"request": map[string]any{"removeHeaders": []string{"Host"}}}, "can't be removed"},
		{map[string]any{"request": map[string]any{"setHeaders": map[string]any{"X-A": "1\r\nX-B: 2"}}}, "line break"},
		{map[string]any{"request": map[string]any{"method": "GET /admin"}}, "not a valid HTTP method"},
		{map[string]any{"request": map[string]any{"url": "/relative"}}, "absolute URL"},
		{map[string]any{"action": "abort", "request": map[string]any{"method": "POST"}}, "only with action continue"},
	} {
		args := map[string]any{"id": paused.ID, "action": "continue"}
		for k, v := range c.args {
			args[k] = v
		}
		if text, res := call(t, cs, "resolve_breakpoint", args); !res.IsError || !strings.Contains(text, c.want) {
			t.Errorf("%v: %s", c.args, text)
		}
	}
	p.stillPaused(t)
	if text, res := call(t, cs, "resolve_breakpoint", map[string]any{"id": "gone", "action": "continue"}); !res.IsError || !strings.Contains(text, "not paused") {
		t.Errorf("不存在的暂停: %s", text)
	}
	mustCall(t, cs, "resolve_breakpoint", map[string]any{"id": paused.ID, "action": "continue"})
	p.finished(t)
}

// TestResolveAbortConfirms 阻断要用户答应；续期把自动放行往后推。
func TestResolveAbortConfirms(t *testing.T) {
	fx := newBreakpointFixture(t, Access{Modify: true})
	addBreakpoint(t, connect(t, fx.s, ""), map[string]any{"url": "api.example.com"})
	p := fx.sendRequest("https://api.example.com/x")
	paused := fx.waitPaused(t)

	_, res := call(t, connect(t, fx.s, ""), "resolve_breakpoint", map[string]any{"id": paused.ID, "action": "extend"})
	if out := structured[resolveBreakpointOutput](t, res); !out.ContinuesAt.After(paused.PausedUntil) {
		t.Errorf("续期后 %v，原来 %v", out.ContinuesAt, paused.PausedUntil)
	}
	for _, action := range []string{"decline", "accept"} {
		a := &answering{action: action}
		text, res := call(t, connectWith(t, fx.s, "", a.options()), "resolve_breakpoint", map[string]any{"id": paused.ID, "action": "abort"})
		if a.asked.Load() != 1 || res.IsError == (action == "accept") || !strings.Contains(a.last.Load().(string), "https://api.example.com/x") {
			t.Fatalf("%s: %s，问了 %d 次", action, text, a.asked.Load())
		}
		if action == "decline" {
			p.stillPaused(t)
		}
	}
	if d := p.finished(t); d.Kind != flow.Abort {
		t.Errorf("处置 %+v", d)
	}
}

// TestUserBreakpointsReadOnly 用户在 Sniffy 里设的断点与它暂停的 flow 对 MCP 只读，允许管理全部后可以处置。
func TestUserBreakpointsReadOnly(t *testing.T) {
	fx := newBreakpointFixture(t, Access{Modify: true})
	cs := connect(t, fx.s, "")
	rule := fx.bp.AddRule("api.example.com", true, false)
	p := fx.sendRequest("https://api.example.com/x")
	paused := fx.waitPaused(t)
	for tool, args := range map[string]map[string]any{
		"delete_breakpoint":  {"id": rule.ID},
		"resolve_breakpoint": {"id": paused.ID, "action": "continue"},
	} {
		if text, res := call(t, cs, tool, args); !res.IsError || !strings.Contains(text, "read-only to MCP") {
			t.Errorf("%s: %s", tool, text)
		}
	}
	p.stillPaused(t)
	_, res := call(t, cs, "list_breakpoints", nil)
	if out := structured[listBreakpointsOutput](t, res); len(out.Breakpoints) != 1 || out.Breakpoints[0].Temporary || len(out.Paused) != 1 || out.Paused[0].BreakpointID != rule.ID {
		t.Errorf("断点列表 %+v", out)
	}
	fx.s.SetAccess(Access{Modify: true, ManageAll: true})
	mustCall(t, cs, "resolve_breakpoint", map[string]any{"id": paused.ID, "action": "continue"})
	p.finished(t)
	mustCall(t, cs, "delete_breakpoint", map[string]any{"id": rule.ID})
	if len(fx.bp.ListRules()) != 0 {
		t.Errorf("断点应已删除: %+v", fx.bp.ListRules())
	}
}

// TestBreakpointOwnershipOutlivesRule 断点到期删除后，它暂停的 flow 仍归 MCP 处置。
func TestBreakpointOwnershipOutlivesRule(t *testing.T) {
	fx := newBreakpointFixture(t, Access{Modify: true})
	cs := connect(t, fx.s, "")
	rule := addBreakpoint(t, cs, map[string]any{"url": "api.example.com"})
	p := fx.sendRequest("https://api.example.com/x")
	paused := fx.waitPaused(t)
	mustCall(t, cs, "delete_breakpoint", map[string]any{"id": rule.ID})
	// 再建一条会清理已无引用的记录，暂停中的 flow 仍引用着它。
	addBreakpoint(t, cs, map[string]any{"url": "other.example.com"})
	mustCall(t, cs, "resolve_breakpoint", map[string]any{"id": paused.ID, "action": "continue"})
	p.finished(t)
}

// TestBreakpointsEndWithSocketSession 经 socket 建的断点在客户端断开时删除；无状态会话建的只靠 TTL。
func TestBreakpointsEndWithSocketSession(t *testing.T) {
	fx := newBreakpointFixture(t, Access{Modify: true})
	l, err := fx.s.ListenSocket(filepath.Join(t.TempDir(), "sniffy", "mcp.sock"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(l.Close)
	viaSocket := dialSocket(t, l.path, "")
	mine := addBreakpoint(t, viaSocket, map[string]any{"url": "a.example.com"})
	other := connect(t, fx.s, "")
	kept := addBreakpoint(t, other, map[string]any{"url": "b.example.com"})
	fx.s.bpOwners.mu.Lock()
	keptSession := fx.s.bpOwners.rules[kept.ID]
	fx.s.bpOwners.mu.Unlock()
	if keptSession != nil {
		t.Error("无状态会话建的断点不应留着会话的引用")
	}
	held, other2 := fx.sendRequest("https://a.example.com/x"), fx.sendRequest("https://b.example.com/x")
	waitFor(t, "两个 flow 暂停", func() bool { return len(fx.bp.List()) == 2 })
	_ = viaSocket.Close()
	waitFor(t, "socket 会话建的断点被删除", func() bool { return len(fx.bp.ListRules()) == 1 })
	if got := fx.bp.ListRules()[0].ID; got != kept.ID || got == mine.ID {
		t.Errorf("留下的断点 %s", got)
	}
	if d := held.finished(t); d.Kind == flow.Abort {
		t.Errorf("断开后 socket 会话的断点暂停的 flow 应原样放行: %+v", d)
	}
	other2.stillPaused(t)
}

// TestPausedBodyHints 暂停中的正文读不了，预览截断时提示调大 bodyMaxBytes；流式响应不能改成无体状态码。
func TestPausedBodyHints(t *testing.T) {
	fx := newBreakpointFixture(t, Access{Modify: true})
	cs := connect(t, fx.s, "")
	addBreakpoint(t, cs, map[string]any{"url": "api.example.com", "phase": "response"})
	fx.sendResponse("https://api.example.com/x", func(f *flow.Flow) {
		f.Response.Body = []byte(strings.Repeat("a", 4096))
		f.Response.Header["Content-Type"] = []string{"text/plain"}
		f.Metadata["stream"] = flow.StreamSSE
	})
	text := mustCall(t, cs, "wait_for_breakpoint", map[string]any{"timeoutSeconds": 5, "bodyMaxBytes": 1024})
	if !strings.Contains(text, "raise bodyMaxBytes") || strings.Contains(text, "read_body side=") {
		t.Errorf("暂停中的正文提示: %s", text)
	}
	text, res := call(t, cs, "resolve_breakpoint", map[string]any{"id": fx.waitPaused(t).ID, "action": "continue", "response": map[string]any{"status": 204}})
	if !res.IsError || !strings.Contains(text, "can't become one without a body") {
		t.Errorf("流式响应改 204: %s", text)
	}
}

// TestWaitForBreakpointExplains 断点不存在时报错，等不到时说明原因，用过的 once 断点点明已停用。
func TestWaitForBreakpointExplains(t *testing.T) {
	fx := newBreakpointFixture(t, Access{Modify: true})
	cs := connect(t, fx.s, "")
	if text, res := call(t, cs, "wait_for_breakpoint", map[string]any{"breakpointId": "bp-missing"}); !res.IsError || !strings.Contains(text, "not found") {
		t.Errorf("不存在的断点: %s", text)
	}
	rule := addBreakpoint(t, cs, map[string]any{"url": "api.example.com"})
	if text := mustCall(t, cs, "wait_for_breakpoint", map[string]any{"breakpointId": rule.ID, "timeoutSeconds": 1}); !strings.Contains(text, "No matching flow paused within 1s") {
		t.Errorf("等不到: %s", text)
	}
	p := fx.sendRequest("https://api.example.com/x")
	mustCall(t, cs, "resolve_breakpoint", map[string]any{"id": fx.waitPaused(t).ID, "action": "continue"})
	p.finished(t)
	if text := mustCall(t, cs, "wait_for_breakpoint", map[string]any{"breakpointId": rule.ID, "timeoutSeconds": 1}); !strings.Contains(text, "is disabled") {
		t.Errorf("用过的断点: %s", text)
	}
}

// TestWaitForBreakpointFilters 按断点或 URL 只等对应的暂停，并说明还有几个暂停着。
func TestWaitForBreakpointFilters(t *testing.T) {
	fx := newBreakpointFixture(t, Access{Modify: true})
	cs := connect(t, fx.s, "")
	addBreakpoint(t, cs, map[string]any{"url": "a.example.com", "once": false})
	b := addBreakpoint(t, cs, map[string]any{"url": "b.example.com"})
	first, second := fx.sendRequest("https://a.example.com/1"), fx.sendRequest("https://a.example.com/2")
	waitFor(t, "两个 flow 暂停", func() bool { return len(fx.bp.List()) == 2 })
	other := fx.sendRequest("https://b.example.com/x")
	if text := mustCall(t, cs, "wait_for_breakpoint", map[string]any{"breakpointId": b.ID, "timeoutSeconds": 5}); !strings.Contains(text, "Paused flow "+other.f.ID) {
		t.Errorf("按断点等:\n%s", text)
	}
	if text := mustCall(t, cs, "wait_for_breakpoint", map[string]any{"url": "a.example.com"}); !strings.Contains(text, "1 more matching flows are paused") {
		t.Errorf("按 URL 等:\n%s", text)
	}
	for _, p := range []pausedFlow{first, second, other} {
		mustCall(t, cs, "resolve_breakpoint", map[string]any{"id": p.f.ID, "action": "continue"})
		p.finished(t)
	}
}

// TestWaitForBreakpointURLRedacted 按 URL 等待看的是脱敏后的 URL：凭据的前缀等不到，占位能等到。
func TestWaitForBreakpointURLRedacted(t *testing.T) {
	fx := newBreakpointFixture(t, Access{Modify: true})
	cs := connect(t, fx.s, "")
	addBreakpoint(t, cs, map[string]any{"url": "a.example.com"})
	p := fx.sendRequest("https://a.example.com/x?access_token=wait-secret-7")
	fx.waitPaused(t)
	if text := mustCall(t, cs, "wait_for_breakpoint", map[string]any{"url": "access_token=wait-sec", "timeoutSeconds": 1}); strings.Contains(text, "Paused flow") {
		t.Errorf("凭据的前缀不应匹配:\n%s", text)
	}
	if text := mustCall(t, cs, "wait_for_breakpoint", map[string]any{"url": "access_token=[REDACTED", "timeoutSeconds": 1}); !strings.Contains(text, "Paused flow "+p.f.ID) {
		t.Errorf("占位应匹配:\n%s", text)
	}
	mustCall(t, cs, "resolve_breakpoint", map[string]any{"id": p.f.ID, "action": "continue"})
	p.finished(t)
}

// TestBreakpointAuditRedacts 审计里的 URL 与头值脱敏，正文只记长度。
func TestBreakpointAuditRedacts(t *testing.T) {
	fx := newBreakpointFixture(t, Access{Modify: true})
	cs := connect(t, fx.s, "")
	addBreakpoint(t, cs, map[string]any{"url": "https://api.example.com/*?access_token=audit-secret-5"})
	p := fx.sendRequest("https://api.example.com/x?access_token=audit-secret-5")
	mustCall(t, cs, "resolve_breakpoint", map[string]any{"id": fx.waitPaused(t).ID, "action": "continue", "request": map[string]any{
		"setHeaders": map[string]any{"Authorization": "Bearer audit-secret-5"}, "body": "audit-secret-5",
	}})
	p.finished(t)
	got := fx.s.Activity()
	if len(got) != 2 {
		t.Fatalf("审计 %+v", got)
	}
	for _, e := range got {
		if strings.Contains(e.Args, "audit-secret-5") || e.Result != AuditOK || len(e.Objects) != 1 {
			t.Errorf("审计条目 %+v", e)
		}
	}
	if !strings.Contains(got[0].Args, `"bodyBytes":14`) {
		t.Errorf("放行的审计参数 %s", got[0].Args)
	}
}
