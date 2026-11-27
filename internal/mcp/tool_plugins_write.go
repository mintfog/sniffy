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

var errPluginNotOwned = errors.New("this plugin was not created through MCP, so MCP can only read it; " +
	"the user can allow MCP to manage all rules and plugins in Sniffy's settings")

type createPluginInput struct {
	ID          string         `json:"id" jsonschema:"plugin id: 1 to 64 lowercase letters, digits, _ or -"`
	Name        string         `json:"name,omitempty" jsonschema:"defaults to the id"`
	Description string         `json:"description,omitempty"`
	Version     string         `json:"version,omitempty" jsonschema:"default 1.0.0"`
	Source      string         `json:"source" jsonschema:"plugin source, at most 256 KiB"`
	Priority    int            `json:"priority,omitempty" jsonschema:"lower runs first, default 100"`
	Whitelist   []string       `json:"whitelist,omitempty" jsonschema:"only run on URLs matching one of these patterns"`
	Blacklist   []string       `json:"blacklist,omitempty" jsonschema:"never run on URLs matching one of these patterns"`
	Settings    map[string]any `json:"settings,omitempty" jsonschema:"settings the plugin reads"`
}

type updatePluginInput struct {
	ID          string         `json:"id"`
	Source      *string        `json:"source,omitempty" jsonschema:"new plugin source, at most 256 KiB"`
	Enabled     *bool          `json:"enabled,omitempty" jsonschema:"turn the plugin on or off; turning it on asks the user to confirm when the client supports it"`
	Name        *string        `json:"name,omitempty"`
	Description *string        `json:"description,omitempty"`
	Version     *string        `json:"version,omitempty"`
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
	Deleted   bool     `json:"deleted,omitempty"`
}

func shownPlugin(info plugin.Info) pluginWriteOutput {
	return pluginWriteOutput{
		ID: info.ID, Name: truncate(info.Name, maxFieldChars), Version: truncate(info.Version, maxFieldChars),
		Enabled: info.Enabled, Priority: info.Priority,
		Whitelist: info.Whitelist, Blacklist: info.Blacklist, CreatedBy: info.CreatedBy,
	}
}

const pluginWriteNote = "URL patterns match the whole URL: * alone matches any URL, a leading or trailing * matches a suffix or prefix, *text* matches a substring. " +
	"test_plugin tries source on a captured session first; get_reference with topic plugin_api describes the API."

var createPluginTool = &sdk.Tool{
	Name:  "create_plugin",
	Title: "Install a JS plugin",
	Description: "Save a new JS plugin. It is installed disabled; update_plugin with enabled true turns it on, after which it runs on live traffic. " +
		"Source that does not build is not saved, and the error says why. " + pluginWriteNote,
	InputSchema: mustSchema[createPluginInput](),
	Annotations: &sdk.ToolAnnotations{DestructiveHint: new(false), OpenWorldHint: new(false)},
}

var updatePluginTool = &sdk.Tool{
	Name:  "update_plugin",
	Title: "Change or enable a JS plugin",
	Description: "Change a plugin that was created through MCP: its source, settings or manifest fields, or turn it on or off. " +
		"Fields left out keep their values. The change takes effect on live traffic at once; source that does not build is not saved and the running plugin stays as it was. " +
		"settings replaces all settings, and values that get_plugins shows redacted can't be written back, so give them in full. " +
		pluginWriteNote + " Plugins the user installed in Sniffy are read-only unless the user allowed MCP to manage all rules and plugins.",
	InputSchema: mustSchema[updatePluginInput](),
	Annotations: &sdk.ToolAnnotations{DestructiveHint: new(true), IdempotentHint: true, OpenWorldHint: new(false)},
}

var deletePluginTool = &sdk.Tool{
	Name:  "delete_plugin",
	Title: "Delete a JS plugin",
	Description: "Delete a plugin that was created through MCP, with its source, settings and stored state. The user is asked to confirm when the client supports it. " +
		"Plugins the user installed in Sniffy are read-only unless the user allowed MCP to manage all rules and plugins.",
	InputSchema: mustSchema[deletePluginInput](),
	Annotations: &sdk.ToolAnnotations{DestructiveHint: new(true), OpenWorldHint: new(false)},
}

