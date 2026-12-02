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
	"slices"
	"strings"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mintfog/sniffy/internal/plugin"
	"github.com/mintfog/sniffy/internal/plugin/js"
	"github.com/mintfog/sniffy/internal/service"
)

const (
	// maxPluginLogs 是插件详情与试运行结果里展示的最近日志条数。
	maxPluginLogs = 50
	// logsBudget 是日志在一次输出里最多占的字符数，源码与改动对比放在它前面。
	logsBudget = maxOutputChars / 4
)

var errNoPlugins = errors.New("plugins are not available in this Sniffy")

// pluginError 把插件管理器的错误换成面向模型的英文；插件 id 未知时指向 get_plugins。
func pluginError(id string, err error) error {
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("plugin %q not found; get_plugins lists the installed plugins", id)
	}
	return fmt.Errorf("can't read plugin %q: %v", id, err)
}

type pluginsInput struct {
	ID string `json:"id,omitempty" jsonschema:"plugin id; omit to list all plugins"`
}

var getPluginsTool = &sdk.Tool{
	Name:  "get_plugins",
	Title: "List or read Sniffy plugins",
	Description: "Without id, list the installed JS plugins: id, name, version, enabled, priority, who created it through MCP and load error. " +
		"With id, return the plugin's manifest, settings (credentials redacted), recent logs and source. " +
		"get_reference with topic plugin_api describes the plugin API.",
	InputSchema: mustSchema[pluginsInput](),
	Annotations: readOnly(),
}

func (s *Server) getPlugins(_ context.Context, _ *sdk.CallToolRequest, in pluginsInput) (*sdk.CallToolResult, any, error) {
	if s.plugins == nil {
		return nil, nil, errNoPlugins
	}
	if in.ID == "" {
		list := renderPluginList(s.plugins.Infos())
		return textResult(fitText(list, maxOutputChars, "read one plugin with id")), nil, nil
	}
	info, source, err := s.plugins.Detail(in.ID)
	if err != nil {
		return nil, nil, pluginError(in.ID, err)
	}
	return textResult(fitText(renderPlugin(info, source), maxOutputChars, "the source is cut")), nil, nil
}

func renderPluginList(infos []plugin.Info) string {
	if len(infos) == 0 {
		return "No plugins are installed.\n"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%d plugins:\n", len(infos))
	for _, p := range infos {
		if p.Error != "" {
			fmt.Fprintf(&b, "- %s: failed to load%s: %s\n", field(p.ID), createdByText(p.CreatedBy), field(p.Error))
			continue
		}
		fmt.Fprintf(&b, "- %s: %s %s, %s, priority %d%s\n", field(p.ID), field(p.Name), field(p.Version), enabledText(p.Enabled), p.Priority, createdByText(p.CreatedBy))
	}
	return b.String()
}

func renderPlugin(p plugin.Info, source string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "plugin %s\n", field(p.ID))
	if p.Error != "" {
		fmt.Fprintf(&b, "failed to load%s: %s\n", createdByText(p.CreatedBy), inline(p.Error))
		return b.String()
	}
	fmt.Fprintf(&b, "name: %s\nversion: %s\n", field(p.Name), field(p.Version))
	for _, line := range []string{labeled("author", field(p.Author)), labeled("description", inline(truncate(p.Description, maxRuleValueChars)))} {
		if line != "" {
			b.WriteString(line + "\n")
		}
	}
	fmt.Fprintf(&b, "%s, priority %d%s\n", enabledText(p.Enabled), p.Priority, createdByText(p.CreatedBy))
	if len(p.Whitelist) > 0 {
		fmt.Fprintf(&b, "only URLs matching: %s\n", pluginPatterns(p.Whitelist))
	}
	if len(p.Blacklist) > 0 {
		fmt.Fprintf(&b, "skips URLs matching: %s\n", pluginPatterns(p.Blacklist))
	}
	if len(p.Settings) > 0 {
		b.WriteString("\n# settings\n" + captured(settingsText(p.Settings)))
	}
	b.WriteString("\n# source\n" + captured(source))
	writeLogs(&b, p.Logs)
	return b.String()
}

