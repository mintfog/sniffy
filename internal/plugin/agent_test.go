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

func agentManifest(id string) Manifest {
	return Manifest{ID: id, Name: "Agent", CreatedBy: "mcp:test", Enabled: true}
}

func ownsAll(string) error { return nil }

// runsLive 经线上管道发一个请求，返回 agentSource 有没有改它。
func runsLive(pipe *pipeline.Pipeline, url string) bool {
	f := &flow.Flow{Request: &flow.Request{Method: "GET", URL: url, Header: map[string][]string{}}}
	pipe.OnRequest(context.Background(), f)
	return f.Request.Header["X-Agent"] != nil
}

var errNotOwned = errors.New("not owned")

func ownsAgent(by string) error {
	if strings.HasPrefix(by, "mcp:") {
		return nil
	}
	return errNotOwned
}

func readSource(t *testing.T, m *Manager, id string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(m.dir, id, "index.js"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestCreateAgentPluginStartsDisabled 新建的插件总是不启用，来源随清单落盘。
func TestCreateAgentPluginStartsDisabled(t *testing.T) {
	m := newTestManager(t)
	info, err := m.CreateAgentPlugin(agentManifest("agent"), agentSource)
	if err != nil {
		t.Fatal(err)
	}
	if info.Enabled || info.CreatedBy != "mcp:test" || info.Version != "1.0.0" || info.Priority != 100 {
		t.Errorf("新建结果 %+v", info)
	}
	got, err := m.AgentPlugin("agent")
	if err != nil || got.Enabled {
		t.Errorf("运行中的插件 %+v, %v", got, err)
	}
	if _, err := m.CreateAgentPlugin(agentManifest("agent"), agentSource); !errors.Is(err, ErrPluginExists) {
		t.Errorf("重复的 id: %v", err)
	}
	if _, err := m.CreateAgentPlugin(agentManifest("Bad ID"), agentSource); err == nil {
		t.Error("非法 id 应报错")
	}
	if _, err := m.CreateAgentPlugin(agentManifest("big"), strings.Repeat("x", MaxSandboxSourceBytes+1)); err == nil || dirExists(filepath.Join(m.dir, "big")) {
		t.Errorf("超长源码: %v", err)
	}
}

// TestAgentPluginBuildFailureNotSaved 构建失败的源码不落盘，运行中的插件保持原样。
func TestAgentPluginBuildFailureNotSaved(t *testing.T) {
	m := newTestManager(t)
	var be *BuildError
	if _, err := m.CreateAgentPlugin(agentManifest("broken"), "function ("); !errors.As(err, &be) {
		t.Fatalf("新建: %v", err)
	}
	if dirExists(filepath.Join(m.dir, "broken")) {
		t.Error("构建失败的插件不应留下目录")
	}

	if _, err := m.CreateAgentPlugin(agentManifest("agent"), agentSource); err != nil {
		t.Fatal(err)
	}
	bad, name := "function (", "Renamed"
	if _, err := m.UpdateAgentPlugin("agent", PluginEdit{Source: &bad, Name: &name}, ownsAll, true); !errors.As(err, &be) {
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
	man := agentManifest("agent")
	man.Settings = map[string]any{"k": "v"}
	if _, err := m.CreateAgentPlugin(man, agentSource); err != nil {
		t.Fatal(err)
	}
	on, prio, hosts := true, 7, []string{"https://api.example.com/*"}
	info, err := m.UpdateAgentPlugin("agent", PluginEdit{Enabled: &on, Priority: &prio, Whitelist: &hosts}, ownsAll, true)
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

// TestAgentPluginOwnership owns 拒绝时更新与删除都不生效。
func TestAgentPluginOwnership(t *testing.T) {
	m := newTestManager(t)
	if _, err := m.CreatePlugin(map[string]any{"id": "mine", "name": "Mine"}, agentSource); err != nil {
		t.Fatal(err)
	}
	name := "x"
	if _, err := m.UpdateAgentPlugin("mine", PluginEdit{Name: &name}, ownsAgent, true); !errors.Is(err, errNotOwned) {
		t.Errorf("更新: %v", err)
	}
	if _, err := m.DeleteAgentPlugin("mine", ownsAgent); !errors.Is(err, errNotOwned) {
		t.Errorf("删除: %v", err)
	}
	if got, err := m.AgentPlugin("mine"); err != nil || got.Name != "Mine" {
		t.Errorf("插件应保持原样: %+v, %v", got, err)
	}
	if _, err := m.DeleteAgentPlugin("missing", ownsAll); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("不存在的插件: %v", err)
	}
	deleted, err := m.DeleteAgentPlugin("mine", ownsAll)
	if err != nil || deleted.ID != "mine" || dirExists(filepath.Join(m.dir, "mine")) {
		t.Errorf("删除 %+v, %v", deleted, err)
	}
}

// TestCreatedByRoundTrip 来源经清单落盘，重启后照样在；界面的新建、编辑与启停改不了它。
func TestCreatedByRoundTrip(t *testing.T) {
	dir := t.TempDir()
	m := NewManager(pipeline.New(nil, nil), dir, nil, nil)
	if _, err := m.CreateAgentPlugin(agentManifest("agent"), agentSource); err != nil {
		t.Fatal(err)
	}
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
	if _, err := m.CreateAgentPlugin(agentManifest("agent"), agentSource); err != nil {
		t.Fatal(err)
	}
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
	if _, err := m.UpdateAgentPlugin("agent", PluginEdit{Name: &name}, ownsAll, true); !errors.Is(err, ErrPluginFailed) {
		t.Errorf("更新: %v", err)
	}
	if infos := m.Infos(); len(infos) != 1 || infos[0].CreatedBy != "mcp:test" {
		t.Errorf("插件列表 %+v", infos)
	}
	if p := find(m.ListPlugins(), "agent"); p["createdBy"] != "mcp:test" {
		t.Errorf("界面的插件列表 %+v", p)
	}
	if _, err := m.DeleteAgentPlugin("agent", ownsAgent); err != nil || dirExists(filepath.Join(dir, "agent")) {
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
		func() error { _, err := m.CreateAgentPlugin(agentManifest("agent"), agentSource); return err },
		func() error {
			on := true
			_, err := m.UpdateAgentPlugin("agent", PluginEdit{Enabled: &on}, ownsAll, true)
			return err
		},
		func() error { return m.EnablePlugin("agent", false) },
		func() error { return m.SavePluginSource("agent", agentSource) },
		func() error { return m.UpdateManifest("agent", map[string]any{"name": "n"}) },
		func() error { _, err := m.CreatePlugin(map[string]any{"id": "ui"}, ""); return err },
		func() error { return m.DeletePlugin("ui") },
		func() error { _, err := m.DeleteAgentPlugin("agent", ownsAll); return err },
	}
	for i, step := range steps {
		if err := step(); err != nil {
			t.Fatalf("第 %d 步: %v", i, err)
		}
		if got := n.Load(); got != int32(i+1) {
			t.Fatalf("第 %d 步后通知 %d 次", i, got)
		}
	}
	if _, err := m.UpdateAgentPlugin("missing", PluginEdit{}, ownsAll, true); err == nil || n.Load() != int32(len(steps)) {
		t.Errorf("失败的写入不应通知: %v", err)
	}
}

// TestAgentPluginWriteFailureKeepsOldFiles 源码或清单写不进去时，磁盘上的插件仍是改动前的样子，运行中的插件不变。
func TestAgentPluginWriteFailureKeepsOldFiles(t *testing.T) {
	for _, file := range []string{"index.js", "plugin.json"} {
		t.Run(file, func(t *testing.T) {
			m := newTestManager(t)
			if _, err := m.CreateAgentPlugin(agentManifest("agent"), agentSource); err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(m.dir, "agent")
			// 临时文件的位置被同名目录占了，写这个文件就会失败。
			tmp := filepath.Join(dir, file+".tmp")
			if err := os.Mkdir(tmp, 0o755); err != nil {
				t.Fatal(err)
			}
			source, name := agentSource+"\n", "Renamed"
			_, err := m.UpdateAgentPlugin("agent", PluginEdit{Source: &source, Name: &name}, ownsAll, true)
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
	if _, err := m.CreateAgentPlugin(agentManifest("agent"), agentSource); err != nil {
		t.Fatal(err)
	}
	entry := filepath.Join(m.dir, "agent", "index.js")
	old := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(entry, old, old); err != nil {
		t.Fatal(err)
	}
	name := "Renamed"
	if _, err := m.UpdateAgentPlugin("agent", PluginEdit{Name: &name}, ownsAll, true); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(entry); err != nil || !info.ModTime().Equal(old) {
		t.Errorf("源码被重写了: %v %v", info.ModTime(), err)
	}
}

// TestEnableNeedsConfirmation 启用关着的插件要调用方拿到确认，是否关着在管理器的锁里判断。
func TestEnableNeedsConfirmation(t *testing.T) {
	m := newTestManager(t)
	if _, err := m.CreateAgentPlugin(agentManifest("agent"), agentSource); err != nil {
		t.Fatal(err)
	}
	on := true
	if _, err := m.UpdateAgentPlugin("agent", PluginEdit{Enabled: &on}, ownsAll, false); !errors.Is(err, ErrEnableUnconfirmed) {
		t.Fatalf("未确认就启用: %v", err)
	}
	if runsLive(m.pipe, "https://api.example.com/") {
		t.Fatal("未确认的插件不应在线上运行")
	}
	if _, err := m.UpdateAgentPlugin("agent", PluginEdit{Enabled: &on}, ownsAll, true); err != nil {
		t.Fatal(err)
	}
	// 已经开着时不用确认。
	prio := 7
	if _, err := m.UpdateAgentPlugin("agent", PluginEdit{Enabled: &on, Priority: &prio}, ownsAll, false); err != nil {
		t.Errorf("已启用的插件: %v", err)
	}
}

// TestAgentPluginZeroPriority 优先级 0 按默认的 100 存，重启前后执行顺序一样。
func TestAgentPluginZeroPriority(t *testing.T) {
	m := newTestManager(t)
	if _, err := m.CreateAgentPlugin(agentManifest("agent"), agentSource); err != nil {
		t.Fatal(err)
	}
	zero := 0
	info, err := m.UpdateAgentPlugin("agent", PluginEdit{Priority: &zero}, ownsAll, true)
	if err != nil || info.Priority != 100 {
		t.Fatalf("优先级 %d, %v", info.Priority, err)
	}
}