func (s *Server) createPlugin(ctx context.Context, req *sdk.CallToolRequest, in createPluginInput) (*sdk.CallToolResult, pluginWriteOutput, error) {
	if s.plugins == nil {
		return nil, pluginWriteOutput{}, errNoPlugins
	}
	if err := checkWriteBack("settings", in.Settings); err != nil {
		return nil, pluginWriteOutput{}, err
	}
	if in.Name == "" {
		in.Name = in.ID
	}
	info, err := s.plugins.CreateAgentPlugin(plugin.Manifest{
		ID: in.ID, Name: in.Name, Description: in.Description, Version: in.Version, Priority: in.Priority,
		Whitelist: in.Whitelist, Blacklist: in.Blacklist, Settings: in.Settings, CreatedBy: createdBy(req),
	}, in.Source)
	if err != nil {
		return nil, pluginWriteOutput{}, writePluginError(in.ID, err)
	}
	noteObject(ctx, info.ID)
	return nil, shownPlugin(info), nil
}

func (s *Server) updatePlugin(ctx context.Context, req *sdk.CallToolRequest, in updatePluginInput) (*sdk.CallToolResult, pluginWriteOutput, error) {
	if s.plugins == nil {
		return nil, pluginWriteOutput{}, errNoPlugins
	}
	if err := checkWriteBack("settings", in.Settings); err != nil {
		return nil, pluginWriteOutput{}, err
	}
	owner := s.pluginOwner()
	info, err := s.plugins.UpdateAgentPlugin(in.ID, in.edit(), owner, false)
	if errors.Is(err, plugin.ErrEnableUnconfirmed) {
		// 要启用的插件此刻关着：问过用户再改。是否关着由管理器在锁里判断。
		if ask, err := s.confirmEnable(req, in.ID); ask != nil || err != nil {
			return ask, pluginWriteOutput{}, err
		}
		info, err = s.plugins.UpdateAgentPlugin(in.ID, in.edit(), owner, true)
	}
	if err != nil {
		return nil, pluginWriteOutput{}, writePluginError(in.ID, err)
	}
	noteObject(ctx, info.ID)
	return nil, shownPlugin(info), nil
}

func (s *Server) confirmEnable(req *sdk.CallToolRequest, id string) (*sdk.CallToolResult, error) {
	p, err := s.plugins.AgentPlugin(id)
	if err != nil {
		return nil, writePluginError(id, err)
	}
	return confirm(req, fmt.Sprintf("Turn on the Sniffy plugin %q (%s)? It will run on live traffic.", truncate(p.Name, maxFieldChars), p.ID))
}

func (in updatePluginInput) edit() plugin.PluginEdit {
	return plugin.PluginEdit{
		Source: in.Source, Name: in.Name, Version: in.Version, Description: in.Description,
		Enabled: in.Enabled, Priority: in.Priority, Whitelist: in.Whitelist, Blacklist: in.Blacklist, Settings: in.Settings,
	}
}

func (s *Server) deletePlugin(ctx context.Context, req *sdk.CallToolRequest, in deletePluginInput) (*sdk.CallToolResult, pluginWriteOutput, error) {
	if s.plugins == nil {
		return nil, pluginWriteOutput{}, errNoPlugins
	}
	owner := s.pluginOwner()
	current, err := s.plugins.AgentPlugin(in.ID)
	if err == nil {
		err = owner(current.CreatedBy)
	}
	if err != nil {
		return nil, pluginWriteOutput{}, writePluginError(in.ID, err)
	}
	ask, err := confirm(req, fmt.Sprintf("Delete the Sniffy plugin %q (%s)?", truncate(current.Name, maxFieldChars), current.ID))
	if ask != nil || err != nil {
		return ask, pluginWriteOutput{}, err
	}
	deleted, err := s.plugins.DeleteAgentPlugin(in.ID, owner)
	if err != nil {
		return nil, pluginWriteOutput{}, writePluginError(in.ID, err)
	}
	noteObject(ctx, deleted.ID)
	out := shownPlugin(deleted)
	out.Deleted = true
	return nil, out, nil
}

// pluginOwner 是本次调用的归属检查：用户允许管理全部时不限，否则只能改动 MCP 创建的插件。
func (s *Server) pluginOwner() func(createdBy string) error {
	manageAll := s.Access().ManageAll
	return func(createdBy string) error {
		if manageAll || service.IsAgentSource(createdBy) {
			return nil
		}
		return errPluginNotOwned
	}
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

func (in createPluginInput) auditSummary(r *service.AgentRedactor) string {
	return pluginSummary{
		ID: in.ID, Name: &in.Name, Version: &in.Version, Priority: &in.Priority,
		Whitelist: redactedPatterns(in.Whitelist, r), Blacklist: redactedPatterns(in.Blacklist, r),
		SourceBytes: new(len(in.Source)), SettingKeys: settingKeys(in.Settings),
	}.String()
}

func (in updatePluginInput) auditSummary(r *service.AgentRedactor) string {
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