// loadFailure 报告插件没能加载。加载错误里可能有插件自己写的文字，按抓到的字段转义，与 get_plugins 一致。
func loadFailure(id, msg string) error {
	return fmt.Errorf("plugin %s failed to load: %s", field(id), inline(msg))
}

// createdByText 标出经 MCP 创建的插件；没有这一项的插件是用户自己装的。
func createdByText(by string) string {
	if by == "" {
		return ""
	}
	return ", created by " + field(by)
}

func enabledText(on bool) string {
	if on {
		return "enabled"
	}
	return "disabled"
}

func pluginPatterns(patterns []string) string {
	return inline(truncate(strings.Join(patterns, ", "), maxRuleValueChars))
}

// settingsText 按 JSON 字段脱敏插件设置：设置里常有 API Key。
func settingsText(settings map[string]any) string {
	raw, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return "[withheld: settings are not valid JSON]"
	}
	text, ok := service.NewAgentRedactor(nil, false).WSText(string(raw))
	if !ok {
		return "[withheld: settings could not be redacted]"
	}
	return truncate(text, maxRuleValueChars)
}

// writeLogs 写出最近的日志，每条一行：时间 级别 内容。
func writeLogs(b *strings.Builder, logs []js.LogEntry) {
	if len(logs) == 0 {
		return
	}
	if len(logs) > maxPluginLogs {
		fmt.Fprintf(b, "\n# logs (last %d of %d)\n", maxPluginLogs, len(logs))
		logs = logs[len(logs)-maxPluginLogs:]
	} else {
		b.WriteString("\n# logs\n")
	}
	// 从最新的往回放，放不下时丢掉较早的。
	var lines []string
	used := 0
	for i := len(logs) - 1; i >= 0; i-- {
		at := time.UnixMilli(logs[i].Time).UTC().Format(time.RFC3339Nano)
		line := fmt.Sprintf("%s %s %s", at, logs[i].Level, inline(truncate(logs[i].Msg, maxHeaderLineChars)))
		if used+len(line) > logsBudget {
			fmt.Fprintf(b, "(%d earlier entries left out to stay within the output limit)\n", i+1)
			break
		}
		used += len(line) + 1
		lines = append(lines, line)
	}
	slices.Reverse(lines)
	b.WriteString(captured(strings.Join(lines, "\n")))
}

type testPluginInput struct {
	ID       string         `json:"id" jsonschema:"HTTP session, WebSocket connection or stream session id to run the plugin on"`
	Message  *int           `json:"message,omitempty" jsonschema:"index of a WebSocket or stream message (from get_messages) to run onWebSocketMessage or onStreamMessage on; omit for an HTTP session"`
	Source   string         `json:"source,omitempty" jsonschema:"plugin source to run; omit to run the installed plugin given by plugin"`
	Plugin   string         `json:"plugin,omitempty" jsonschema:"id of an installed plugin whose source and settings to use"`
	Settings map[string]any `json:"settings,omitempty" jsonschema:"settings the plugin reads; replaces the installed plugin's settings"`
	Reveal   bool           `json:"reveal,omitempty" jsonschema:"show credentials in the diff unredacted; works only when the user has allowed it in Sniffy"`
}

var testPluginTool = &sdk.Tool{
	Name:  "test_plugin",
	Title: "Try a plugin on a captured session",
	Description: "Run plugin source on a copy of a captured session, or of one WebSocket or stream message, without installing it; live traffic and the stored session are not touched. " +
		"An HTTP session gets onRequest, then onResponse on the captured response when the request continues. " +
		"Returns each hook's decision (continue, mock, abort, breakpoint) and time, a diff of what the plugin changed, its logs and errors. " +
		"Each hook has 100 ms, as installed plugins do, and the source can be up to 256 KiB. Settings and store start empty unless settings or plugin give them. " +
		"Use it to develop a plugin the user can then install.",
	InputSchema: mustSchema[testPluginInput](),
	Annotations: readOnly(),
}

