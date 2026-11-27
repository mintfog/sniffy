// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package mcp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/mintfog/sniffy/internal/core"
	"github.com/mintfog/sniffy/internal/service"
)

func newExportServer(t *testing.T, access Access) (*Server, string) {
	t.Helper()
	dir := t.TempDir()
	return New(Options{Service: newTestService(t), Version: "1.2.3", Access: access, ExportDir: func() (string, error) { return dir, nil }}), dir
}

// TestSetRecording 开关照参数切换，界面经事件知道；再设成同样的值不算变化，也不再发事件。
func TestSetRecording(t *testing.T) {
	s := newServer(t, newTestService(t), Access{Modify: true})
	events, cancel := s.svc.Bus().Subscribe()
	defer cancel()
	cs := connect(t, s, "")
	for _, c := range []struct{ on, changed bool }{{false, true}, {false, false}, {true, true}} {
		_, res := call(t, cs, "set_recording", map[string]any{"recording": c.on})
		if out := structured[setRecordingOutput](t, res); out.Recording != c.on || out.Changed != c.changed || s.svc.IsRecording() != c.on {
			t.Errorf("设为 %v: %+v，实际 %v", c.on, out, s.svc.IsRecording())
		}
	}
	var got []bool
	for len(events) > 0 {
		if ev := <-events; ev.Type == core.EventRecordingChanged {
			got = append(got, ev.Payload.(bool))
		}
	}
	if len(got) != 2 || got[0] || !got[1] {
		t.Errorf("录制事件 %v", got)
	}
}

// TestClearSessionsConfirms 清空前先问，拒绝时会话都在；答应后全部清掉，并报出清掉的条数。
func TestClearSessionsConfirms(t *testing.T) {
	s := newServer(t, newTestService(t), Access{Modify: true})
	addFlow(s.svc, "a", "https://api.example.com/a")
	addWS(s.svc, "ws1", "hi")
	events, cancel := s.svc.Bus().Subscribe()
	defer cancel()
	for _, action := range []string{"decline", "accept"} {
		a := &answering{action: action}
		text, res := call(t, connectWith(t, s, "", a.options()), "clear_sessions", nil)
		left := s.svc.SessionCounts()
		if cleared := left.HTTP == 0 && left.WebSocket == 0; cleared != (action == "accept") || a.asked.Load() != 1 || res.IsError == cleared {
			t.Errorf("%s: %s，剩 %+v", action, text, left)
		}
		if !strings.Contains(a.last.Load().(string), "1 HTTP, 1 WebSocket") {
			t.Errorf("确认文字 %q", a.last.Load())
		}
		if action == "accept" {
			if out := structured[clearSessionsOutput](t, res); out.HTTP != 1 || out.WebSocket != 1 {
				t.Errorf("清掉的条数 %+v", out)
			}
		}
	}
	cleared := 0
	for len(events) > 0 {
		if ev := <-events; ev.Type == core.EventSessionsCleared {
			cleared++
		}
	}
	if cleared != 1 {
		t.Errorf("界面收到 %d 次清空事件", cleared)
	}
}

// harEntries 读出导出文件里各条的 URL 与 Authorization 头。
func harEntries(t *testing.T, path string) (urls, auth []string) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var har struct {
		Log service.HARLog `json:"log"`
	}
	if err := json.Unmarshal(b, &har); err != nil {
		t.Fatalf("HAR 解析失败: %v\n%s", err, b)
	}
	for _, e := range har.Log.Entries {
		urls = append(urls, e.Request.URL)
		for _, h := range e.Request.Headers {
			if h.Name == "Authorization" {
				auth = append(auth, h.Value)
			}
		}
	}
	return urls, auth
}

