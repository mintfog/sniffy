// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mintfog/sniffy/internal/plugin"
	"github.com/mintfog/sniffy/internal/service"
)

type savePluginInput struct {
	ID          string         `json:"id" jsonschema:"plugin id: 1 to 64 lowercase letters, digits, _ or -; a new plugin is installed when no plugin has this id"`
	Source      *string        `json:"source,omitempty" jsonschema:"plugin source, at most 256 KiB; required for a new plugin"`
	Enabled     *bool          `json:"enabled,omitempty" jsonschema:"turn the plugin on or off; a new plugin starts off, and turning one on asks the user to confirm when the client supports it"`
	Name        *string        `json:"name,omitempty" jsonschema:"a new plugin defaults to the id"`
	Description *string        `json:"description,omitempty"`
	Version     *string        `json:"version,omitempty" jsonschema:"a new plugin defaults to 1.0.0"`
	Priority    *int           `json:"priority,omitempty" jsonschema:"lower runs first; 0 means the default 100"`
	Whitelist   *[]string      `json:"whitelist,omitempty" jsonschema:"only run on URLs matching one of these patterns; an empty list removes the limit"`
	Blacklist   *[]string      `json:"blacklist,omitempty" jsonschema:"never run on URLs matching one of these patterns"`
	Settings    map[string]any `json:"settings,omitempty" jsonschema:"settings the plugin reads; replaces all settings"`
}

type deletePluginInput struct {
	ID string `json:"id"`
}

// pluginWriteOutput 是写插件后的结果：清单要点，不含源码与设置。
type pluginWriteOutput struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Version   string   `json:"version,omitempty"`
	Enabled   bool     `json:"enabled"`
	Priority  int      `json:"priority"`
	Whitelist []string `json:"whitelist,omitempty"`
	Blacklist []string `json:"blacklist,omitempty"`
	CreatedBy string   `json:"createdBy,omitempty"`
	// Created 表示这次保存新建了插件，否则是改动已有的。
	Created bool `json:"created,omitempty"`
	Deleted bool `json:"deleted,omitempty"`
}

func shownPlugin(info plugin.Info) pluginWriteOutput {
	return pluginWriteOutput{
		ID: info.ID, Name: truncate(info.Name, maxFieldChars), Version: truncate(info.Version, maxFieldChars),
		Enabled: info.Enabled, Priority: info.Priority,
		Whitelist: info.Whitelist, Blacklist: info.Blacklist, CreatedBy: info.CreatedBy,
	}
}

const pluginWriteNote = "URL patterns match the whole URL, scheme and path included; * matches any characters and can appear anywhere, e.g. *.example.com/* or https://api.example.com/*/users. " +
	"test_plugin tries source on a captured session first; get_reference with topic plugin_api describes the API."

var savePluginTool = &sdk.Tool{
	Name:  "save_plugin",
	Title: "Install or change a JS plugin",
	Description: "Save a JS plugin. When no plugin has the id, a new one is installed, off unless enabled is true. " +
		"Otherwise the plugin with that id is changed: fields left out keep their values, settings replaces all settings, " +
		"and values that get_plugins shows redacted can't be written back, so give them in full. " +
		"Changes take effect on live traffic at once; source that does not build is not saved, a running plugin stays as it was, and the error says why. " +
		"Turning a plugin on asks the user first when the client supports it. Changing a plugin the user installed in Sniffy always asks first, and isn't done when the client can't ask. " +
		pluginWriteNote,
	InputSchema: mustSchema[savePluginInput](),
	Annotations: &sdk.ToolAnnotations{DestructiveHint: new(true), OpenWorldHint: new(false)},
}

var deletePluginTool = &sdk.Tool{
	Name:        "delete_plugin",
	Title:       "Delete a JS plugin",
	Description: "Delete a plugin with its source, settings and stored state. The user is asked to confirm when the client supports it.",
	InputSchema: mustSchema[deletePluginInput](),
	Annotations: &sdk.ToolAnnotations{DestructiveHint: new(true), OpenWorldHint: new(false)},
}

func (s *Server) savePlugin(ctx context.Context, req *sdk.CallToolRequest, in savePluginInput) (*sdk.CallToolResult, pluginWriteOutput, error) {
	if s.plugins == nil {
		return nil, pluginWriteOutput{}, errNoPlugins
	}
	if err := checkWriteBack("settings", in.Settings); err != nil {
		return nil, pluginWriteOutput{}, err
	}
	edit, by := in.edit(), createdBy(req)
	info, created, err := s.plugins.SaveAgentPlugin(in.ID, edit, by, service.IsAgentSource, plugin.Consent{})
	var ce *plugin.ConsentError
	if errors.As(err, &ce) {
		// 要问什么由管理器在锁里按此刻的状态判断。客户端问过用户后重发同一个调用，这里重新判断后凭答复放行，
		// 所以用户考虑期间插件的变动不会被拦下。
		if ask, err := askConsent(req, in, ce); ask != nil || err != nil {
			return ask, pluginWriteOutput{}, err
		}
		info, created, err = s.plugins.SaveAgentPlugin(in.ID, edit, by, service.IsAgentSource, ce.Need)
		if errors.As(err, &ce) {
			err = errors.New("the plugin changed just now; nothing was saved, so call save_plugin again")
		}
	}
	if err != nil {
		return nil, pluginWriteOutput{}, writePluginError(in.ID, err)
	}
	noteObject(ctx, info.ID)
	out := shownPlugin(info)
	out.Created = created
	return nil, out, nil
}

