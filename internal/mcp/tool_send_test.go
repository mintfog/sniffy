// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package mcp

import (
	"bytes"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/mintfog/sniffy/internal/flow"
	"github.com/mintfog/sniffy/internal/service"
)

const sendSecret = "Bearer send-secret-31"

// fakeSender 记下收到的请求，并像构造器那样把它记成一条马上完成的会话。
type fakeSender struct {
	svc   *service.Service
	mu    sync.Mutex
	specs []flow.RequestSpec
}

func (f *fakeSender) send(spec flow.RequestSpec) (string, error) {
	f.mu.Lock()
	f.specs = append(f.specs, spec)
	f.mu.Unlock()
	nf := flow.New(flow.ProtoHTTPS)
	nf.Request = &flow.Request{Method: spec.Method, URL: spec.URL, Header: map[string][]string{}, RawHeaders: spec.Headers}
	nf.Response = &flow.Response{Status: http.StatusOK, Header: map[string][]string{}}
	nf.State = flow.StateCompleted
	f.svc.ImportFlowCompleted(nf)
	return nf.ID, nil
}

func (f *fakeSender) last(t *testing.T) flow.RequestSpec {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.specs) == 0 {
		t.Fatal("没有发出请求")
	}
	return f.specs[len(f.specs)-1]
}

func newSendServer(t *testing.T, access Access) (*Server, *fakeSender) {
	t.Helper()
	svc := newTestService(t)
	fs := &fakeSender{svc: svc}
	return New(Options{Service: svc, Version: "1.2.3", Access: access, SendRequest: fs.send}), fs
}

// capturedLogin 是一条带凭据的抓包会话，头部顺序与查询串的写法都要原样保留。
func capturedLogin(svc *service.Service) *flow.Flow {
	return addFlow(svc, "login", "https://api.example.com/v1/me?sig=a%2Fb&page=1&page=2", func(f *flow.Flow) {
		f.Request.Method = http.MethodPost
		f.Request.Host = "api.example.com"
		f.Request.Body = []byte(`{"user":"kia"}`)
		f.Request.Header = map[string][]string{"Authorization": {sendSecret}, "X-Drop": {"1"}, "Accept": {"*/*"}}
		f.Request.RawHeaders = [][2]string{{"Host", "api.example.com"}, {"Authorization", sendSecret}, {"X-Drop", "1"}, {"Accept", "*/*"}}
	})
}

// TestSendRequestFromSession 以会话为蓝本时头部、凭据与正文取存储里的原文，覆盖项叠加在上面，
// 没改到的查询参数保持原来的顺序与编码。
func TestSendRequestFromSession(t *testing.T) {
	s, fs := newSendServer(t, Access{Network: true})
	capturedLogin(s.svc)
	cs := connect(t, s, "")
	text := mustCall(t, cs, "send_request", map[string]any{
		"fromSession": "login", "setHeaders": map[string]any{"X-Trace": "on"}, "removeHeaders": []any{"x-drop"},
		"setQuery": map[string]any{"page": "3", "lang": "zh CN"}, "removeQuery": []any{"missing"},
	})
	spec := fs.last(t)
	want := [][2]string{{"Host", "api.example.com"}, {"Authorization", sendSecret}, {"Accept", "*/*"}, {"X-Trace", "on"}}
	if !slices.Equal(spec.Headers, want) || spec.Method != http.MethodPost || spec.Body != `{"user":"kia"}` || spec.FromID != "login" {
		t.Errorf("请求 %+v", spec)
	}
	if spec.URL != "https://api.example.com/v1/me?sig=a%2Fb&page=3&lang=zh+CN" {
		t.Errorf("URL %s", spec.URL)
	}
	if spec.SentBy != "mcp:test" || !spec.ViaPipeline {
		t.Errorf("来源 %q，经管道 %v", spec.SentBy, spec.ViaPipeline)
	}
	if !strings.Contains(text, "Sent as session") || strings.Contains(text, "send-secret-31") {
		t.Errorf("输出:\n%s", text)
	}
	for _, e := range s.Activity() {
		if strings.Contains(e.Args, "send-secret-31") || len(e.Objects) != 1 {
			t.Errorf("审计 %+v", e)
		}
	}
}

