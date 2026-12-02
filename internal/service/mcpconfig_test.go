// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package service

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/mintfog/sniffy/internal/core"
)

// TestMCPApplier：补丁里给出的项并入运行中的状态再下发，没给出的保持启动时的值；与 MCP 无关的补丁不下发。
func TestMCPApplier(t *testing.T) {
	t.Parallel()
	svc := New(nil, nil, t.TempDir(), "")
	var got []MCPState
	svc.SetMCPApplier(MCPState{Enabled: true, AllowNetwork: true}, func(st MCPState) { got = append(got, st) })
	svc.UpdateConfig(map[string]any{"port": float64(9090)})
	svc.UpdateConfig(map[string]any{"mcpAllowModify": true})
	svc.UpdateConfig(map[string]any{"mcpEnabled": false, "mcpRevealSecrets": "yes"})
	svc.UpdateConfig(map[string]any{"mcpHttpEnabled": true})
	want := []MCPState{
		{Enabled: true, AllowModify: true, AllowNetwork: true},
		{AllowModify: true, AllowNetwork: true},
		{AllowModify: true, AllowNetwork: true, HTTPEnabled: true},
	}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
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

// TestMCPHTTPConfig：本机 HTTP 端点的端口默认 8899，补丁只接受 1–65535 的整数，开关与端口随补丁下发。
func TestMCPHTTPConfig(t *testing.T) {
	t.Parallel()
	svc := New(nil, nil, t.TempDir(), "")
	if c := svc.Config(); c.MCPHTTPEnabled || c.MCPHTTPPort != DefaultMCPHTTPPort {
		t.Fatalf("默认值不对: %v %d", c.MCPHTTPEnabled, c.MCPHTTPPort)
	}
	var got []MCPState
	svc.SetMCPApplier(MCPState{HTTPPort: DefaultMCPHTTPPort}, func(st MCPState) { got = append(got, st) })
	svc.UpdateConfig(map[string]any{"mcpHttpEnabled": true, "mcpHttpPort": float64(9000)})
	for _, bad := range []any{float64(0), float64(65536), float64(9001.5), float64(1e20), "9002", nil} {
		svc.UpdateConfig(map[string]any{"mcpHttpPort": bad})
	}
	if c := svc.Config(); !c.MCPHTTPEnabled || c.MCPHTTPPort != 9000 {
		t.Fatalf("配置 %v %d，应为开、9000", c.MCPHTTPEnabled, c.MCPHTTPPort)
	}
	if v := PublicConfig(svc.Config()); !v.MCPHTTPEnabled || v.MCPHTTPPort != 9000 {
		t.Fatalf("配置视图缺这两项: %+v", v)
	}
	if len(got) != 1 || got[0] != (MCPState{HTTPEnabled: true, HTTPPort: 9000}) {
		t.Fatalf("下发 %+v", got)
	}
}

// TestConfigStoreRepairsMCPHTTPPort：手改坏的端口载入时修回默认值。
func TestConfigStoreRepairsMCPHTTPPort(t *testing.T) {
	t.Parallel()
	for _, port := range []string{"0", "-1", "70000"} {
		path := filepath.Join(t.TempDir(), configFileName)
		if err := os.WriteFile(path, []byte(`{"mcpHttpPort":`+port+`}`), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := newConfigStore(path, testDefaults()).get().MCPHTTPPort; got != DefaultMCPHTTPPort {
			t.Errorf("端口 %s 载入后为 %d", port, got)
		}
	}
}

// TestNotifyMCPState：mcp_state 事件带上修订号。
func TestNotifyMCPState(t *testing.T) {
	t.Parallel()
	bus := core.NewEventBus()
	ch, cancel := bus.Subscribe()
	defer cancel()
	New(nil, bus, t.TempDir(), "").NotifyMCPState(7)
	if e := <-ch; e.Type != core.EventMCPState || e.Payload != (MCPStateEvent{Revision: 7}) {
		t.Fatalf("事件 %+v", e)
	}
}
