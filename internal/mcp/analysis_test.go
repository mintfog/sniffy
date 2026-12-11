// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/mintfog/sniffy/internal/flow"
	"github.com/mintfog/sniffy/internal/pipeline"
	"github.com/mintfog/sniffy/internal/plugin"
	"github.com/mintfog/sniffy/internal/service"
)

// pluginFixture 是装了一个插件的插件管理器，与它驱动的线上管道。
type pluginFixture struct {
	mgr  *plugin.Manager
	pipe *pipeline.Pipeline
	dir  string
}

func newPluginFixture(t *testing.T) pluginFixture {
	t.Helper()
	pipe := pipeline.New(nil, nil)
	dir := t.TempDir()
	mgr := plugin.NewManager(pipe, dir, nil, nil)
	t.Cleanup(mgr.Close)
	_, err := mgr.CreatePlugin(map[string]any{
		"id": "tagger", "name": "Tagger", "enabled": true,
		"settings": map[string]any{"tag": "from-settings", "apiKey": "plugin-secret-5"},
	}, `function onRequest(f){ f.headers = f.headers || {}; f.headers['X-Tag'] = settings.tag; console.log('tagged ' + f.url); }`)
	if err != nil {
		t.Fatal(err)
	}
	return pluginFixture{mgr: mgr, pipe: pipe, dir: dir}
}

func newPluginServer(t *testing.T, svc *service.Service, access Access, mgr *plugin.Manager) *Server {
	t.Helper()
	return New(Options{Service: svc, Version: "1.2.3", Access: access, Plugins: mgr, CAFile: func() (string, error) { return testCAFile, nil }})
}

func addWS(svc *service.Service, id string, data ...string) {
	ws := &flow.WSSession{ID: id, URL: "wss://api.example.com/socket", Status: "open", StartTime: time.Now()}
	for _, d := range data {
		ws.Messages = append(ws.Messages, flow.WSMessage{FlowID: id, Direction: flow.WSClientToServer, Type: "text", Data: []byte(d), Timestamp: time.Now()})
	}
	ws.MessageCount = len(ws.Messages)
	svc.RecordWSSession(ws, nil)
}

func addSSE(svc *service.Service, id string, data ...string) {
	ss := &flow.StreamSession{ID: id, URL: "https://api.example.com/v1/chat", Kind: flow.StreamSSE, Status: "closed", StartTime: time.Now()}
	for i, d := range data {
		ss.Messages = append(ss.Messages, flow.StreamMessage{FlowID: id, Direction: flow.WSServerToClient, Kind: flow.StreamSSE, Data: []byte(d), Seq: i, Timestamp: time.Now()})
	}
	ss.MessageCount = len(ss.Messages)
	addFlow(svc, id, ss.URL)
	svc.RecordStreamSession(ss, nil)
}

func withMethod(m string) flowOpt { return func(f *flow.Flow) { f.Request.Method = m } }

// TestAnalysisToolsOnBothEras 步骤 6 的工具在两代协议下都能调用。
func TestAnalysisToolsOnBothEras(t *testing.T) {
	for _, e := range eras {
		t.Run(e.name, func(t *testing.T) {
			svc := newTestService(t)
			addFlow(svc, "f1", "https://api.example.com/v1/users/1", withResponseBody("application/json", []byte(`{"name":"a"}`)))
			addFlow(svc, "f2", "https://api.example.com/v1/users/2", withResponseBody("application/json", []byte(`{"name":"b"}`)))
			addWS(svc, "w1", `{"op":"hello"}`)
			addSSE(svc, "s1", `{"choices":[{"delta":{"content":"Hi"}}]}`, `[DONE]`)
			svc.CreateRule(&service.InterceptRule{Name: "slow", Enabled: true,
				Conditions: []service.InterceptCondition{{Type: "url", Operator: "contains", Value: "users"}},
				Actions:    []service.InterceptAction{{Type: "delay", Parameters: map[string]any{"ms": 10.0}}}})
			fx := newPluginFixture(t)
			cs := connect(t, newPluginServer(t, svc, Access{}, fx.mgr), e.version)

			_, res := call(t, cs, "summarize_traffic", nil)
			var sum summaryOutput
			if b, _ := json.Marshal(res.StructuredContent); json.Unmarshal(b, &sum) != nil || len(sum.Groups) != 2 || sum.Groups[0].Path != "/v1/users/{id}" || sum.Groups[0].Count != 2 {
				t.Errorf("summarize_traffic %v", res.StructuredContent)
			}
			if out := mustCall(t, cs, "compare_sessions", map[string]any{"a": "f1", "b": "f2"}); !strings.Contains(out, `~ /name: "a" → "b"`) {
				t.Errorf("compare_sessions: %s", out)
			}
			if out := mustCall(t, cs, "get_messages", map[string]any{"id": "w1"}); !strings.Contains(out, `{"op":"hello"}`) {
				t.Errorf("get_messages: %s", out)
			}
			if out := mustCall(t, cs, "get_messages", map[string]any{"id": "s1", "assemble": "auto"}); !strings.Contains(out, "# assembled (openai-chat)") || !strings.Contains(out, "Hi") {
				t.Errorf("get_messages assemble: %s", out)
			}
			_, res = call(t, cs, "list_rules", nil)
			var rules rulesOutput
			if b, _ := json.Marshal(res.StructuredContent); json.Unmarshal(b, &rules) != nil || rules.Total != 1 || rules.Rules[0].Name != "slow" {
				t.Errorf("list_rules %v", res.StructuredContent)
			}
			if out := mustCall(t, cs, "get_plugins", nil); !strings.Contains(out, "- tagger: Tagger 1.0.0, enabled, priority 100") {
				t.Errorf("get_plugins: %s", out)
			}
			if out := mustCall(t, cs, "get_plugins", map[string]any{"id": "tagger"}); !strings.Contains(out, "# source") || !strings.Contains(out, "settings.tag") {
				t.Errorf("get_plugins id: %s", out)
			}
			if out := mustCall(t, cs, "test_plugin", map[string]any{"id": "f1", "plugin": "tagger"}); !strings.Contains(out, "+ X-Tag: from-settings") {
				t.Errorf("test_plugin: %s", out)
			}
		})
	}
}