func (s *Server) testPlugin(ctx context.Context, req *sdk.CallToolRequest, in testPluginInput) (*sdk.CallToolResult, any, error) {
	if ask, err := s.checkReveal(req, "test_plugin", in.Reveal); ask != nil || err != nil {
		return ask, nil, err
	}
	source, settings, err := s.pluginUnderTest(in)
	if err != nil {
		return nil, nil, err
	}
	if len(source) > plugin.MaxSandboxSourceBytes {
		return nil, nil, fmt.Errorf("the source is %d bytes; test_plugin takes at most %d", len(source), plugin.MaxSandboxSourceBytes)
	}
	release, err := s.acquirePluginRun(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer release()
	p, err := plugin.NewSandbox(source, settings, nil)
	switch {
	case errors.Is(err, js.ErrInitTimeout):
		return nil, nil, errors.New("the plugin's top-level code ran past its time limit; move the work into the hooks")
	case err != nil:
		return nil, nil, fmt.Errorf("the plugin does not build: %s", inline(err.Error()))
	}
	defer p.Close()
	res, err := s.svc.TestPlugin(ctx, service.PluginTestQuery{ID: in.ID, Message: in.Message, Reveal: in.Reveal}, p)
	if err != nil {
		return nil, nil, err
	}
	report := renderPluginTest(res, p.Logs())
	return textResult(fitText(report, maxOutputChars, "log less, or read single parts with get_session")), nil, nil
}

// pluginUnderTest 决定试运行的源码与设置：给了 source 用 source，否则取已安装插件的；settings 参数优先。
func (s *Server) pluginUnderTest(in testPluginInput) (string, map[string]any, error) {
	source, settings := in.Source, in.Settings
	if in.Plugin == "" {
		if source == "" {
			return "", nil, errors.New("give source, or plugin with the id of an installed plugin")
		}
		return source, settings, nil
	}
	if s.plugins == nil {
		return "", nil, errNoPlugins
	}
	info, installed, err := s.plugins.Detail(in.Plugin)
	if err != nil {
		return "", nil, pluginError(in.Plugin, err)
	}
	if info.Error != "" {
		return "", nil, loadFailure(in.Plugin, info.Error)
	}
	if settings == nil {
		settings = info.Settings
		// 模型给的源码能把设置写进日志，不看原文时只给它脱敏后的设置。
		if source != "" && !in.Reveal {
			settings = redactedSettings(settings)
		}
	}
	if source == "" {
		source = installed
	}
	return source, settings, nil
}

// redactedSettings 按 JSON 字段脱敏插件设置，脱敏不了时给空设置。
func redactedSettings(settings map[string]any) map[string]any {
	raw, err := json.Marshal(settings)
	if err != nil {
		return map[string]any{}
	}
	text, ok := service.NewAgentRedactor(nil, false).WSText(string(raw))
	var out map[string]any
	if !ok || json.Unmarshal([]byte(text), &out) != nil {
		return map[string]any{}
	}
	return out
}

func renderPluginTest(res *service.PluginTestResult, logs []js.LogEntry) string {
	var b strings.Builder
	b.WriteString("# decisions\n")
	for _, ph := range res.Phases {
		fmt.Fprintf(&b, "%s: %s (%d ms)", ph.Phase, ph.Decision, ph.DurationMs)
		if ph.StatusOnAbort != 0 {
			fmt.Fprintf(&b, ", status %d", ph.StatusOnAbort)
		}
		if ph.Reason != "" {
			fmt.Fprintf(&b, ", reason: %s", inline(truncate(ph.Reason, maxHeaderLineChars)))
		}
		b.WriteString("\n")
	}
	for _, n := range res.Notes {
		b.WriteString(n + "\n")
	}
	switch m := res.Message; {
	case m != nil && !m.Changed:
		b.WriteString("\n# message: unchanged\n")
	case m != nil:
		b.WriteString("\n# message before\n" + captured(m.Before) + "\n# message after\n" + captured(m.After))
	case res.Changes != nil:
		b.WriteString("\nA is the captured session, B is the copy after the plugin ran.\n")
		b.WriteString(renderComparison(res.Changes))
	}
	writeLogs(&b, logs)
	return b.String()
}
