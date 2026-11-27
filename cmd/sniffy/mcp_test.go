// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package main

import (
	"flag"
	"io"
	"strings"
	"testing"

	"github.com/mintfog/sniffy/internal/mcp"
	"github.com/mintfog/sniffy/internal/service"
)

// TestMCPSettings 显式给出的参数覆盖 config.json，没给的沿用 config.json。
func TestMCPSettings(t *testing.T) {
	saved := service.AppConfig{MCPEnabled: true, MCPAllowModify: true, MCPRevealSecrets: true}
	t.Run("config.json 的管理全部", func(t *testing.T) {
		fs := flag.NewFlagSet("sniffy", flag.ContinueOnError)
		m := registerMCPFlags(fs)
		_ = fs.Parse(nil)
		if _, access := m.settings(service.AppConfig{MCPManageAll: true}); !access.ManageAll {
			t.Errorf("应沿用 config.json: %+v", access)
		}
		fs = flag.NewFlagSet("sniffy", flag.ContinueOnError)
		m = registerMCPFlags(fs)
		_ = fs.Parse([]string{"-mcp-manage-all=false"})
		if _, access := m.settings(service.AppConfig{MCPManageAll: true}); access.ManageAll {
			t.Errorf("参数应覆盖 config.json: %+v", access)
		}
	})
	cases := []struct {
		name   string
		args   []string
		on     bool
		access mcp.Access
	}{
		{"沿用 config.json", nil, true, mcp.Access{Modify: true, Reveal: true}},
		{"参数关闭总开关", []string{"-mcp=false"}, false, mcp.Access{Modify: true, Reveal: true}},
		{"-mcp-allow 决定全部档位", []string{"-mcp-allow", "network"}, true, mcp.Access{Network: true, Reveal: true}},
		{"-mcp-allow 为空时两档都关", []string{"-mcp-allow="}, true, mcp.Access{Reveal: true}},
		{"两个档位", []string{"-mcp-allow", "modify, network"}, true, mcp.Access{Modify: true, Network: true, Reveal: true}},
		{"参数关闭原文", []string{"-mcp-reveal-secrets=false"}, true, mcp.Access{Modify: true}},
		{"参数开启管理全部", []string{"-mcp-manage-all"}, true, mcp.Access{Modify: true, Reveal: true, ManageAll: true}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fs := flag.NewFlagSet("sniffy", flag.ContinueOnError)
			m := registerMCPFlags(fs)
			if err := fs.Parse(tc.args); err != nil {
				t.Fatal(err)
			}
			on, access := m.settings(saved)
			if on != tc.on || access != tc.access {
				t.Errorf("得到 %v %+v，应为 %v %+v", on, access, tc.on, tc.access)
			}
		})
	}
	t.Run("参数开启", func(t *testing.T) {
		fs := flag.NewFlagSet("sniffy", flag.ContinueOnError)
		m := registerMCPFlags(fs)
		_ = fs.Parse([]string{"-mcp", "-mcp-reveal-secrets"})
		on, access := m.settings(service.AppConfig{})
		if !on || access != (mcp.Access{Reveal: true}) {
			t.Errorf("得到 %v %+v", on, access)
		}
	})
}

// TestMCPAllowRejectsUnknownTier：写错的档位在解析参数时就报错，不等引擎与虚拟网卡启动。
func TestMCPAllowRejectsUnknownTier(t *testing.T) {
	fs := flag.NewFlagSet("sniffy", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	registerMCPFlags(fs)
	if err := fs.Parse([]string{"-mcp-allow", "modify,admin"}); err == nil || !strings.Contains(err.Error(), `"admin"`) {
		t.Errorf("不认识的档位应报错: %v", err)
	}
}