// TestTestPluginSandbox 试运行不注册进线上管道、不改存储；超时与源码上限生效。
func TestTestPluginSandbox(t *testing.T) {
	svc := newTestService(t)
	addFlow(svc, "f1", "https://api.example.com/v1/orders", withMethod(http.MethodPost), withResponseBody("application/json", []byte(`{"ok":true}`)))
	addWS(svc, "w1", "ping")
	fx := newPluginFixture(t)
	cs := connect(t, newPluginServer(t, svc, Access{}, fx.mgr), "")
	before := fx.mgr.Infos()

	src := `function onRequest(f){ f.headers = f.headers || {}; f.headers['X-Sandbox']='1'; console.log('ran'); }
function onResponse(f){ f.response.status = 503; }
function onWebSocketMessage(m){ m.data = 'pong'; }`
	out := mustCall(t, cs, "test_plugin", map[string]any{"id": "f1", "source": src})
	for _, want := range []string{"request: continue", "response: continue", "+ X-Sandbox: 1", "~ status: 200 → 503", "log ran"} {
		if !strings.Contains(out, want) {
			t.Errorf("缺少 %q: %s", want, out)
		}
	}
	out = mustCall(t, cs, "test_plugin", map[string]any{"id": "w1", "message": 0, "source": src})
	if !strings.Contains(out, "# message before") || !strings.Contains(out, "pong") {
		t.Errorf("消息试运行: %s", out)
	}
	live := &flow.Flow{Request: &flow.Request{Method: http.MethodGet, URL: "https://api.example.com/", Header: map[string][]string{}}}
	fx.pipe.OnRequest(context.Background(), live)
	if _, ok := live.Request.Header["X-Sandbox"]; ok {
		t.Error("试运行的插件不应进入线上管道")
	}
	if live.Request.Header["X-Tag"] == nil {
		t.Error("已安装的插件应照常运行")
	}
	if detail := mustCall(t, cs, "get_session", map[string]any{"id": "f1"}); strings.Contains(detail, "X-Sandbox") || strings.Contains(detail, "→ 503") {
		t.Errorf("存储里的会话不应改变: %s", detail)
	}
	if after := fx.mgr.Infos(); len(after) != len(before) {
		t.Errorf("插件列表变了: %+v", after)
	}

	addFlow(svc, "q1", "https://api.example.com/v1/items?access_token=q-secret&page=1")
	out = mustCall(t, cs, "test_plugin", map[string]any{"id": "q1", "source": `function onRequest(f){ f.url = f.url.replace('page=1', 'page=2'); console.log(f.url.indexOf('#')); }`})
	if !strings.Contains(out, "~ page: 1 → 2") || !strings.Contains(out, "log -1") {
		t.Errorf("脱敏参数之后的查询参数照常可见、可比: %s", out)
	}

	start := time.Now()
	out = mustCall(t, cs, "test_plugin", map[string]any{"id": "f1", "source": "function onRequest(f){ while(true){} }"})
	if !strings.Contains(out, "runtime error") || time.Since(start) > 2*time.Second {
		t.Errorf("死循环应在超时后中断（用时 %v）: %s", time.Since(start), out)
	}
	text, res := call(t, cs, "test_plugin", map[string]any{"id": "f1", "source": strings.Repeat(" ", plugin.MaxSandboxSourceBytes+1)})
	if !res.IsError || !strings.Contains(text, "262144") {
		t.Errorf("超过源码上限应报错: %s", text)
	}
	text, res = call(t, cs, "test_plugin", map[string]any{"id": "f1", "source": "function onRequest(f){"})
	if !res.IsError || !strings.Contains(text, "does not build") {
		t.Errorf("语法错误应报错: %s", text)
	}
	if text, res = call(t, cs, "test_plugin", map[string]any{"id": "f1"}); !res.IsError {
		t.Errorf("没给源码应报错: %s", text)
	}
	cs = connect(t, newServer(t, svc, Access{}), "")
	if text, res = call(t, cs, "get_plugins", nil); !res.IsError || !strings.Contains(text, "not available") {
		t.Errorf("没有插件管理器时应报错: %s", text)
	}
}

