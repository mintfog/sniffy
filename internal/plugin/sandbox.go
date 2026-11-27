// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package plugin

import (
	"fmt"
	"sort"
	"time"

	"github.com/mintfog/sniffy/internal/plugin/js"
)

// MaxSandboxSourceBytes 是试运行时插件源码的长度上限。
const MaxSandboxSourceBytes = 256 << 10

// sandboxTimeout 与已安装插件的单次钩子预算相同，试运行的耗时才有参考价值。
const sandboxTimeout = 100 * time.Millisecond

// NewSandbox 用源码与 settings 构建一个只用于试运行的插件：不注册进管道，store 只在内存，日志不推给界面。
// 调用方用完后 Close。
func NewSandbox(source string, settings map[string]any, logger Logger) (*js.Plugin, error) {
	if len(source) > MaxSandboxSourceBytes {
		return nil, badInput(fmt.Errorf("插件源码 %d 字节，超过试运行的上限 %d 字节", len(source), MaxSandboxSourceBytes))
	}
	p, err := js.NewPlugin(js.Config{
		ID:       "sandbox",
		Name:     "sandbox",
		Priority: 100,
		Enabled:  true,
		Settings: settings,
		Source:   source,
		Timeout:  sandboxTimeout,
	}, logger)
	if err != nil {
		return nil, badInput(err)
	}
	return p, nil
}

// Info 是一个插件的清单与运行状态。加载失败的插件只有 ID、名称与 Error。
type Info struct {
	Manifest
	Enabled bool          `json:"enabled"`
	Error   string        `json:"error,omitempty"`
	Logs    []js.LogEntry `json:"logs,omitempty"`
}

// Infos 列出全部插件，按 ID 排序；不带日志。
func (m *Manager) Infos() []Info {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]Info, 0, len(m.plugins)+len(m.failed))
	for _, l := range m.plugins {
		out = append(out, Info{Manifest: l.manifest, Enabled: l.plugin.Enabled()})
	}
	for name, errMsg := range m.failed {
		out = append(out, Info{Manifest: Manifest{ID: name, Name: name}, Error: errMsg})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Detail 返回一个已加载插件的清单、运行状态、最近日志与源码。
func (m *Manager) Detail(id string) (Info, string, error) {
	m.mu.RLock()
	l, ok := m.plugins[id]
	failed, isFailed := m.failed[id]
	m.mu.RUnlock()
	switch {
	case isFailed:
		return Info{Manifest: Manifest{ID: id, Name: id}, Error: failed}, "", nil
	case !ok:
		return Info{}, "", notFound(id)
	}
	source, err := m.GetPluginSource(id)
	if err != nil {
		return Info{}, "", err
	}
	return Info{Manifest: l.manifest, Enabled: l.plugin.Enabled(), Logs: l.plugin.Logs()}, source, nil
}
