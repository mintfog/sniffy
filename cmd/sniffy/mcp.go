// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package main

import (
	"flag"
	"fmt"
	"strings"

	"github.com/mintfog/sniffy/internal/api"
	"github.com/mintfog/sniffy/internal/app"
	"github.com/mintfog/sniffy/internal/mcp"
	"github.com/mintfog/sniffy/internal/mcp/socketpath"
	"github.com/mintfog/sniffy/internal/service"
)

// mcpFlags 是 headless 的 MCP 参数，显式给出的优先于 config.json。
type mcpFlags struct {
	fs      *flag.FlagSet
	enabled *bool
	allow   *mcpTiers
	reveal  *bool
	// manageAll 允许 MCP 改动、删除不是它创建的规则与插件。
	manageAll *bool
	// relay 让本程序充当 stdio 中继，headless 不另带 sniffy-mcp。
	relay *bool
}

func registerMCPFlags(fs *flag.FlagSet) *mcpFlags {
	m := &mcpFlags{
		fs:        fs,
		enabled:   fs.Bool("mcp", false, "开启 MCP（本机 socket 与管理 API 上的 /mcp），默认只开放读取"),
		allow:     &mcpTiers{},
		reveal:    fs.Bool("mcp-reveal-secrets", false, "允许 MCP 的读取类工具输出凭据原文"),
		manageAll: fs.Bool("mcp-manage-all", false, "允许 MCP 改动、删除不是它创建的规则与插件（默认只能管理它自己创建的）"),
		relay: fs.Bool("mcp-relay", false, "作为 MCP 的 stdio 中继运行，连接本机正在运行的 sniffy；由 MCP 客户端拉起，"+
			"socket 路径可用环境变量 "+socketpath.EnvVar+" 覆盖"),
	}
	fs.Var(m.allow, "mcp-allow", "MCP 另外开放的档位，逗号分隔：modify（规则、插件、断点）、network（发请求）")
	return m
}

// settings 返回生效的 MCP 开关与档位。
func (m *mcpFlags) settings(saved service.AppConfig) (bool, mcp.Access) {
	on, access := saved.MCPEnabled, app.MCPAccess(saved)
	m.fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "mcp":
			on = *m.enabled
		case "mcp-reveal-secrets":
			access.Reveal = *m.reveal
		case "mcp-manage-all":
			access.ManageAll = *m.manageAll
		case "mcp-allow":
			access.Modify, access.Network = m.allow.modify, m.allow.network
		}
	})
	return on, access
}

// mcpTiers 是 -mcp-allow 列出的档位，没列出的关闭。解析参数时就核对，写错了不必等引擎启动才报错。
type mcpTiers struct{ modify, network bool }

func (t *mcpTiers) String() string {
	var tiers []string
	if t.modify {
		tiers = append(tiers, "modify")
	}
	if t.network {
		tiers = append(tiers, "network")
	}
	return strings.Join(tiers, ",")
}

func (t *mcpTiers) Set(list string) error {
	*t = mcpTiers{}
	for _, tier := range strings.Split(list, ",") {
		switch strings.TrimSpace(tier) {
		case "":
		case "modify":
			t.modify = true
		case "network":
			t.network = true
		default:
			return fmt.Errorf("不认识档位 %q，可选 modify、network", strings.TrimSpace(tier))
		}
	}
	return nil
}

// startMCP 构造 MCP 并按 on 开启：/mcp 挂到管理 API 上，本机 socket 开始监听。设置页此后改的
// MCP 开关与档位即时生效。
func startMCP(application *app.App, apiServer *api.Server, on bool, access mcp.Access) *mcp.Host {
	path, err := socketpath.Path()
	host := mcp.NewHost(application.NewMCP(access), mcp.HostOptions{
		Socket: path, SocketErr: err, Mount: apiServer.SetMCPHandler, OnChange: application.Service.NotifyMCPState,
	})
	host.SetEnabled(on)
	initial := service.MCPState{Enabled: on, AllowModify: access.Modify, AllowNetwork: access.Network, RevealSecrets: access.Reveal, ManageAll: access.ManageAll}
	application.Service.SetMCPApplier(initial, func(st service.MCPState) { app.ApplyMCPState(host, st) })
	return host
}