// TestRedactionAcrossAnalysisTools 步骤 6 的工具同样脱敏。
func TestRedactionAcrossAnalysisTools(t *testing.T) {
	svc := newTestService(t)
	addFlow(svc, "f1", "https://api.example.com/login?access_token=url-secret-1",
		withRequestHeader("Authorization", "Bearer header-secret-2"),
		withResponseBody("application/json", []byte(`{"token":"body-secret-3","ok":true}`)))
	addFlow(svc, "f2", "https://api.example.com/login?access_token=url-secret-x",
		withRequestHeader("Authorization", "Bearer header-secret-y"),
		withResponseBody("application/json", []byte(`{"token":"body-secret-z","ok":false}`)))
	addWS(svc, "w1", `{"token":"ws-secret-4"}`)
	addSSE(svc, "s1", `{"token":"sse-secret-7"}`)
	svc.CreateRule(&service.InterceptRule{Name: "auth", Enabled: true,
		Conditions: []service.InterceptCondition{{Type: "request_header", HeaderName: "Authorization", Operator: "equals", Value: "Bearer rule-secret-6"}},
		Actions:    []service.InterceptAction{{Type: "block", Parameters: map[string]any{}}}})
	fx := newPluginFixture(t)
	secrets := []string{"url-secret", "header-secret", "body-secret", "ws-secret-4", "plugin-secret-5", "rule-secret-6", "sse-secret-7"}
	calls := []struct {
		tool string
		args map[string]any
	}{
		{"compare_sessions", map[string]any{"a": "f1", "b": "f2"}},
		{"get_messages", map[string]any{"id": "w1"}},
		{"get_messages", map[string]any{"id": "s1", "assemble": "auto"}},
		{"list_rules", map[string]any{}},
		{"get_plugins", map[string]any{"id": "tagger"}},
		{"test_plugin", map[string]any{"id": "f1", "source": `function onRequest(f){ f.headers = f.headers || {}; f.headers['X-Copy'] = f.headers['Authorization']; console.log(JSON.stringify(f)); }`}},
	}
	svc.RecordWSSession(&flow.WSSession{ID: "w2", URL: "wss://api.example.com/socket?access_token=wsurl-secret-8", Status: "open", StartTime: time.Now(),
		Messages: []flow.WSMessage{{FlowID: "w2", URL: "wss://api.example.com/socket?access_token=wsurl-secret-8", Direction: flow.WSClientToServer, Type: "text", Data: []byte("hi"), Timestamp: time.Now()}}, MessageCount: 1}, nil)
	secrets = append(secrets, "wsurl-secret-8")
	calls = append(calls,
		struct {
			tool string
			args map[string]any
		}{"test_plugin", map[string]any{"id": "w2", "message": 0, "source": `function onWebSocketMessage(m){ console.log(m.url); }`}},
		struct {
			tool string
			args map[string]any
		}{"test_plugin", map[string]any{"id": "f1", "plugin": "tagger", "source": `function onRequest(f){ console.log(JSON.stringify(settings)); }`}},
	)
	cs := connect(t, newPluginServer(t, svc, Access{}, fx.mgr), "")
	for _, c := range calls {
		text, res := call(t, cs, c.tool, c.args)
		if res.IsError {
			t.Fatalf("%s: %s", c.tool, text)
		}
		b, _ := json.Marshal(res.StructuredContent)
		out := text + string(b)
		for _, s := range secrets {
			if strings.Contains(out, s) {
				t.Errorf("%s 输出了 %s: %s", c.tool, s, out)
			}
		}
		if !strings.Contains(out, "REDACTED") {
			t.Errorf("%s 没有脱敏标记: %s", c.tool, out)
		}
	}
	for tool, args := range map[string]map[string]any{
		"compare_sessions": {"a": "f1", "b": "f2", "reveal": true},
		"get_messages":     {"id": "w1", "reveal": true},
		"list_rules":       {"reveal": true},
		"test_plugin":      {"id": "f1", "source": "1", "reveal": true},
	} {
		text, res := call(t, cs, tool, args)
		if !res.IsError || !strings.Contains(text, "reveal is not allowed") {
			t.Errorf("未允许时 %s 的 reveal 应报错: %s", tool, text)
		}
	}
}
