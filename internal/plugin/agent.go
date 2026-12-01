// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package plugin

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// MCP 写插件时的错误，文案面向模型。
var (
	ErrPluginDirTaken = errors.New("the plugins folder already has a directory with this id that isn't a plugin Sniffy loaded; pick another id")
	ErrPluginFailed   = errors.New("this plugin failed to load, so it can't be changed here; the user can fix it in Sniffy, or delete_plugin removes it")
)

// Consent 是保存插件时用户答应过的事。
type Consent struct {
	// Enable 是启用此刻关着的插件，包括新建时就启用。
	Enable bool
	// UserPlugin 是改动用户自己装的插件，即来源不是 MCP 的：在 Sniffy 里创建或手动放进目录的。
	UserPlugin bool
}

// ConsentError 是保存还要用户答应 Need 里为真的事，什么也没改。Current 是要改动的插件，新建时为零值。
type ConsentError struct {
	Need    Consent
	Current Info
}

func (e *ConsentError) Error() string { return "saving this plugin needs the user's confirmation" }

// BuildError 是插件源码构建失败，Err 是脚本引擎的原始错误。
type BuildError struct{ Err error }

func (e *BuildError) Error() string { return "the plugin does not build: " + e.Err.Error() }
func (e *BuildError) Unwrap() error { return e.Err }

// PluginEdit 是 MCP 对插件的改动，为空的字段保持原样。
type PluginEdit struct {
	Source                     *string
	Name, Version, Description *string
	Enabled                    *bool
	Priority                   *int
	Whitelist, Blacklist       *[]string
	Settings                   map[string]any
}

func (e PluginEdit) apply(m *Manifest) {
	setIf(&m.Name, e.Name)
	setIf(&m.Version, e.Version)
	setIf(&m.Description, e.Description)
	setIf(&m.Enabled, e.Enabled)
	setIf(&m.Priority, e.Priority)
	// 清单里的 0 在重启加载时按 100 处理，这里先换掉，免得重启后执行顺序变了。
	if m.Priority == 0 {
		m.Priority = 100
	}
	setIf(&m.Whitelist, e.Whitelist)
	setIf(&m.Blacklist, e.Blacklist)
	if e.Settings != nil {
		m.Settings = e.Settings
	}
}

func setIf[T any](dst *T, v *T) {
	if v != nil {
		*dst = *v
	}
}

// SaveAgentPlugin 按 id 新建或改动 MCP 的插件：id 已有插件时在它的清单副本上套用 edit，否则新建。
// 判断与写入在同一把锁里，构建失败时磁盘与运行中的插件都不变。新建的来源记为 createdBy，改动不改来源。
// fromAgent 判断已有插件的来源是不是 MCP，来源的格式由调用方定。
// 要做 consent 里没答应的事时返回 *ConsentError，调用方问过用户后带上它的 Need 重来。
func (m *Manager) SaveAgentPlugin(id string, edit PluginEdit, createdBy string, fromAgent func(createdBy string) bool, consent Consent) (info Info, created bool, err error) {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	if !idPattern.MatchString(id) {
		return Info{}, false, fmt.Errorf("id %q must be 1 to 64 lowercase letters, digits, _ or -, starting with a letter or digit", id)
	}
	if edit.Source != nil && len(*edit.Source) > MaxSandboxSourceBytes {
		return Info{}, false, fmt.Errorf("the source is %d bytes; a plugin can be at most %d", len(*edit.Source), MaxSandboxSourceBytes)
	}
	// agentPlugin 只在 id 不存在时出错。
	current, err := m.agentPlugin(id)
	exists := err == nil
	switch {
	case !exists && edit.Source == nil:
		return Info{}, false, errors.New("source is required for a new plugin")
	case current.Error != "":
		return Info{}, false, ErrPluginFailed
	}
	turnOn := edit.Enabled != nil && *edit.Enabled
	need := Consent{
		Enable:     turnOn && !current.Enabled && !consent.Enable,
		UserPlugin: exists && !fromAgent(current.CreatedBy) && !consent.UserPlugin,
	}
	if need != (Consent{}) {
		return Info{}, false, &ConsentError{Need: need, Current: current}
	}
	if !exists {
		info, err = m.createAgentPluginLocked(id, edit, createdBy)
		return info, err == nil, err
	}
	info, err = m.updateAgentPluginLocked(current, edit)
	return info, false, err
}

