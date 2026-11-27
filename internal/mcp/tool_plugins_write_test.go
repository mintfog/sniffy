// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package mcp

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mintfog/sniffy/internal/flow"
)

const marker = `function onRequest(f){ f.headers = f.headers || {}; f.headers['X-Mcp'] = settings.tag; }`

// runsOnLive 经线上管道发一个请求，返回 marker 插件有没有改它。
func runsOnLive(fx pluginFixture) bool {
	live := &flow.Flow{Request: &flow.Request{Method: http.MethodGet, URL: "https://api.example.com/", Header: map[string][]string{}}}
	fx.pipe.OnRequest(context.Background(), live)
	return live.Request.Header["X-Mcp"] != nil
}

func createPlugin(t *testing.T, s *Server, args map[string]any) pluginWriteOutput {
	t.Helper()
	cs := connect(t, s, "")
	text, res := call(t, cs, "create_plugin", args)
	if res.IsError {
		t.Fatalf("create_plugin: %s", text)
	}
	return structured[pluginWriteOutput](t, res)
}

// TestCreatePluginStartsDisabled 新建的插件不启用、记下来源；启用要用户在确认对话框里答应。
func TestCreatePluginStartsDisabled(t *testing.T) {
	fx := newPluginFixture(t)
	s := newPluginServer(t, newTestService(t), Access{Modify: true}, fx.mgr)
	out := createPlugin(t, s, map[string]any{"id": "marker", "name": "Marker", "source": marker, "settings": map[string]any{"tag": "on"}})
	if out.Enabled || out.CreatedBy != "mcp:test" {
		t.Fatalf("新建结果 %+v", out)
	}
	if runsOnLive(fx) {
		t.Fatal("新建的插件不应在线上运行")
	}
	if list := mustCall(t, connect(t, s, ""), "get_plugins", nil); !strings.Contains(list, "marker: Marker 1.0.0, disabled, priority 100, created by mcp:test") {
		t.Errorf("插件列表: %s", list)
	}

	for _, c := range []struct {
		action string
		on     bool
	}{{"decline", false}, {"accept", true}} {
		a := &answering{action: c.action}
		cs := connectWith(t, s, "", a.options())
		text, res := call(t, cs, "update_plugin", map[string]any{"id": "marker", "enabled": true})
		if res.IsError == c.on || a.asked.Load() != 1 || runsOnLive(fx) != c.on {
			t.Errorf("%s: 错误 %v %s，问了 %d 次，线上运行 %v", c.action, res.IsError, text, a.asked.Load(), runsOnLive(fx))
		}
	}
	// 已启用时再改不用问。
	a := &answering{action: "decline"}
	cs := connectWith(t, s, "", a.options())
	if text, res := call(t, cs, "update_plugin", map[string]any{"id": "marker", "enabled": true, "priority": 5}); res.IsError || a.asked.Load() != 0 {
		t.Errorf("已启用的插件: %s，问了 %d 次", text, a.asked.Load())
	}
}

// TestPluginWriteRejects 构建失败、重复的 id、未知的插件都报错，并且什么都不改。
func TestPluginWriteRejects(t *testing.T) {
	fx := newPluginFixture(t)
	s := newPluginServer(t, newTestService(t), Access{Modify: true}, fx.mgr)
	cs := connect(t, s, "")
	before := fx.mgr.Infos()
	for _, c := range []struct {
		tool string
		args map[string]any
		want string
	}{
		{"create_plugin", map[string]any{"id": "broken", "name": "B", "source": "function ("}, "does not build"},
		{"create_plugin", map[string]any{"id": "tagger", "name": "T", "source": marker}, "already exists"},
		{"update_plugin", map[string]any{"id": "missing", "name": "x"}, "get_plugins"},
		{"delete_plugin", map[string]any{"id": "missing"}, "get_plugins"},
	} {
		if text, res := call(t, cs, c.tool, c.args); !res.IsError || !strings.Contains(text, c.want) {
			t.Errorf("%s %v: %s", c.tool, c.args, text)
		}
	}
	if after := fx.mgr.Infos(); len(after) != len(before) {
		t.Errorf("插件列表变了: %+v", after)
	}
	if _, err := os.Stat(filepath.Join(fx.dir, "broken")); !os.IsNotExist(err) {
		t.Errorf("构建失败的插件留下了目录: %v", err)
	}
	out := createPlugin(t, s, map[string]any{"id": "marker", "name": "Marker", "source": marker})
	if text, res := call(t, cs, "update_plugin", map[string]any{"id": out.ID, "source": "function (", "name": "x"}); !res.IsError || !strings.Contains(text, "does not build") {
		t.Errorf("更新为构建失败的源码: %s", text)
	}
	if _, source, _ := fx.mgr.Detail(out.ID); source != marker {
		t.Errorf("源码变了: %q", source)
	}
}

