// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package mcp

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/mintfog/sniffy/internal/plugin"
	"github.com/mintfog/sniffy/internal/plugin/js"
	"github.com/mintfog/sniffy/internal/service"
)

func streamMessages(n, size int) []service.AgentStreamMessage {
	msgs := make([]service.AgentStreamMessage, n)
	for i := range msgs {
		msgs[i] = service.AgentStreamMessage{Index: 10 + i, Direction: "server", Type: "sse", Size: int64(size), Data: fmt.Sprintf("m%d:%s", 10+i, strings.Repeat("x", size))}
	}
	return msgs
}

// TestRenderMessagesPagesWithoutSkipping 放不下的消息留给下一页，nextOffset 指向第一条没写出的。
func TestRenderMessagesPagesWithoutSkipping(t *testing.T) {
	res := &service.MessagesResult{Kind: "stream", ID: "s1", Total: 50, Retained: 50, Matched: 50, NextOffset: 30, Messages: streamMessages(20, 3000)}
	out := renderMessages(res, 10, maxOutputChars)
	if len(out) > maxOutputChars {
		t.Fatalf("输出 %d 字符，超出上限", len(out))
	}
	shown := len(regexp.MustCompile(`(?m)^#\d+ `).FindAllString(out, -1))
	if shown == 0 || shown == 20 {
		t.Fatalf("应只写出一部分消息，写出了 %d 条", shown)
	}
	if want := fmt.Sprintf("nextOffset: %d\n", 10+shown); !strings.Contains(out, want) {
		t.Errorf("缺少 %q", want)
	}
	if last := fmt.Sprintf("m%d:", 10+shown-1); !strings.Contains(out, last) || strings.Contains(out, fmt.Sprintf("m%d:", 10+shown)) {
		t.Errorf("写出的消息应是开头连续的 %d 条", shown)
	}
}

// TestRenderAssembledKeepsToolCalls 全文很长时截断全文，工具调用与消息仍然写出。
func TestRenderAssembledKeepsToolCalls(t *testing.T) {
	res := &service.MessagesResult{Kind: "stream", ID: "s1", Total: 3, Retained: 3, Matched: 3, Messages: streamMessages(3, 10),
		Assembled: &service.AssembledStream{Format: "openai-chat", Text: strings.Repeat("长文", 40_000),
			ToolCalls: []service.AssembledToolCall{{ID: "call_1", Name: "lookup", Arguments: `{"q":"x"}`}}}}
	out := renderMessages(res, 0, maxOutputChars)
	if len(out) > maxOutputChars {
		t.Fatalf("输出 %d 字符，超出上限", len(out))
	}
	for _, want := range []string{"name: lookup", "text (first ", "m12:"} {
		if !strings.Contains(out, want) {
			t.Errorf("缺少 %q", want)
		}
	}
}

// TestRenderPluginSourceBeforeLogs 日志很多时源码照常写出，日志只留最新的。
func TestRenderPluginSourceBeforeLogs(t *testing.T) {
	var logs []js.LogEntry
	for i := range 50 {
		logs = append(logs, js.LogEntry{Level: "log", Msg: fmt.Sprintf("entry-%02d %s", i, strings.Repeat("y", 1500)), Time: int64(i)})
	}
	info := plugin.Info{Manifest: plugin.Manifest{ID: "p", Name: "p", Version: "1"}, Logs: logs}
	out := renderPlugin(info, "function onRequest(f) {}")
	if !strings.Contains(out, "function onRequest") || !strings.Contains(out, "entry-49") || strings.Contains(out, "entry-00") {
		t.Errorf("源码应完整、日志留最新的: %s", out[:min(len(out), 400)])
	}
	if strings.Index(out, "# source") > strings.Index(out, "# logs") {
		t.Error("源码应在日志前面")
	}
}

func TestPluginErrorsAndRunSlot(t *testing.T) {
	svc := newTestService(t)
	addFlow(svc, "f1", "https://api.example.com/")
	fx := newPluginFixture(t)
	s := newPluginServer(t, svc, Access{}, fx.mgr)
	cs := connect(t, s, "")
	if text, res := call(t, cs, "get_plugins", map[string]any{"id": "nope"}); !res.IsError || !strings.Contains(text, `plugin "nope" not found`) {
		t.Errorf("不存在的插件: %s", text)
	}
	if text, res := call(t, cs, "test_plugin", map[string]any{"id": "f1", "source": "while(true){}"}); !res.IsError || !strings.Contains(text, "top-level code ran past its time limit") {
		t.Errorf("顶层代码超时: %s", text)
	}

	release, err := s.acquirePluginRun(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := s.acquirePluginRun(ctx); err == nil {
		t.Fatal("插件试跑同时只能有一个")
	}
	heavyCtx, cancelHeavy := context.WithTimeout(context.Background(), time.Second)
	defer cancelHeavy()
	heavy, err := s.acquireHeavy(heavyCtx)
	if err != nil {
		t.Fatal("试跑只占一个重型名额")
	}
	heavy()
	release()
	if release, err := s.acquirePluginRun(context.Background()); err != nil {
		t.Error("释放后应能再次试跑")
	} else {
		release()
	}
}

// TestWaitTakesHeavySlotForBodySearch 按正文等待时每次扫描都占重型名额，名额一直被占时到时限照常返回。
func TestWaitTakesHeavySlotForBodySearch(t *testing.T) {
	setWaitRescan(t, 20*time.Millisecond)
	svc := newTestService(t)
	s := newServer(t, svc, Access{})
	cs := connect(t, s, "")
	for range cap(s.heavy) {
		release, _ := s.acquireHeavy(context.Background())
		defer release()
	}
	start := time.Now()
	ch := startWait(cs, context.Background(), map[string]any{
		"timeoutSeconds": 1, "conditions": []map[string]any{{"field": "resBody", "op": "contains", "value": "needle"}},
	}, nil)
	waitSubscribers(t, svc.Bus(), 1)
	addFlow(svc, "f1", "https://api.example.com/", withResponseBody("text/plain", []byte("needle")))
	r := await(t, ch)
	if r.err != nil || !r.out.TimedOut || len(r.out.Sessions) != 0 || time.Since(start) > 2*time.Second {
		t.Errorf("名额被占时不扫描，到时限照常返回: %+v %v，用时 %v", r.out, r.err, time.Since(start))
	}
}

// TestWaiterFinalScan 时限到时再扫一次，刚好在最后到达的会话也算等到。
func TestWaiterFinalScan(t *testing.T) {
	setWaitRescan(t, time.Hour)
	svc := newTestService(t)
	watch, err := svc.WatchSessions(service.QueryKindHTTP, service.SessionQuery{}, false)
	if err != nil {
		t.Fatal(err)
	}
	w := &waiter{watch: watch, count: 1, progress: func(int) {}}
	go func() {
		time.Sleep(20 * time.Millisecond)
		addFlow(svc, "late", "https://api.example.com/", withMethod(http.MethodGet))
	}()
	w.run(context.Background(), nil, 100*time.Millisecond)
	if w.out.TimedOut || len(w.out.Sessions) != 1 {
		t.Errorf("最后一次扫描等到的会话不算超时: %+v", w.out)
	}
}