// TestSendRequestFromSessionBodyNotKept 蓝本的请求体当初边读边发、没有保存时，不能把空正文当原文发出去；
// 自己给了 body 的照常发。
func TestSendRequestFromSessionBodyNotKept(t *testing.T) {
	s, fs := newSendServer(t, Access{Network: true})
	addFlow(s.svc, "upload", "https://api.example.com/upload", func(f *flow.Flow) {
		req, err := http.NewRequest(http.MethodPost, f.Request.URL, bytes.NewReader(make([]byte, 16<<20+1)))
		if err != nil {
			t.Fatal(err)
		}
		built, err := flow.BuildRequestFlow(req, flow.ProtoHTTPS)
		if err != nil {
			t.Fatal(err)
		}
		f.Request = built.Request
	})
	cs := connect(t, s, "")
	text, res := call(t, cs, "send_request", map[string]any{"fromSession": "upload"})
	if !res.IsError || !strings.Contains(text, "streamed through without being kept") {
		t.Fatalf("应拒绝发送并说明原因:\n%s", text)
	}
	fs.mu.Lock()
	sent := len(fs.specs)
	fs.mu.Unlock()
	if sent != 0 {
		t.Fatalf("不应发出请求，实际发了 %d 个", sent)
	}
	mustCall(t, cs, "send_request", map[string]any{"fromSession": "upload", "body": "replacement"})
	if spec := fs.last(t); spec.Body != "replacement" || spec.FromID != "upload" {
		t.Errorf("给了 body 时应照常发送: %+v", spec)
	}
}

// TestSendRequestHostFollowsURL 会话蓝本换了 URL 时 Host 跟着换，除非 setHeaders 自己给了 Host；
// 不用蓝本时自己写的 Host 原样发。
func TestSendRequestHostFollowsURL(t *testing.T) {
	s, fs := newSendServer(t, Access{Network: true})
	capturedLogin(s.svc)
	cs := connectWith(t, s, "", (&answering{action: "accept"}).options())
	host := func() string {
		for _, kv := range fs.last(t).Headers {
			if kv[0] == "Host" {
				return kv[1]
			}
		}
		return ""
	}
	mustCall(t, cs, "send_request", map[string]any{"fromSession": "login", "url": "https://staging.example.com/v1/me"})
	if host() != "staging.example.com" {
		t.Errorf("换了 URL 后 Host 是 %q", host())
	}
	mustCall(t, cs, "send_request", map[string]any{"fromSession": "login", "url": "https://10.0.0.5/v1/me", "setHeaders": map[string]any{"host": "api.example.com"}})
	if got := fs.last(t).Headers[0]; got != [2]string{"Host", "api.example.com"} {
		t.Errorf("setHeaders 给的 Host 被改成 %v", got)
	}
	mustCall(t, cs, "send_request", map[string]any{"url": "http://127.0.0.1:8080/", "headers": []any{map[string]any{"name": "Host", "value": "app.local"}}})
	if host() != "app.local" {
		t.Errorf("自己写的 Host 被改成 %q", host())
	}
}

// TestSendRequestConfirmsNewServer 会话蓝本换到别的源时不论方法都先问，确认文字指出凭据原来属于哪里；
// 客户端没法确认时不发。只改路径与查询的不问。
func TestSendRequestConfirmsNewServer(t *testing.T) {
	s, fs := newSendServer(t, Access{Network: true})
	addFlow(s.svc, "page", "https://api.example.com/v1/me", withRequestHeader("Authorization", sendSecret))
	for _, c := range []struct {
		url    string
		action string // 空串表示客户端不支持确认
		asks   bool
		sent   bool
	}{
		{"https://api.example.com:443/v1/other?x=1", "decline", false, true},
		{"https://staging.example.com/v1/me", "decline", true, false},
		{"http://api.example.com/v1/me", "decline", true, false},
		{"https://staging.example.com/v1/me", "", false, false},
		{"https://staging.example.com/v1/me", "accept", true, true},
	} {
		before := len(fs.specs)
		a := &answering{action: c.action}
		cs := connect(t, s, "")
		if c.action != "" {
			cs = connectWith(t, s, "", a.options())
		}
		text, res := call(t, cs, "send_request", map[string]any{"fromSession": "page", "url": c.url})
		if asked := a.asked.Load() == 1; asked != c.asks || (len(fs.specs) > before) != c.sent || res.IsError == c.sent {
			t.Errorf("%s %q: 问了 %d 次，发了 %d 个: %s", c.url, c.action, a.asked.Load(), len(fs.specs)-before, text)
		}
		if c.asks && !strings.Contains(a.last.Load().(string), "captured for https://api.example.com") {
			t.Errorf("确认文字 %q", a.last.Load())
		}
	}
}

