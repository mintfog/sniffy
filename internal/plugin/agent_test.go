// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package plugin

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode"

	"github.com/mintfog/sniffy/internal/flow"
	"github.com/mintfog/sniffy/internal/pipeline"
)

const agentSource = `function onRequest(f){ f.headers = f.headers || {}; f.headers['X-Agent'] = '1'; }`

// agentEdit 是 MCP 新建插件时的参数：名称 Agent、源码 agentSource，不启用。
func agentEdit() PluginEdit {
	source, name := agentSource, "Agent"
	return PluginEdit{Source: &source, Name: &name}
}

// createAgent 以 MCP 的来源新建插件。
func createAgent(t *testing.T, m *Manager, id string) Info {
	t.Helper()
	info, created, err := m.SaveAgentPlugin(id, agentEdit(), "mcp:test", fromAgent, Consent{})
	if err != nil || !created {
		t.Fatalf("新建 %s: created=%v, err=%v", id, created, err)
	}
	return info
}

// runsLive 经线上管道发一个请求，返回 agentSource 有没有改它。
func runsLive(pipe *pipeline.Pipeline, url string) bool {
	f := &flow.Flow{Request: &flow.Request{Method: "GET", URL: url, Header: map[string][]string{}}}
	pipe.OnRequest(context.Background(), f)
	return f.Request.Header["X-Agent"] != nil
}

// fromAgent 按 MCP 的来源格式判断，与 service.IsAgentSource 一致。
func fromAgent(by string) bool { return strings.HasPrefix(by, "mcp:") }

// needs 返回 err 要用户答应的事，err 不是 *ConsentError 时 ok 为假。
func needs(err error) (need Consent, ok bool) {
	var ce *ConsentError
	if errors.As(err, &ce) {
		return ce.Need, true
	}
	return Consent{}, false
}