// createAgentPluginLocked 新建插件，edit.Source 已由 SaveAgentPlugin 确认不为空。
func (m *Manager) createAgentPluginLocked(id string, edit PluginEdit, createdBy string) (Info, error) {
	man := Manifest{ID: id, Runtime: "js", Entry: "index.js", CreatedBy: createdBy}
	edit.apply(&man)
	if man.Name == "" {
		man.Name = id
	}
	if man.Version == "" {
		man.Version = "1.0.0"
	}
	dir := filepath.Join(m.dir, id)
	if dirExists(dir) {
		return Info{}, ErrPluginDirTaken
	}
	if err := os.MkdirAll(m.dir, 0o755); err != nil {
		return Info{}, fmt.Errorf("can't create the plugins directory: %v", err)
	}
	// 目录得是这次新建的，构建失败时才能放心整个删掉。
	if err := os.Mkdir(dir, 0o755); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return Info{}, ErrPluginDirTaken
		}
		return Info{}, fmt.Errorf("can't create the plugin directory: %v", err)
	}
	np, err := m.buildPlugin(dir, man, *edit.Source, nil)
	if err != nil {
		_ = os.RemoveAll(dir)
		return Info{}, &BuildError{Err: err}
	}
	err = writeSource(dir, man.Entry, *edit.Source)
	if err == nil {
		err = writeManifest(dir, man)
	}
	if err != nil {
		np.Close()
		_ = os.RemoveAll(dir)
		return Info{}, err
	}
	m.mu.Lock()
	m.plugins[id] = &loaded{manifest: man, dir: dir, plugin: np}
	m.mu.Unlock()
	m.rebuildPipeline()
	m.changed()
	return Info{Manifest: man, Enabled: man.Enabled}, nil
}

func (m *Manager) updateAgentPluginLocked(current Info, edit PluginEdit) (Info, error) {
	m.mu.RLock()
	l := m.plugins[current.ID]
	m.mu.RUnlock()
	man := l.manifest
	edit.apply(&man)
	oldSource, err := currentSource(l)
	if err != nil {
		return Info{}, err
	}
	source := oldSource
	if edit.Source != nil {
		source = *edit.Source
	}
	np, err := m.buildPlugin(l.dir, man, source, l.plugin.Snapshot())
	if err != nil {
		return Info{}, &BuildError{Err: err}
	}
	if err := updateFiles(l.dir, man, source, oldSource); err != nil {
		np.Close()
		return Info{}, err
	}
	m.swap(current.ID, &loaded{manifest: man, dir: l.dir, plugin: np})
	m.changed()
	return Info{Manifest: man, Enabled: man.Enabled}, nil
}

// currentSource 读磁盘上现有的入口脚本。
func currentSource(l *loaded) (string, error) {
	entryFile, err := entryPath(l.dir, l.manifest.Entry)
	if err != nil {
		return "", errBadEntry
	}
	old, err := os.ReadFile(entryFile)
	if err != nil {
		return "", fmt.Errorf("can't read the plugin source: %v", err)
	}
	return string(old), nil
}

// DeleteAgentPlugin 删除插件，返回删掉的插件。
func (m *Manager) DeleteAgentPlugin(id string) (Info, error) {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	info, err := m.agentPlugin(id)
	if err != nil {
		return Info{}, err
	}
	if err := m.deleteLocked(id); err != nil {
		// 管理器的错误文案是中文，给模型的换成英文。
		return Info{}, errors.New("can't delete the plugin directory; the user can delete the plugin in Sniffy")
	}
	return info, nil
}

// AgentPlugin 返回一个插件的清单与状态，供 MCP 在删除前向用户说明要删的是哪个。
func (m *Manager) AgentPlugin(id string) (Info, error) {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	return m.agentPlugin(id)
}

// agentPlugin 要在 opMu 里调用。
func (m *Manager) agentPlugin(id string) (Info, error) {
	m.mu.RLock()
	l, ok := m.plugins[id]
	failure, failed := m.failed[id]
	m.mu.RUnlock()
	switch {
	case ok:
		return Info{Manifest: l.manifest, Enabled: l.plugin.Enabled()}, nil
	case failed:
		return Info{Manifest: m.failedManifest(id), Error: failure}, nil
	}
	return Info{}, notFound(id)
}

// errBadEntry 是清单里的入口脚本不是插件目录下的普通文件，只会出现在用户自己装的插件上。
var errBadEntry = errors.New("the plugin's entry script must be a plain file in the plugin directory; the user can fix plugin.json in Sniffy")

// updateFiles 落盘更新：源码变了才写，先写源码再写清单；清单写不成时把源码改回去，
// 磁盘上的插件仍能照原样加载。
func updateFiles(dir string, man Manifest, source, oldSource string) error {
	if source != oldSource {
		if err := writeSource(dir, man.Entry, source); err != nil {
			return err
		}
	}
	err := writeManifest(dir, man)
	if err != nil && source != oldSource {
		_ = writeSource(dir, man.Entry, oldSource)
	}
	return err
}

// writeSource 经临时文件改名写入口脚本，写到一半失败时原文件不受影响。
func writeSource(dir, entry, source string) error {
	entryFile, err := entryPath(dir, entry)
	if err != nil {
		return errBadEntry
	}
	tmp := entryFile + ".tmp"
	if err := os.WriteFile(tmp, []byte(source), 0o644); err != nil {
		return fmt.Errorf("can't save the plugin source: %v", err)
	}
	if err := os.Rename(tmp, entryFile); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("can't save the plugin source: %v", err)
	}
	return nil
}

func writeManifest(dir string, man Manifest) error {
	data, err := json.MarshalIndent(man, "", "  ")
	if err != nil {
		return fmt.Errorf("can't encode the plugin manifest: %v", err)
	}
	if err := writeManifestFile(dir, data); err != nil {
		return fmt.Errorf("can't save the plugin manifest: %v", err)
	}
	return nil
}
