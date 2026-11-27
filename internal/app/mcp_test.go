// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package app

import (
	"context"
	"fmt"
	"net"
	"path/filepath"
	"sync"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mintfog/sniffy/internal/mcp"
	"github.com/mintfog/sniffy/internal/service"
)

func newTestHost(t *testing.T, socket string) (*service.Service, *mcp.Host) {
	t.Helper()
	svc := service.New(nil, nil, t.TempDir(), "")
	h := mcp.NewHost(mcp.New(mcp.Options{Service: svc, CAFile: func() (string, error) { return "/cache/public/sniffy-ca.pem", nil }}), mcp.HostOptions{Socket: socket})
	t.Cleanup(func() { h.SetEnabled(false) })
	return svc, h
}

// TestApplyMCPState：档位与总开关都用到运行中的 MCP 上。
func TestApplyMCPState(t *testing.T) {
	_, h := newTestHost(t, "")
	ApplyMCPState(h, service.MCPState{Enabled: true, AllowNetwork: true, RevealSecrets: true})
	if got := h.Server().Access(); got != (mcp.Access{Network: true, Reveal: true}) || !h.Enabled() {
		t.Fatalf("access %+v, enabled %v", got, h.Enabled())
	}
	ApplyMCPState(h, service.MCPState{AllowModify: true, ManageAll: true})
	if got := h.Server().Access(); got != (mcp.Access{Modify: true, ManageAll: true}) || h.Enabled() {
		t.Fatalf("access %+v, enabled %v", got, h.Enabled())
	}
}

// TestDisableMCPDuringToolCalls：经设置关闭 MCP 时，socket 上正在调用 get_status（要读配置）的会话
// 不会让配置更新卡住。
func TestDisableMCPDuringToolCalls(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sniffy", "mcp.sock")
	svc, h := newTestHost(t, path)
	svc.SetMCPApplier(service.MCPState{Enabled: true}, func(st service.MCPState) { ApplyMCPState(h, st) })
	for round := range 3 {
		svc.UpdateConfig(map[string]any{"mcpEnabled": true})
		conn, err := net.Dial("unix", path)
		if err != nil {
			t.Fatal(err)
		}
		c := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "0"}, nil)
		cs, err := c.Connect(context.Background(), &sdk.IOTransport{Reader: conn, Writer: conn}, nil)
		if err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() {
				for {
					if _, err := cs.CallTool(context.Background(), &sdk.CallToolParams{Name: "get_status"}); err != nil {
						return
					}
				}
			})
		}
		time.Sleep(50 * time.Millisecond)
		done := make(chan struct{})
		go func() {
			svc.UpdateConfig(map[string]any{"mcpEnabled": false})
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			// 卡住时清理也会卡住，直接 panic，打出各 goroutine 的栈。
			panic(fmt.Sprintf("第 %d 次关闭卡住", round))
		}
		_ = cs.Close()
		wg.Wait()
	}
}