// askConsent 问用户 ce 里要答应的事。改动用户自己装的插件必须问到，客户端问不了时不改。
func askConsent(req *sdk.CallToolRequest, in savePluginInput, ce *plugin.ConsentError) (*sdk.CallToolResult, error) {
	creating := ce.Current.ID == ""
	name := ce.Current.Name
	if creating && in.Name != nil {
		name = *in.Name
	}
	if name == "" {
		name = in.ID
	}
	target := fmt.Sprintf("the Sniffy plugin %q (%s)", truncate(name, maxFieldChars), in.ID)
	switch {
	case ce.Need.UserPlugin:
		msg := fmt.Sprintf("Change %s, which you installed?", target)
		if ce.Need.Enable {
			msg = fmt.Sprintf("Change and turn on %s, which you installed? It will run on live traffic.", target)
		}
		return confirmRequired(req, msg, errors.New("changing a plugin the user installed needs the user's confirmation, which this client can't show; "+
			"nothing was changed. Save under a new id, or ask the user to change it in Sniffy"))
	case creating:
		return confirm(req, fmt.Sprintf("Install and turn on %s? It will run on live traffic.", target))
	}
	return confirm(req, fmt.Sprintf("Turn on %s? It will run on live traffic.", target))
}

func (in savePluginInput) edit() plugin.PluginEdit {
	return plugin.PluginEdit{
		Source: in.Source, Name: in.Name, Version: in.Version, Description: in.Description,
		Enabled: in.Enabled, Priority: in.Priority, Whitelist: in.Whitelist, Blacklist: in.Blacklist, Settings: in.Settings,
	}
}

func (s *Server) deletePlugin(ctx context.Context, req *sdk.CallToolRequest, in deletePluginInput) (*sdk.CallToolResult, pluginWriteOutput, error) {
	if s.plugins == nil {
		return nil, pluginWriteOutput{}, errNoPlugins
	}
	current, err := s.plugins.AgentPlugin(in.ID)
	if err != nil {
		return nil, pluginWriteOutput{}, writePluginError(in.ID, err)
	}
	ask, err := confirm(req, fmt.Sprintf("Delete the Sniffy plugin %q (%s)?", truncate(current.Name, maxFieldChars), current.ID))
	if ask != nil || err != nil {
		return ask, pluginWriteOutput{}, err
	}
	deleted, err := s.plugins.DeleteAgentPlugin(in.ID)
	if err != nil {
		return nil, pluginWriteOutput{}, writePluginError(in.ID, err)
	}
	noteObject(ctx, deleted.ID)
	out := shownPlugin(deleted)
	out.Deleted = true
	return nil, out, nil
}

// writePluginError 让插件 id 未知时指向 get_plugins，其余错误原样给出。
func writePluginError(id string, err error) error {
	if errors.Is(err, os.ErrNotExist) {
		return pluginError(id, err)
	}
	return err
}

// pluginSummary 是审计里的插件参数：源码只记长度，设置只记键名，设置里常有 API Key。
type pluginSummary struct {
	ID          string   `json:"id"`
	Name        *string  `json:"name,omitempty"`
	Version     *string  `json:"version,omitempty"`
	Enabled     *bool    `json:"enabled,omitempty"`
	Priority    *int     `json:"priority,omitempty"`
	Whitelist   []string `json:"whitelist,omitempty"`
	Blacklist   []string `json:"blacklist,omitempty"`
	SourceBytes *int     `json:"sourceBytes,omitempty"`
	SettingKeys []string `json:"settingKeys,omitempty"`
}

func (p pluginSummary) String() string {
	b, _ := json.Marshal(p)
	return string(b)
}

func settingKeys(settings map[string]any) []string {
	keys := make([]string, 0, len(settings))
	for k := range settings {
		keys = append(keys, truncate(k, maxFieldChars))
	}
	sort.Strings(keys)
	return keys
}

// redactedPatterns 按 URL 脱敏插件的 URL 模式，模式里可能带着查询参数里的令牌。
func redactedPatterns(patterns []string, r *service.AgentRedactor) []string {
	if patterns == nil {
		return nil
	}
	out := make([]string, len(patterns))
	for i, p := range patterns {
		out[i] = truncate(r.URL(p), maxFieldChars)
	}
	return out
}

func (in savePluginInput) auditSummary(r *service.AgentRedactor) string {
	p := pluginSummary{ID: in.ID, Name: in.Name, Version: in.Version, Enabled: in.Enabled, Priority: in.Priority}
	if in.Whitelist != nil {
		p.Whitelist = redactedPatterns(*in.Whitelist, r)
	}
	if in.Blacklist != nil {
		p.Blacklist = redactedPatterns(*in.Blacklist, r)
	}
	if in.Source != nil {
		p.SourceBytes = new(len(*in.Source))
	}
	if in.Settings != nil {
		p.SettingKeys = settingKeys(in.Settings)
	}
	return p.String()
}
