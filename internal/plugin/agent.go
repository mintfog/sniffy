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
	ErrPluginExists = errors.New("a plugin with this id already exists; pick another id")
	ErrPluginFailed = errors.New("this plugin failed to load, so it can't be changed here; the user can fix it in Sniffy, or delete_plugin removes it")
	// ErrEnableUnconfirmed 是要启用一个此刻关着的插件，而调用方没有拿到用户的确认。
	ErrEnableUnconfirmed = errors.New("turning this plugin on needs the user's confirmation")
)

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

// CreateAgentPlugin 新建 MCP 的插件。新插件总是不启用，启用要经 UpdateAgentPlugin 单独一步。
func (m *Manager) CreateAgentPlugin(man Manifest, source string) (Info, error) {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	if !idPattern.MatchString(man.ID) {
		return Info{}, fmt.Errorf("id %q must be 1 to 64 lowercase letters, digits, _ or -, starting with a letter or digit", man.ID)
	}
	if len(source) > MaxSandboxSourceBytes {
		return Info{}, fmt.Errorf("the source is %d bytes; a plugin can be at most %d", len(source), MaxSandboxSourceBytes)
	}
	dir := filepath.Join(m.dir, man.ID)
	m.mu.RLock()
	_, loadedOK := m.plugins[man.ID]
	_, failedOK := m.failed[man.ID]
	m.mu.RUnlock()
	if loadedOK || failedOK || dirExists(dir) {
		return Info{}, ErrPluginExists
	}
	man.Runtime, man.Entry, man.Enabled = "js", "index.js", false
	if man.Version == "" {
		man.Version = "1.0.0"
	}
	if man.Priority == 0 {
		man.Priority = 100
	}
	if err := os.MkdirAll(m.dir, 0o755); err != nil {
		return Info{}, fmt.Errorf("can't create the plugins directory: %v", err)
	}
	// 目录得是这次新建的，构建失败时才能放心整个删掉。
	if err := os.Mkdir(dir, 0o755); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return Info{}, ErrPluginExists
		}
		return Info{}, fmt.Errorf("can't create the plugin directory: %v", err)
	}
	np, err := m.buildPlugin(dir, man, source, nil)
	if err != nil {
		_ = os.RemoveAll(dir)
		return Info{}, &BuildError{Err: err}
	}
	err = writeSource(dir, man.Entry, source)
	if err == nil {
		err = writeManifest(dir, man)
	}
	if err != nil {
		np.Close()
		_ = os.RemoveAll(dir)
		return Info{}, err
	}
	m.mu.Lock()
	m.plugins[man.ID] = &loaded{manifest: man, dir: dir, plugin: np}
	m.mu.Unlock()
	m.rebuildPipeline()
	m.changed()
	return Info{Manifest: man}, nil
}

// UpdateAgentPlugin 在插件清单的副本上套用改动，用新源码或原有源码构建成功后再落盘并热重载。
// 构建失败时磁盘与运行中的插件都不变。owns 检查归属；来源不随更新改变。
// 改动要启用此刻关着的插件时，enableConfirmed 须为真，否则返回 ErrEnableUnconfirmed：
// 是否关着在锁里判断，调用方收到这个错误再去问用户，答应后带 true 重来。
func (m *Manager) UpdateAgentPlugin(id string, edit PluginEdit, owns func(createdBy string) error, enableConfirmed bool) (Info, error) {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	current, err := m.agentPlugin(id)
	if err != nil {
		return Info{}, err
	}
	if err := owns(current.CreatedBy); err != nil {
		return Info{}, err
	}
	if current.Error != "" {
		return Info{}, ErrPluginFailed
	}
	if edit.Enabled != nil && *edit.Enabled && !current.Enabled && !enableConfirmed {
		return Info{}, ErrEnableUnconfirmed
	}
	m.mu.RLock()
	l := m.plugins[id]
	m.mu.RUnlock()
	man := l.manifest
	edit.apply(&man)
	oldSource, err := currentSource(l)
	if err != nil {
		return Info{}, err
	}
	source := oldSource
	if edit.Source != nil {
		if len(*edit.Source) > MaxSandboxSourceBytes {
			return Info{}, fmt.Errorf("the source is %d bytes; a plugin can be at most %d", len(*edit.Source), MaxSandboxSourceBytes)
		}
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
	m.swap(id, &loaded{manifest: man, dir: l.dir, plugin: np})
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

// DeleteAgentPlugin 删除插件，返回删掉的插件。owns 检查归属。
func (m *Manager) DeleteAgentPlugin(id string, owns func(createdBy string) error) (Info, error) {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	info, err := m.agentPlugin(id)
	if err != nil {
		return Info{}, err
	}
	if err := owns(info.CreatedBy); err != nil {
		return Info{}, err
	}
	if err := m.deleteLocked(id); err != nil {
		// 管理器的错误文案是中文，给模型的换成英文。
		return Info{}, errors.New("can't delete the plugin directory; the user can delete the plugin in Sniffy")
	}
	return info, nil
}

// AgentPlugin 返回一个插件的清单与状态，供 MCP 在改动前看它的归属与是否启用。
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