// TestExportHAR 按条件导出全部符合的会话，从旧到新，凭据默认脱敏；文件名不覆盖已有的导出，目录里不留临时文件。
func TestExportHAR(t *testing.T) {
	s, dir := newExportServer(t, Access{Modify: true})
	addFlow(s.svc, "a", "https://api.example.com/a", withRequestHeader("Authorization", sendSecret))
	addFlow(s.svc, "b", "https://api.example.com/b")
	addFlow(s.svc, "c", "https://other.example.com/c")
	cs := connect(t, s, "")
	args := map[string]any{"conditions": []any{map[string]any{"field": "url", "op": "contains", "value": "api.example.com"}}}
	var paths []string
	for range 2 {
		_, res := call(t, cs, "export_har", args)
		out := structured[exportHAROutput](t, res)
		if out.Sessions != 2 || out.Redacted != 1 || filepath.Dir(out.Path) != dir || !strings.HasPrefix(filepath.Base(out.Path), "sniffy-mcp-") {
			t.Fatalf("导出结果 %+v", out)
		}
		paths = append(paths, out.Path)
	}
	if paths[0] == paths[1] {
		t.Errorf("两次导出写到同一个文件 %s", paths[0])
	}
	urls, auth := harEntries(t, paths[1])
	if strings.Join(urls, " ") != "https://api.example.com/a https://api.example.com/b" || len(auth) != 1 || strings.Contains(auth[0], "send-secret-31") {
		t.Errorf("导出的条目 %v，Authorization %v", urls, auth)
	}
	files, _ := os.ReadDir(dir)
	if len(files) != 2 {
		t.Errorf("导出目录里有 %d 个文件", len(files))
	}

	_, res := call(t, cs, "export_har", map[string]any{"ids": []any{"c", "a"}})
	if urls, _ := harEntries(t, structured[exportHAROutput](t, res).Path); strings.Join(urls, " ") != "https://other.example.com/c https://api.example.com/a" {
		t.Errorf("按 ids 导出 %v", urls)
	}
}

// TestExportHARRejects 不存在的会话、没有符合条件的会话、流式会话都报错，不留下文件。
func TestExportHARRejects(t *testing.T) {
	s, dir := newExportServer(t, Access{Modify: true})
	addFlow(s.svc, "a", "https://api.example.com/a")
	cs := connect(t, s, "")
	for _, c := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"ids": []any{"a", "gone"}}, `"gone" not found`},
		{map[string]any{"conditions": []any{map[string]any{"field": "host", "op": "equals", "value": "none.example.com"}}}, "no sessions match"},
		{map[string]any{"kind": "stream"}, "stream"},
		{map[string]any{"reveal": true}, "reveal is not allowed"},
	} {
		if text, res := call(t, cs, "export_har", c.args); !res.IsError || !strings.Contains(text, c.want) {
			t.Errorf("%v: %s", c.args, text)
		}
	}
	if files, _ := os.ReadDir(dir); len(files) != 0 {
		t.Errorf("导出目录里留下了 %d 个文件", len(files))
	}
}

// TestExportHARReveal 用户允许读取凭据并在确认对话框里答应后，导出的文件保留凭据原文。
func TestExportHARReveal(t *testing.T) {
	s, _ := newExportServer(t, Access{Modify: true, Reveal: true})
	addFlow(s.svc, "a", "https://api.example.com/a", withRequestHeader("Authorization", sendSecret))
	a := &answering{action: "accept"}
	_, res := call(t, connectWith(t, s, "", a.options()), "export_har", map[string]any{"ids": []any{"a"}, "reveal": true})
	out := structured[exportHAROutput](t, res)
	if _, auth := harEntries(t, out.Path); a.asked.Load() != 1 || len(auth) != 1 || auth[0] != sendSecret || out.Redacted != 0 {
		t.Errorf("问了 %d 次，Authorization %v，结果 %+v", a.asked.Load(), auth, out)
	}
}

// TestCreateFreeConcurrent 同时新建同名的导出文件时各得一个，不互相覆盖。
func TestCreateFreeConcurrent(t *testing.T) {
	dir := t.TempDir()
	names := make(chan string, 8)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			f, err := createFree(dir, "sniffy-mcp-x", ".har")
			if err != nil {
				t.Error(err)
				return
			}
			_ = f.Close()
			names <- filepath.Base(f.Name())
		})
	}
	wg.Wait()
	close(names)
	seen := map[string]bool{}
	for n := range names {
		seen[n] = true
	}
	if len(seen) != 8 || !seen["sniffy-mcp-x.har"] || !seen["sniffy-mcp-x-8.har"] {
		t.Errorf("文件名 %v", seen)
	}
}
