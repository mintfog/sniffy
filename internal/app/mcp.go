// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package app

import (
	"github.com/mintfog/sniffy/internal/mcp"
	"github.com/mintfog/sniffy/internal/service"
	"github.com/mintfog/sniffy/internal/version"
)

// MCPAccess 是配置给 MCP 开放的档位。
func MCPAccess(c service.AppConfig) mcp.Access {
	return mcp.Access{Modify: c.MCPAllowModify, Network: c.MCPAllowNetwork, Reveal: c.MCPRevealSecrets}
}

// NewMCP 构造 headless 与桌面共用的 MCP 服务。根证书经 PublicCAFile 导出到缓存区，
// 不让 Agent 接触存放私钥的证书目录。
func (a *App) NewMCP(access mcp.Access) *mcp.Server {
	return mcp.New(mcp.Options{Service: a.Service, Version: version.Get(), Access: access, CAFile: a.PublicCAFile})
}

// ApplyMCPState 把设置用到运行中的 MCP 上。
func ApplyMCPState(h *mcp.Host, st service.MCPState) {
	h.Server().SetAccess(mcp.Access{Modify: st.AllowModify, Network: st.AllowNetwork, Reveal: st.RevealSecrets})
	h.SetEnabled(st.Enabled)
}
