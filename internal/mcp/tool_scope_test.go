// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package mcp

import (
	"strings"
	"testing"

	"github.com/mintfog/sniffy/internal/service"
)

// get_status 报告当前方案与可切换的方案；set_capture_profile 只在用户答应后切换，客户端问不了时不切换。
func TestSetCaptureProfile(t *testing.T) {
	svc := newTestService(t)
	work, err := svc.SaveCaptureProfile(service.CaptureProfile{Name: "Work", AppMode: "include", Apps: []string{"chrome"}, Hosts: []string{"*.example.com"}})
	if err != nil {
		t.Fatal(err)
	}
	s := newServer(t, svc, Access{Modify: true})

	if out := mustCall(t, connect(t, s, ""), "get_status", nil); !strings.Contains(out, `capture scope: "all", everything; other profiles: "Work"`) {
		t.Fatalf("get_status 没有报告抓取范围:\n%s", out)
	}
	if text, res := call(t, connect(t, s, ""), "set_capture_profile", map[string]any{"profile": "work"}); !res.IsError || !strings.Contains(text, "can't show") || !svc.ActiveCaptureProfile().Builtin() {
		t.Fatalf("客户端问不了时不应切换: %s", text)
	}
	decline := &answering{action: "decline"}
	if _, res := call(t, connectWith(t, s, "", decline.options()), "set_capture_profile", map[string]any{"profile": "work"}); !res.IsError || !svc.ActiveCaptureProfile().Builtin() {
		t.Fatal("拒绝时不应切换")
	}
	if text, res := call(t, connect(t, s, ""), "set_capture_profile", map[string]any{"profile": "nope"}); !res.IsError || !strings.Contains(text, "get_status lists them") {
		t.Fatalf("不存在的方案: %s", text)
	}

	accept := &answering{action: "accept"}
	_, res := call(t, connectWith(t, s, "", accept.options()), "set_capture_profile", map[string]any{"profile": "Work"})
	out := structured[captureProfileOutput](t, res)
	if out.ID != work.ID || svc.ActiveCaptureProfile().ID != work.ID || out.Summary != "only apps chrome; only hosts *.example.com" {
		t.Fatalf("切换结果 %+v", out)
	}
	if msg, _ := accept.last.Load().(string); !strings.Contains(msg, `"Work"`) || !strings.Contains(msg, "won't be recorded") {
		t.Fatalf("确认文字 %q", msg)
	}
	if status := mustCall(t, connect(t, s, ""), "get_status", nil); !strings.Contains(status, `capture scope: "Work", only apps chrome; only hosts *.example.com; traffic outside it passes through unrecorded; other profiles: "all"`) {
		t.Fatalf("切换后的 get_status:\n%s", status)
	}
	if _, res := call(t, connectWith(t, s, "", accept.options()), "set_capture_profile", map[string]any{"profile": "all"}); res.IsError || !svc.ActiveCaptureProfile().Builtin() {
		t.Fatal("应能切回内置方案")
	}
	entries := s.audit.list()
	if len(entries) == 0 || entries[len(entries)-1].Tool != "set_capture_profile" {
		t.Fatalf("切换应记审计: %+v", entries)
	}
}

func TestCaptureProfileSummary(t *testing.T) {
	many := []string{"a", "b", "c", "d", "e", "f", "g"}
	if got := captureProfileSummary(service.CaptureProfile{AppMode: "exclude", Apps: many}); got != "all apps except a, b, c, d, e and 2 more" {
		t.Errorf("摘要 %q", got)
	}
	if got := captureProfileSummary(service.CaptureProfile{AppMode: "include"}); got != "only apps (none)" {
		t.Errorf("空名单的摘要 %q", got)
	}
}
