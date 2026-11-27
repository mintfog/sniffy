// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

//go:build desktop

package desktop

import (
	"log"
	"sync"

	"github.com/mintfog/sniffy/internal/app"
	"github.com/mintfog/sniffy/internal/mcp"
	"github.com/mintfog/sniffy/internal/mcp/relayinstall"
)

// ---- MCP（状态变化另经 mcp_state 事件推送；开关与端口走 UpdateConfig） ----

// MCPStatus 是设置页「AI 助手（MCP）」显示的状态。
type MCPStatus struct {
	mcp.Status
	Relay relayinstall.Status `json:"relay"`
}

// mcpRelay 维护安装到固定位置的中继。
type mcpRelay struct {
	mu      sync.Mutex // 串行启动时的同步与设置页的安装
	bundled string
	target  string
	err     error // 取不到安装位置的原因
}

// startMCP 按保存的设置启动 MCP，并在后台清理与同步已安装的中继。
func (b *Bridge) startMCP() {
	b.mcp = b.app.StartDesktopMCP()
	target, err := relayinstall.Target()
	b.relay = &mcpRelay{bundled: relayinstall.Bundled(), target: target, err: err}
	if err != nil {
		log.Printf("MCP 中继的安装位置不可用: %v", err)
		return
	}
	go func() {
		b.relay.mu.Lock()
		relayinstall.Cleanup(target)
		replaced, err := relayinstall.Sync(b.relay.bundled, target)
		b.relay.mu.Unlock()
		switch {
		case err != nil:
			log.Printf("更新已安装的 MCP 中继失败: %v", err)
		case replaced:
			log.Printf("已把 %s 更新为随包的版本", target)
		}
		b.mcp.NotifyChanged()
	}()
}

func (b *Bridge) mcpStatus() MCPStatus {
	st := MCPStatus{Status: b.mcp.Status()}
	r := b.relay
	if r.err != nil {
		st.Relay = relayinstall.Status{Bundled: r.bundled != "", State: relayinstall.StateMissing, Error: r.err.Error()}
		return st
	}
	r.mu.Lock()
	st.Relay = relayinstall.Inspect(r.bundled, r.target)
	r.mu.Unlock()
	return st
}

// GetMCPStatus 返回 MCP 的接入状态、在线的客户端与中继的安装状态。
func (b *Bridge) GetMCPStatus() MCPStatus { return b.mcpStatus() }

// InstallMCPRelay 把随包的中继安装或重新安装到固定位置。
func (b *Bridge) InstallMCPRelay() (MCPStatus, error) {
	r := b.relay
	if r.err != nil {
		return b.mcpStatus(), r.err
	}
	r.mu.Lock()
	err := relayinstall.Install(r.bundled, r.target)
	r.mu.Unlock()
	if err == nil {
		log.Printf("MCP 中继已安装到 %s", r.target)
	}
	b.mcp.NotifyChanged()
	return b.mcpStatus(), err
}

// DisconnectMCPClients 断开 socket 上的全部客户端，MCP 照常开着。
func (b *Bridge) DisconnectMCPClients() MCPStatus {
	b.mcp.DisconnectAll()
	return b.mcpStatus()
}

// GetMCPToken 返回本机 /mcp 校验的 token，供设置页复制；端点在监听时取它正在校验的那份。
func (b *Bridge) GetMCPToken() (string, error) {
	if tok := b.mcp.HTTPToken(); tok != "" {
		return tok, nil
	}
	return app.MCPToken()
}

// GetMCPActivity 返回最近的 MCP 修改记录，最新的在前；有新记录时 mcp_state 的修订号递增。
func (b *Bridge) GetMCPActivity() []mcp.AuditEntry { return b.mcp.Server().Activity() }
