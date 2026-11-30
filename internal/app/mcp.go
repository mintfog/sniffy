// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package app

import (
	"os"
	"path/filepath"

	"github.com/mintfog/sniffy/internal/mcp"
	"github.com/mintfog/sniffy/internal/mcp/socketpath"
	"github.com/mintfog/sniffy/internal/platform"
	"github.com/mintfog/sniffy/internal/service"
	"github.com/mintfog/sniffy/internal/version"
)

// MCPAccess 是配置给 MCP 开放的档位。
func MCPAccess(c service.AppConfig) mcp.Access {
	return mcp.Access{Modify: c.MCPAllowModify, Network: c.MCPAllowNetwork, Reveal: c.MCPRevealSecrets, ManageAll: c.MCPManageAll}
}

// NewMCP 构造 headless 与桌面共用的 MCP 服务。根证书经 PublicCAFile 导出到缓存区，
// 不让 Agent 接触存放私钥的证书目录。
func (a *App) NewMCP(access mcp.Access) *mcp.Server {
	opts := mcp.Options{
		Service: a.Service, Version: version.Get(), Access: access, CAFile: a.PublicCAFile, Plugins: a.Plugins,
		SendRequest: a.SendRequest, StopStream: a.StopStream, ExportDir: MCPExportDir,
	}
	if a.Pipeline != nil {
		opts.Breakpoints = a.Pipeline.Breakpoints()
	}
	return mcp.New(opts)
}

// MCPExportDir 是 export_har 写文件的目录：下载目录下的 Sniffy 子目录，没有下载目录时在缓存区。
func MCPExportDir() (string, error) {
	base, err := platform.DownloadsDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(base, "Sniffy")
	return dir, os.MkdirAll(dir, 0o700)
}

// ApplyMCPState 把设置用到运行中的 MCP 上。本机 HTTP 端点先于总开关配置，开启 MCP 时端点直接按新设置监听。
func ApplyMCPState(h *mcp.Host, st service.MCPState) {
	h.Server().SetAccess(mcp.Access{Modify: st.AllowModify, Network: st.AllowNetwork, Reveal: st.RevealSecrets, ManageAll: st.ManageAll})
	h.SetHTTP(st.HTTPEnabled, st.HTTPPort)
	h.SetEnabled(st.Enabled)
}

// StartDesktopMCP 按保存的设置启动桌面版的 MCP：本机 socket 与 127.0.0.1 上的 /mcp，之后 AI 助手页的改动即时生效。
func (a *App) StartDesktopMCP() *mcp.Host {
	c := a.Service.Config()
	st := service.MCPState{
		Enabled: c.MCPEnabled, AllowModify: c.MCPAllowModify, AllowNetwork: c.MCPAllowNetwork,
		RevealSecrets: c.MCPRevealSecrets, ManageAll: c.MCPManageAll, HTTPEnabled: c.MCPHTTPEnabled, HTTPPort: c.MCPHTTPPort,
	}
	path, err := socketpath.Path()
	host := mcp.NewHost(a.NewMCP(MCPAccess(c)), mcp.HostOptions{
		Socket: path, SocketErr: err, HTTP: mcp.NewHTTPEndpoint(MCPToken), OnChange: a.Service.NotifyMCPState,
	})
	ApplyMCPState(host, st)
	a.Service.SetMCPApplier(st, func(st service.MCPState) { ApplyMCPState(host, st) })
	return host
}

// MCPToken 返回本机 /mcp 校验的 token：与 headless 的管理 API 共用，缺失时生成，权限过宽时轮换。
// 已有 token 时只走 EnsureTokenSecrecy：EnsureAPIToken 会先把权限收紧，过宽的旧值就再也轮换不掉。
func MCPToken() (string, error) {
	token := LoadAPIToken()
	if token == "" {
		created, _, err := EnsureAPIToken()
		return created, err
	}
	final, _, err := EnsureTokenSecrecy()
	if err != nil {
		return "", err
	}
	if final != "" {
		return final, nil
	}
	return token, nil
}