// TestSendRequestRejects 不合法或带脱敏占位值的参数都报错，什么都不发。
func TestSendRequestRejects(t *testing.T) {
	s, fs := newSendServer(t, Access{Network: true})
	capturedLogin(s.svc)
	cs := connect(t, s, "")
	masked := "[REDACTED len=21 #ab12cd]"
	for _, c := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{}, "give url"},
		{map[string]any{"fromSession": "gone"}, "not found"},
		{map[string]any{"fromSession": "login", "headers": []any{map[string]any{"name": "A", "value": "1"}}}, "can't be combined"},
		{map[string]any{"url": "ws://api.example.com/"}, "isn't supported"},
		{map[string]any{"url": "api.example.com/x"}, "absolute URL"},
		{map[string]any{"url": "https://api.example.com/", "method": "GE T"}, "not a valid HTTP method"},
		{map[string]any{"url": "https://api.example.com/", "headers": []any{map[string]any{"name": "Authorization", "value": "Bearer " + masked}}}, "redacted value"},
		{map[string]any{"fromSession": "login", "setHeaders": map[string]any{"Authorization": masked}}, "redacted value"},
		{map[string]any{"fromSession": "login", "body": `{"token":"` + masked + `"}`}, "redacted value"},
		{map[string]any{"fromSession": "login", "setQuery": map[string]any{"sig": masked}}, "redacted value"},
		{map[string]any{"fromSession": "login", "setQuery": map[string]any{"page": "1"}, "removeQuery": []any{"page"}}, "both set and removed"},
		{map[string]any{"url": "https://api.example.com/?access_token=" + masked}, "redacted value"},
	} {
		if text, res := call(t, cs, "send_request", c.args); !res.IsError || !strings.Contains(text, c.want) {
			t.Errorf("%v: %s", c.args, text)
		}
	}
	if len(fs.specs) != 0 {
		t.Errorf("不该发出请求: %+v", fs.specs)
	}
}

// TestSendRequestConfirmsUnsafeMethods GET、HEAD、OPTIONS 不问；其它方法先问，拒绝时不发。
func TestSendRequestConfirmsUnsafeMethods(t *testing.T) {
	s, fs := newSendServer(t, Access{Network: true})
	capturedLogin(s.svc)
	for _, c := range []struct {
		args   map[string]any
		action string
		asks   bool
		sent   bool
	}{
		{map[string]any{"url": "https://api.example.com/", "method": "head"}, "decline", false, true},
		{map[string]any{"url": "https://api.example.com/", "method": "DELETE"}, "decline", true, false},
		{map[string]any{"fromSession": "login"}, "decline", true, false},
		{map[string]any{"fromSession": "login"}, "accept", true, true},
	} {
		before := len(fs.specs)
		a := &answering{action: c.action}
		text, res := call(t, connectWith(t, s, "", a.options()), "send_request", c.args)
		if asked := a.asked.Load() == 1; asked != c.asks || (len(fs.specs) > before) != c.sent || res.IsError == c.sent {
			t.Errorf("%v %s: 问了 %d 次，发了 %d 个: %s", c.args, c.action, a.asked.Load(), len(fs.specs)-before, text)
		}
		if c.asks && !strings.Contains(a.last.Load().(string), "https://api.example.com/") {
			t.Errorf("确认文字 %q", a.last.Load())
		}
	}
	if got := s.Activity()[0]; got.Result != AuditOK {
		t.Errorf("答应后的审计 %+v", got)
	}
}

// TestSendRequestNeedsNetworkAccess 发请求另算一档，只开修改档时看不到它。
func TestSendRequestNeedsNetworkAccess(t *testing.T) {
	s, _ := newSendServer(t, Access{Modify: true})
	cs := connect(t, s, "")
	if names := toolNames(t, cs); slices.Contains(names, "send_request") {
		t.Fatalf("只开修改档: %v", names)
	}
	s.SetAccess(Access{Network: true})
	if names := toolNames(t, cs); !slices.Contains(names, "send_request") || slices.Contains(names, "save_rule") {
		t.Errorf("只开发请求档: %v", names)
	}
}

func TestEditQuery(t *testing.T) {
	for _, c := range []struct {
		raw    string
		set    map[string]string
		remove []string
		want   string
	}{
		{"a=1&b=2", nil, nil, "a=1&b=2"},
		{"sig=a%2Fb&x=1&x=2&y", map[string]string{"x": "9"}, nil, "sig=a%2Fb&x=9&y"},
		{"a=1", map[string]string{"z": "1", "b": "x y"}, nil, "a=1&b=x+y&z=1"},
		{"a=1&b=2&a=3", nil, []string{"a"}, "b=2"},
		{"q%20s=1", map[string]string{"q s": "2"}, nil, "q+s=2"},
		{"", map[string]string{"a": "1"}, nil, "a=1"},
	} {
		got, err := editQuery(c.raw, c.set, c.remove)
		if err != nil || got != c.want {
			t.Errorf("editQuery(%q, %v, %v) = %q, %v; 应为 %q", c.raw, c.set, c.remove, got, err, c.want)
		}
	}
}