// TestPluginOwnership 用户装的插件对 MCP 只读，用户允许管理全部后可以改动与删除。
func TestPluginOwnership(t *testing.T) {
	fx := newPluginFixture(t)
	s := newPluginServer(t, newTestService(t), Access{Modify: true}, fx.mgr)
	cs := connect(t, s, "")
	for tool, args := range map[string]map[string]any{"update_plugin": {"id": "tagger", "name": "x"}, "delete_plugin": {"id": "tagger"}} {
		if text, res := call(t, cs, tool, args); !res.IsError || !strings.Contains(text, "not created through MCP") {
			t.Errorf("%s: %s", tool, text)
		}
	}
	if info, _, _ := fx.mgr.Detail("tagger"); info.Name != "Tagger" {
		t.Errorf("用户的插件变了: %+v", info)
	}
	s.SetAccess(Access{Modify: true, ManageAll: true})
	_, res := call(t, cs, "update_plugin", map[string]any{"id": "tagger", "name": "Renamed"})
	out := structured[pluginWriteOutput](t, res)
	if out.Name != "Renamed" || out.CreatedBy != "" {
		t.Errorf("更新结果 %+v", out)
	}
	mustCall(t, cs, "delete_plugin", map[string]any{"id": "tagger"})
	if _, _, err := fx.mgr.Detail("tagger"); err == nil {
		t.Error("插件应已删除")
	}
}

// TestDeletePluginConfirms 删除插件要用户在确认对话框里答应，拒绝时插件仍在。
func TestDeletePluginConfirms(t *testing.T) {
	fx := newPluginFixture(t)
	s := newPluginServer(t, newTestService(t), Access{Modify: true}, fx.mgr)
	out := createPlugin(t, s, map[string]any{"id": "marker", "name": "Marker", "source": marker})
	for _, action := range []string{"decline", "accept"} {
		a := &answering{action: action}
		cs := connectWith(t, s, "", a.options())
		text, res := call(t, cs, "delete_plugin", map[string]any{"id": out.ID})
		_, _, err := fx.mgr.Detail(out.ID)
		if gone := err != nil; res.IsError == (action == "accept") || gone != (action == "accept") || a.asked.Load() != 1 {
			t.Errorf("%s: %s，问了 %d 次，已删除 %v", action, text, a.asked.Load(), gone)
		}
	}
}

// TestPluginAuditOmitsSourceAndSettings 审计只记源码长度与设置的键名。
func TestPluginAuditOmitsSourceAndSettings(t *testing.T) {
	fx := newPluginFixture(t)
	s := newPluginServer(t, newTestService(t), Access{Modify: true}, fx.mgr)
	cs := connect(t, s, "")
	mustCall(t, cs, "create_plugin", map[string]any{"id": "marker", "name": "Marker", "source": marker, "settings": map[string]any{"apiKey": "audit-secret-9"}})
	mustCall(t, cs, "update_plugin", map[string]any{"id": "marker", "source": marker + " // audit-secret-9", "settings": map[string]any{"apiKey": "audit-secret-9"}})
	mustCall(t, cs, "delete_plugin", map[string]any{"id": "marker"})
	got := s.Activity()
	if len(got) != 3 {
		t.Fatalf("审计 %+v", got)
	}
	for _, e := range got {
		if strings.Contains(e.Args, "audit-secret-9") || strings.Contains(e.Args, "onRequest") || e.Result != AuditOK || len(e.Objects) != 1 || e.Objects[0] != "marker" {
			t.Errorf("审计条目 %+v", e)
		}
	}
	if !strings.Contains(got[2].Args, `"sourceBytes":`) || !strings.Contains(got[2].Args, `"settingKeys":["apiKey"]`) {
		t.Errorf("新建的审计参数 %s", got[2].Args)
	}
}

