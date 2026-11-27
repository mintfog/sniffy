// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package service

import (
	"math"
	"sync"

	"github.com/mintfog/sniffy/internal/core"
)

// DefaultMCPHTTPPort 是桌面版本机 MCP HTTP 端点的默认端口。
const DefaultMCPHTTPPort = 8899

// MCPState 是运行中的 MCP 开关与档位，以及桌面版本机 HTTP 端点的开关与端口。
type MCPState struct {
	Enabled, AllowModify, AllowNetwork, RevealSecrets, ManageAll bool
	HTTPEnabled                                                  bool
	HTTPPort                                                     int
}

// MCPStateEvent 是 mcp_state 事件的内容：接入状态变了，界面按修订号重新查询。
type MCPStateEvent struct {
	Revision uint64 `json:"revision"`
}

// NotifyMCPState 发出 mcp_state 事件。
func (s *Service) NotifyMCPState(revision uint64) {
	s.emit(core.EventMCPState, MCPStateEvent{Revision: revision})
}

// validPort 判断端口是否在 1–65535 之间。
func validPort(p int) bool { return p >= 1 && p <= 65535 }

// portPatch 取补丁里的端口，只接受 1–65535 的整数。
func portPatch(v any) (int, bool) {
	f, ok := v.(float64)
	if !ok || f != math.Trunc(f) || f < 1 || f > 65535 {
		return 0, false
	}
	return int(f), true
}

// mcpRuntime 记下运行中的 MCP 设置。headless 的参数决定启动时的状态，此后设置页补丁里给出的项照样
// 生效，没给出的项保持运行中的值，不被 config.json 里的旧值改回去。
type mcpRuntime struct {
	// state 与 seq 由 applyMu 保护，seq 随每次改动递增。
	state MCPState
	seq   uint64

	// mu 串行执行 apply，applied 是已执行的 seq：后改的先执行时，先改的不再执行，它的改动已含在后者里。
	mu      sync.Mutex
	applied uint64
	apply   func(MCPState)
}

// SetMCPApplier 注入让 MCP 设置即时生效的回调，initial 是启动时生效的设置。
func (s *Service) SetMCPApplier(initial MCPState, fn func(MCPState)) {
	s.applyMu.Lock()
	defer s.applyMu.Unlock()
	s.mcp.mu.Lock()
	defer s.mcp.mu.Unlock()
	s.mcp.state, s.mcp.apply = initial, fn
}

// mcpChange 是一次并入后的完整状态与它的序号。
type mcpChange struct {
	state MCPState
	seq   uint64
}

// mergeMCPPatchLocked 把补丁里的 MCP 设置并入运行中的状态，补丁里没有 MCP 设置时返回 nil。调用方持有 applyMu。
func (s *Service) mergeMCPPatchLocked(patch map[string]any) *mcpChange {
	st, changed := s.mcp.state, false
	for key, dst := range map[string]*bool{
		"mcpEnabled":       &st.Enabled,
		"mcpAllowModify":   &st.AllowModify,
		"mcpAllowNetwork":  &st.AllowNetwork,
		"mcpRevealSecrets": &st.RevealSecrets,
		"mcpManageAll":     &st.ManageAll,
	} {
		if v, ok := patch[key].(bool); ok {
			*dst, changed = v, true
		}
	}
	if v, ok := patch["mcpHttpEnabled"].(bool); ok {
		st.HTTPEnabled, changed = v, true
	}
	if v, ok := portPatch(patch["mcpHttpPort"]); ok {
		st.HTTPPort, changed = v, true
	}
	if !changed {
		return nil
	}
	s.mcp.seq++
	s.mcp.state = st
	return &mcpChange{state: st, seq: s.mcp.seq}
}

// applyMCP 在 applyMu 之外执行：关闭 MCP 要等进行中的工具调用结束，而 get_status 等工具要拿 applyMu。
func (s *Service) applyMCP(c mcpChange) {
	s.mcp.mu.Lock()
	defer s.mcp.mu.Unlock()
	if s.mcp.apply == nil || c.seq <= s.mcp.applied {
		return
	}
	s.mcp.applied = c.seq
	s.mcp.apply(c.state)
}
