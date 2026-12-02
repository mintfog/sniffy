// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package plugin

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// Manifest 是插件目录下 plugin.json 的结构。
type Manifest struct {
	ID          string         `json:"id"`
	Name        string         `json:"name"`
	Version     string         `json:"version"`
	Author      string         `json:"author"`
	Description string         `json:"description"`
	Runtime     string         `json:"runtime"` // 目前仅 "js"
	Entry       string         `json:"entry"`   // 脚本文件名,默认 index.js
	Enabled     bool           `json:"enabled"`
	Priority    int            `json:"priority"`
	Whitelist   []string       `json:"whitelist,omitempty"`
	Blacklist   []string       `json:"blacklist,omitempty"`
	Settings    map[string]any `json:"settings,omitempty"`
	// SettingsSchema 由插件作者声明,驱动配置页按字段类型渲染表单;为空时配置页回退到裸 JSON 编辑。
	// 仅描述 Settings 的字段,不参与脚本运行时(脚本读到的仍是 Settings 值)。
	SettingsSchema []SettingField `json:"settingsSchema,omitempty"`
	// CreatedBy 是插件的来源，MCP 创建的形如 mcp:Claude Code，界面创建与手动放进目录的为空。
	// manifestFromMap 不读它，界面与 REST 改不了来源。
	CreatedBy string `json:"createdBy,omitempty"`
}

// SettingField 描述一个可配置项,供 UI 生成对应类型的输入控件。
type SettingField struct {
	Key         string          `json:"key"`
	Label       string          `json:"label,omitempty"`
	Type        string          `json:"type,omitempty"` // string|text|number|boolean|enum,默认 string
	Description string          `json:"description,omitempty"`
	Default     any             `json:"default,omitempty"`
	Placeholder string          `json:"placeholder,omitempty"`
	Options     []SettingOption `json:"options,omitempty"` // type=enum 的候选项
}

// SettingOption 是枚举配置项的一个候选。
type SettingOption struct {
	Value any    `json:"value"`
	Label string `json:"label,omitempty"`
}

func loadManifest(dir string) (Manifest, error) {
	var m Manifest
	data, err := os.ReadFile(filepath.Join(dir, "plugin.json"))
	if err != nil {
		return m, err
	}
	// Windows PowerShell 5.1 的 Set-Content -Encoding UTF8 与旧版记事本会写入 UTF-8 BOM，
	// encoding/json 不认它，插件会因清单解析失败而加载不了。
	data = bytes.TrimPrefix(data, []byte("\ufeff"))
	if err := json.Unmarshal(data, &m); err != nil {
		return m, err
	}
	if m.Entry == "" {
		m.Entry = "index.js"
	}
	if m.ID == "" {
		m.ID = filepath.Base(dir)
	}
	if m.Priority == 0 {
		m.Priority = 100
	}
	return m, nil
}

func saveManifest(dir string, m Manifest) error {
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	if err := writeManifestFile(dir, data); err != nil {
		return fmt.Errorf("写入 plugin.json: %v", err)
	}
	return nil
}

// writeManifestFile 经临时文件改名写清单，写到一半失败时原清单不受影响。返回的是未加工的错误。
func writeManifestFile(dir string, data []byte) error {
	path := filepath.Join(dir, "plugin.json")
	if err := os.WriteFile(path+".tmp", data, 0o644); err != nil {
		return err
	}
	if err := os.Rename(path+".tmp", path); err != nil {
		_ = os.Remove(path + ".tmp")
		return err
	}
	return nil
}

// manifestFromMap 把前端/传输层传入的 manifest 字段宽松解析为 Manifest。
func manifestFromMap(m map[string]any) Manifest {
	return Manifest{
		ID:             asString(m["id"]),
		Name:           asString(m["name"]),
		Version:        asString(m["version"]),
		Author:         asString(m["author"]),
		Description:    asString(m["description"]),
		Runtime:        asString(m["runtime"]),
		Entry:          asString(m["entry"]),
		Enabled:        asBool(m["enabled"]),
		Priority:       asInt(m["priority"]),
		Whitelist:      asStringSlice(m["whitelist"]),
		Blacklist:      asStringSlice(m["blacklist"]),
		Settings:       asMap(m["settings"]),
		SettingsSchema: asSettingSchema(m["settingsSchema"]),
	}
}

// manifestToMap 把 Manifest 转回 map,供创建后回传 UI。
func manifestToMap(m Manifest) map[string]any {
	return map[string]any{
		"id":             m.ID,
		"name":           m.Name,
		"version":        m.Version,
		"author":         m.Author,
		"description":    m.Description,
		"runtime":        m.Runtime,
		"entry":          m.Entry,
		"enabled":        m.Enabled,
		"priority":       m.Priority,
		"whitelist":      m.Whitelist,
		"blacklist":      m.Blacklist,
		"settings":       m.Settings,
		"settingsSchema": m.SettingsSchema,
		"createdBy":      m.CreatedBy,
	}
}

func asString(v any) string {
	s, _ := v.(string)
	return s
}

func asBool(v any) bool {
	b, _ := v.(bool)
	return b
}

// asInt 兼容 JSON 数字(float64)与各整型。
func asInt(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case int64:
		return int(n)
	}
	return 0
}

func asStringSlice(v any) []string {
	switch s := v.(type) {
	case []string:
		return s
	case []any:
		out := make([]string, 0, len(s))
		for _, e := range s {
			if str, ok := e.(string); ok && str != "" {
				out = append(out, str)
			}
		}
		return out
	}
	return nil
}

func asMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

// asSettingSchema 借 JSON 往返把传输层的松散值规整为 []SettingField,非数组/解析失败均返回 nil。
func asSettingSchema(v any) []SettingField {
	if v == nil {
		return nil
	}
	data, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	var out []SettingField
	if err := json.Unmarshal(data, &out); err != nil {
		return nil
	}
	return out
}