// TestEnableFailedPluginDoesNotAsk 加载失败的插件改不了，不先问用户要不要启用。
func TestEnableFailedPluginDoesNotAsk(t *testing.T) {
	fx := newPluginFixture(t)
	s := newPluginServer(t, newTestService(t), Access{Modify: true}, fx.mgr)
	out := createPlugin(t, s, map[string]any{"id": "marker", "source": marker})
	if out.Name != "marker" {
		t.Errorf("没给名字时应取 id: %+v", out)
	}
	if err := os.WriteFile(filepath.Join(fx.dir, "marker", "index.js"), []byte("function ("), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := fx.mgr.LoadAll(); err != nil {
		t.Fatal(err)
	}
	a := &answering{action: "accept"}
	cs := connectWith(t, s, "", a.options())
	if text, res := call(t, cs, "update_plugin", map[string]any{"id": "marker", "enabled": true}); !res.IsError || !strings.Contains(text, "failed to load") || a.asked.Load() != 0 {
		t.Errorf("启用加载失败的插件: %s，问了 %d 次", text, a.asked.Load())
	}
	if list := mustCall(t, cs, "get_plugins", nil); !strings.Contains(list, "created by mcp:test") {
		t.Errorf("加载失败的插件应带来源: %s", list)
	}
}

// TestPluginAuditRedactsPatterns 审计里的 URL 模式按 URL 脱敏。
func TestPluginAuditRedactsPatterns(t *testing.T) {
	fx := newPluginFixture(t)
	s := newPluginServer(t, newTestService(t), Access{Modify: true}, fx.mgr)
	cs := connect(t, s, "")
	pattern := "https://api.example.com/*?access_token=audit-secret-7"
	mustCall(t, cs, "create_plugin", map[string]any{"id": "marker", "source": marker, "whitelist": []string{pattern}})
	mustCall(t, cs, "update_plugin", map[string]any{"id": "marker", "blacklist": []string{pattern}})
	for _, e := range s.Activity() {
		if strings.Contains(e.Args, "audit-secret-7") || !strings.Contains(e.Args, "access_token=") {
			t.Errorf("审计参数 %s", e.Args)
		}
	}
}

// TestPluginSettingsRejectShownOnlyValues 设置里照抄的脱敏占位在新建与修改时都报错，原设置不变。
func TestPluginSettingsRejectShownOnlyValues(t *testing.T) {
	fx := newPluginFixture(t)
	s := newPluginServer(t, newTestService(t), Access{Modify: true}, fx.mgr)
	createPlugin(t, s, map[string]any{"id": "marker", "name": "Marker", "source": marker, "settings": map[string]any{"tag": "on"}})
	cs := connect(t, s, "")
	shown := map[string]any{"tag": "[REDACTED len=22 #5db7f5]"}
	for _, c := range []struct {
		tool string
		args map[string]any
	}{
		{"create_plugin", map[string]any{"id": "other", "name": "Other", "source": marker, "settings": shown}},
		{"update_plugin", map[string]any{"id": "marker", "settings": shown}},
	} {
		text, res := call(t, cs, c.tool, c.args)
		if !res.IsError || !strings.Contains(text, "redacted, withheld or cut") {
			t.Errorf("%s: 应拒绝写回，得到 %s", c.tool, text)
		}
	}
	if list := mustCall(t, cs, "get_plugins", nil); strings.Contains(list, "other") || strings.Contains(list, "5db7f5") {
		t.Errorf("出错时不应改插件: %s", list)
	}
}