func readSource(t *testing.T, m *Manager, id string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(m.dir, id, "index.js"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestSaveAgentPluginCreates 没有这个 id 时新建：默认不启用，来源随清单落盘；同一 id 再保存是改动。
func TestSaveAgentPluginCreates(t *testing.T) {
	m := newTestManager(t)
	info := createAgent(t, m, "agent")
	if info.Enabled || info.CreatedBy != "mcp:test" || info.Name != "Agent" || info.Version != "1.0.0" || info.Priority != 100 {
		t.Errorf("新建结果 %+v", info)
	}
	if got, err := m.AgentPlugin("agent"); err != nil || got.Enabled {
		t.Errorf("运行中的插件 %+v, %v", got, err)
	}
	version := "2.0.0"
	info, created, err := m.SaveAgentPlugin("agent", PluginEdit{Version: &version}, "mcp:other", fromAgent, Consent{})
	if err != nil || created || info.Version != "2.0.0" || info.CreatedBy != "mcp:test" {
		t.Errorf("同一 id 再保存: %+v, created=%v, %v", info, created, err)
	}
	if _, _, err := m.SaveAgentPlugin("Bad ID", agentEdit(), "mcp:test", fromAgent, Consent{}); err == nil {
		t.Error("非法 id 应报错")
	}
	big := strings.Repeat("x", MaxSandboxSourceBytes+1)
	if _, _, err := m.SaveAgentPlugin("big", PluginEdit{Source: &big}, "mcp:test", fromAgent, Consent{}); err == nil || dirExists(filepath.Join(m.dir, "big")) {
		t.Errorf("超长源码: %v", err)
	}
	name := "No source"
	if _, _, err := m.SaveAgentPlugin("nosource", PluginEdit{Name: &name}, "mcp:test", fromAgent, Consent{}); err == nil || dirExists(filepath.Join(m.dir, "nosource")) {
		t.Errorf("新建不给源码: %v", err)
	}
	if err := os.Mkdir(filepath.Join(m.dir, "stray"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, _, err := m.SaveAgentPlugin("stray", agentEdit(), "mcp:test", fromAgent, Consent{}); !errors.Is(err, ErrPluginDirTaken) {
		t.Errorf("目录被占: %v", err)
	}
}

// TestCreateEnabledNeedsConsent 新建时就启用要用户答应，答应前不建目录。
func TestCreateEnabledNeedsConsent(t *testing.T) {
	m := newTestManager(t)
	edit := agentEdit()
	on := true
	edit.Enabled = &on
	_, _, err := m.SaveAgentPlugin("agent", edit, "mcp:test", fromAgent, Consent{})
	if need, ok := needs(err); !ok || need != (Consent{Enable: true}) {
		t.Fatalf("未答应就启用: %v", err)
	}
	if dirExists(filepath.Join(m.dir, "agent")) {
		t.Fatal("答应前不应建目录")
	}
	info, created, err := m.SaveAgentPlugin("agent", edit, "mcp:test", fromAgent, Consent{Enable: true})
	if err != nil || !created || !info.Enabled {
		t.Fatalf("答应后: %+v, %v", info, err)
	}
	if !runsLive(m.pipe, "https://api.example.com/") {
		t.Error("启用后应在线上运行")
	}
}

// TestAgentPluginBuildFailureNotSaved 构建失败的源码不落盘，运行中的插件保持原样。
func TestAgentPluginBuildFailureNotSaved(t *testing.T) {
	m := newTestManager(t)
	var be *BuildError
	bad, name := "function (", "Renamed"
	if _, _, err := m.SaveAgentPlugin("broken", PluginEdit{Source: &bad}, "mcp:test", fromAgent, Consent{}); !errors.As(err, &be) {
		t.Fatalf("新建: %v", err)
	}
	if dirExists(filepath.Join(m.dir, "broken")) {
		t.Error("构建失败的插件不应留下目录")
	}

	createAgent(t, m, "agent")
	if _, _, err := m.SaveAgentPlugin("agent", PluginEdit{Source: &bad, Name: &name}, "mcp:test", fromAgent, Consent{}); !errors.As(err, &be) {
		t.Fatalf("更新: %v", err)
	}
	if got := readSource(t, m, "agent"); got != agentSource {
		t.Errorf("磁盘上的源码变了: %q", got)
	}
	if man, _ := loadManifest(filepath.Join(m.dir, "agent")); man.Name != "Agent" {
		t.Errorf("磁盘上的清单变了: %+v", man)
	}
	if got, _ := m.AgentPlugin("agent"); got.Name != "Agent" {
		t.Errorf("运行中的插件变了: %+v", got)
	}
}

// TestUpdateAgentPlugin 只改给出的字段，来源不随更新改变；启用后进入线上管道。
func TestUpdateAgentPlugin(t *testing.T) {
	pipe := pipeline.New(nil, nil)
	m := NewManager(pipe, t.TempDir(), nil, nil)
	t.Cleanup(m.Close)
	edit := agentEdit()
	edit.Settings = map[string]any{"k": "v"}
	if _, _, err := m.SaveAgentPlugin("agent", edit, "mcp:test", fromAgent, Consent{}); err != nil {
		t.Fatal(err)
	}
	on, prio, hosts := true, 7, []string{"https://api.example.com/*"}
	info, _, err := m.SaveAgentPlugin("agent", PluginEdit{Enabled: &on, Priority: &prio, Whitelist: &hosts}, "mcp:other", fromAgent, Consent{Enable: true})
	if err != nil {
		t.Fatal(err)
	}
	if !info.Enabled || info.Priority != 7 || info.Name != "Agent" || info.CreatedBy != "mcp:test" || info.Settings["k"] != "v" {
		t.Errorf("更新结果 %+v", info)
	}
	if readSource(t, m, "agent") != agentSource {
		t.Error("没给源码时源码应保持原样")
	}
	if !runsLive(pipe, "https://api.example.com/") || runsLive(pipe, "https://other.example.com/") {
		t.Error("启用后应只在白名单里的 URL 上运行")
	}
}

// TestUserPluginNeedsConsent 改动用户自己装的插件要用户答应：答应前什么也不改，答应后改动且来源保持为空。
// DeleteAgentPlugin 删除它不需要答应。
func TestUserPluginNeedsConsent(t *testing.T) {
	m := newTestManager(t)
	if _, err := m.CreatePlugin(map[string]any{"id": "mine", "name": "Mine"}, agentSource); err != nil {
		t.Fatal(err)
	}
	name, on := "x", true
	_, _, err := m.SaveAgentPlugin("mine", PluginEdit{Name: &name, Enabled: &on}, "mcp:test", fromAgent, Consent{})
	if need, ok := needs(err); !ok || need != (Consent{Enable: true, UserPlugin: true}) {
		t.Fatalf("未答应就改: %v", err)
	}
	var ce *ConsentError
	if errors.As(err, &ce) && ce.Current.Name != "Mine" {
		t.Errorf("要改动的插件 %+v", ce.Current)
	}
	if got, err := m.AgentPlugin("mine"); err != nil || got.Name != "Mine" || got.Enabled {
		t.Errorf("插件应保持原样: %+v, %v", got, err)
	}
	info, _, err := m.SaveAgentPlugin("mine", PluginEdit{Name: &name}, "mcp:test", fromAgent, Consent{UserPlugin: true})
	if err != nil || info.Name != "x" || info.CreatedBy != "" {
		t.Errorf("答应后: %+v, %v", info, err)
	}
	if _, err := m.DeleteAgentPlugin("missing"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("不存在的插件: %v", err)
	}
	deleted, err := m.DeleteAgentPlugin("mine")
	if err != nil || deleted.ID != "mine" || dirExists(filepath.Join(m.dir, "mine")) {
		t.Errorf("删除 %+v, %v", deleted, err)
	}
}

// TestForeignSourceCountsAsUserPlugin 来源不是 MCP 格式的插件（例如手写进 plugin.json 的）按用户的插件对待。
func TestForeignSourceCountsAsUserPlugin(t *testing.T) {
	dir := t.TempDir()
	m := NewManager(pipeline.New(nil, nil), dir, nil, nil)
	t.Cleanup(m.Close)
	createAgent(t, m, "hand")
	man, err := loadManifest(filepath.Join(dir, "hand"))
	if err != nil {
		t.Fatal(err)
	}
	man.CreatedBy = "script:deploy"
	if err := writeManifest(filepath.Join(dir, "hand"), man); err != nil {
		t.Fatal(err)
	}
	if err := m.LoadAll(); err != nil {
		t.Fatal(err)
	}
	name := "x"
	_, _, err = m.SaveAgentPlugin("hand", PluginEdit{Name: &name}, "mcp:test", fromAgent, Consent{})
	if need, ok := needs(err); !ok || need != (Consent{UserPlugin: true}) {
		t.Errorf("来源不是 MCP 的插件: %v", err)
	}
}

// TestCreatedByRoundTrip 来源经清单落盘，重启后照样在；界面的新建、编辑与启停改不了它。
func TestCreatedByRoundTrip(t *testing.T) {
	dir := t.TempDir()
	m := NewManager(pipeline.New(nil, nil), dir, nil, nil)
	createAgent(t, m, "agent")
	if err := m.UpdateManifest("agent", map[string]any{"name": "UI", "createdBy": ""}); err != nil {
		t.Fatal(err)
	}
	if err := m.SavePluginSource("agent", agentSource+"\n"); err != nil {
		t.Fatal(err)
	}
	if err := m.EnablePlugin("agent", true); err != nil {
		t.Fatal(err)
	}
	if _, err := m.CreatePlugin(map[string]any{"id": "forged", "createdBy": "mcp:forged"}, agentSource); err != nil {
		t.Fatal(err)
	}
	m.Close()

	reloaded := NewManager(pipeline.New(nil, nil), dir, nil, nil)
	t.Cleanup(reloaded.Close)
	if err := reloaded.LoadAll(); err != nil {
		t.Fatal(err)
	}
	if got, _ := reloaded.AgentPlugin("agent"); got.CreatedBy != "mcp:test" || got.Name != "UI" {
		t.Errorf("重启后 %+v", got)
	}
	if got, _ := reloaded.AgentPlugin("forged"); got.CreatedBy != "" {
		t.Errorf("界面新建的插件不应带来源: %+v", got)
	}
	if listed := find(reloaded.ListPlugins(), "agent"); listed["createdBy"] != "mcp:test" {
		t.Errorf("列表 %v", listed)
	}
}

// TestFailedAgentPlugin 加载失败的插件不能更新，可以按目录里清单的来源删除。
func TestFailedAgentPlugin(t *testing.T) {
	dir := t.TempDir()
	m := NewManager(pipeline.New(nil, nil), dir, nil, nil)
	createAgent(t, m, "agent")
	if err := os.WriteFile(filepath.Join(dir, "agent", "index.js"), []byte("function ("), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := m.LoadAll(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	got, err := m.AgentPlugin("agent")
	if err != nil || got.Error == "" || got.CreatedBy != "mcp:test" {
		t.Fatalf("加载失败的插件 %+v, %v", got, err)
	}
	name := "x"
	if _, _, err := m.SaveAgentPlugin("agent", PluginEdit{Name: &name}, "mcp:test", fromAgent, Consent{}); !errors.Is(err, ErrPluginFailed) {
		t.Errorf("更新: %v", err)
	}
	if infos := m.Infos(); len(infos) != 1 || infos[0].CreatedBy != "mcp:test" {
		t.Errorf("插件列表 %+v", infos)
	}
	if p := find(m.ListPlugins(), "agent"); p["createdBy"] != "mcp:test" {
		t.Errorf("界面的插件列表 %+v", p)
	}
	if _, err := m.DeleteAgentPlugin("agent"); err != nil || dirExists(filepath.Join(dir, "agent")) {
		t.Errorf("删除: %v", err)
	}
}

// TestPluginsChangedEvent 每次增删改与启停都通知界面，界面的写入也一样。
func TestPluginsChangedEvent(t *testing.T) {
	var n atomic.Int32
	var m *Manager
	// 界面收到通知就来查列表，通知时不能还持有表锁。
	m = NewManager(pipeline.New(nil, nil), t.TempDir(), nil, func(eventType string, _ any) {
		if eventType == "plugins_changed" {
			n.Add(1)
			m.ListPlugins()
		}
	})
	t.Cleanup(m.Close)
	steps := []func() error{
		func() error {
			_, _, err := m.SaveAgentPlugin("agent", agentEdit(), "mcp:test", fromAgent, Consent{})
			return err
		},
		func() error {
			on := true
			_, _, err := m.SaveAgentPlugin("agent", PluginEdit{Enabled: &on}, "mcp:test", fromAgent, Consent{Enable: true})
			return err
		},
		func() error { return m.EnablePlugin("agent", false) },
		func() error { return m.SavePluginSource("agent", agentSource) },
		func() error { return m.UpdateManifest("agent", map[string]any{"name": "n"}) },
		func() error { _, err := m.CreatePlugin(map[string]any{"id": "ui"}, ""); return err },
		func() error { return m.DeletePlugin("ui") },
		func() error { _, err := m.DeleteAgentPlugin("agent"); return err },
	}
	for i, step := range steps {
		if err := step(); err != nil {
			t.Fatalf("第 %d 步: %v", i, err)
		}
		if got := n.Load(); got != int32(i+1) {
			t.Fatalf("第 %d 步后通知 %d 次", i, got)
		}
	}
	if _, _, err := m.SaveAgentPlugin("missing", PluginEdit{}, "mcp:test", fromAgent, Consent{}); err == nil || n.Load() != int32(len(steps)) {
		t.Errorf("失败的写入不应通知: %v", err)
	}
}

// TestAgentPluginWriteFailureKeepsOldFiles 源码或清单写不进去时，磁盘上的插件仍是改动前的样子，运行中的插件不变。
func TestAgentPluginWriteFailureKeepsOldFiles(t *testing.T) {
	for _, file := range []string{"index.js", "plugin.json"} {
		t.Run(file, func(t *testing.T) {
			m := newTestManager(t)
			createAgent(t, m, "agent")
			dir := filepath.Join(m.dir, "agent")
			// 临时文件的位置被同名目录占了，写这个文件就会失败。
			tmp := filepath.Join(dir, file+".tmp")
			if err := os.Mkdir(tmp, 0o755); err != nil {
				t.Fatal(err)
			}
			source, name := agentSource+"\n", "Renamed"
			_, _, err := m.SaveAgentPlugin("agent", PluginEdit{Source: &source, Name: &name}, "mcp:test", fromAgent, Consent{})
			if err == nil || strings.ContainsFunc(err.Error(), func(r rune) bool { return r > unicode.MaxASCII }) {
				t.Fatalf("写不进去时应报英文错误: %v", err)
			}
			if err := os.Remove(tmp); err != nil {
				t.Fatal(err)
			}
			if man, _ := loadManifest(dir); man.Name != "Agent" {
				t.Errorf("磁盘上的清单 %+v", man)
			}
			if got := readSource(t, m, "agent"); got != agentSource {
				t.Errorf("磁盘上的源码 %q", got)
			}
			if got, _ := m.AgentPlugin("agent"); got.Name != "Agent" {
				t.Errorf("运行中的插件 %+v", got)
			}
		})
	}
}

// TestAgentPluginSourceUntouchedOnManifestEdit 只改清单时不重写源码。
func TestAgentPluginSourceUntouchedOnManifestEdit(t *testing.T) {
	m := newTestManager(t)
	createAgent(t, m, "agent")
	entry := filepath.Join(m.dir, "agent", "index.js")
	old := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(entry, old, old); err != nil {
		t.Fatal(err)
	}
	name := "Renamed"
	if _, _, err := m.SaveAgentPlugin("agent", PluginEdit{Name: &name}, "mcp:test", fromAgent, Consent{}); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(entry); err != nil || !info.ModTime().Equal(old) {
		t.Errorf("源码被重写了: %v %v", info.ModTime(), err)
	}
}

// TestEnableNeedsConsent 启用关着的插件要用户答应，是否关着在管理器的锁里判断。
func TestEnableNeedsConsent(t *testing.T) {
	m := newTestManager(t)
	createAgent(t, m, "agent")
	on := true
	_, _, err := m.SaveAgentPlugin("agent", PluginEdit{Enabled: &on}, "mcp:test", fromAgent, Consent{})
	if need, ok := needs(err); !ok || need != (Consent{Enable: true}) {
		t.Fatalf("未答应就启用: %v", err)
	}
	if runsLive(m.pipe, "https://api.example.com/") {
		t.Fatal("未答应的插件不应在线上运行")
	}
	if _, _, err := m.SaveAgentPlugin("agent", PluginEdit{Enabled: &on}, "mcp:test", fromAgent, Consent{Enable: true}); err != nil {
		t.Fatal(err)
	}
	// 已经开着时不用答应。
	prio := 7
	if _, _, err := m.SaveAgentPlugin("agent", PluginEdit{Enabled: &on, Priority: &prio}, "mcp:test", fromAgent, Consent{}); err != nil {
		t.Errorf("已启用的插件: %v", err)
	}
}

// TestAgentPluginZeroPriority 优先级 0 按默认的 100 存，重启前后执行顺序一样。
func TestAgentPluginZeroPriority(t *testing.T) {
	m := newTestManager(t)
	createAgent(t, m, "agent")
	zero := 0
	info, _, err := m.SaveAgentPlugin("agent", PluginEdit{Priority: &zero}, "mcp:test", fromAgent, Consent{})
	if err != nil || info.Priority != 100 {
		t.Fatalf("优先级 %d, %v", info.Priority, err)
	}
}
