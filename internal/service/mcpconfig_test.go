// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package service

import "testing"

// TestMCPApplier：补丁里给出的项并入运行中的状态再下发，没给出的保持启动时的值；与 MCP 无关的补丁不下发。
func TestMCPApplier(t *testing.T) {
	t.Parallel()
	svc := New(nil, nil, t.TempDir(), "")
	var got []MCPState
	svc.SetMCPApplier(MCPState{Enabled: true, AllowNetwork: true}, func(st MCPState) { got = append(got, st) })
	svc.UpdateConfig(map[string]any{"port": float64(9090)})
	svc.UpdateConfig(map[string]any{"mcpAllowModify": true})
	svc.UpdateConfig(map[string]any{"mcpEnabled": false, "mcpRevealSecrets": "yes"})
	want := []MCPState{
		{Enabled: true, AllowModify: true, AllowNetwork: true},
		{AllowModify: true, AllowNetwork: true},
	}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("下发 %+v，应为 %+v", got, want)
	}
}

// TestMCPApplierSkipsSuperseded：后改的先下发时，先改的不再下发，免得把运行中的状态改回旧值。
func TestMCPApplierSkipsSuperseded(t *testing.T) {
	t.Parallel()
	svc := New(nil, nil, t.TempDir(), "")
	var got []MCPState
	svc.SetMCPApplier(MCPState{}, func(st MCPState) { got = append(got, st) })
	svc.applyMu.Lock()
	first := svc.mergeMCPPatchLocked(map[string]any{"mcpEnabled": true})
	second := svc.mergeMCPPatchLocked(map[string]any{"mcpAllowModify": true})
	svc.applyMu.Unlock()
	svc.applyMCP(*second)
	svc.applyMCP(*first)
	if len(got) != 1 || got[0] != (MCPState{Enabled: true, AllowModify: true}) {
		t.Fatalf("下发 %+v", got)
	}
}
