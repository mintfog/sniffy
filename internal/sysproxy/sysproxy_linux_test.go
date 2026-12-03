// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

//go:build linux

package sysproxy

import (
	"fmt"
	"os/exec"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func linuxSetSteps(host, port string) []commandStep {
	return []commandStep{
		{args: []string{"set", "org.gnome.system.proxy.http", "host", host}},
		{args: []string{"set", "org.gnome.system.proxy.http", "port", port}},
		{args: []string{"set", "org.gnome.system.proxy.https", "host", host}},
		{args: []string{"set", "org.gnome.system.proxy.https", "port", port}},
		{args: []string{"set", "org.gnome.system.proxy", "use-same-proxy", "true"}},
		{args: []string{"set", "org.gnome.system.proxy", "ignore-hosts", "['localhost', '127.0.0.0/8', '::1']"}},
		{args: []string{"set", "org.gnome.system.proxy", "mode", "manual"}},
	}
}

// linuxModeRead 是 Set 开头读代理模式的步骤；不是 auto 时不碰 PAC 地址。
var linuxModeRead = commandStep{args: []string{"get", "org.gnome.system.proxy", "mode"}, stdout: "'none'"}

func TestSet(t *testing.T) {
	for _, host := range []string{"127.0.0.1", "::1", "proxy's $(name); example"} {
		t.Run(host, func(t *testing.T) {
			mockCommand(t, "gsettings", append([]commandStep{linuxModeRead}, linuxSetSteps(host, "3128")...))
			require.NoError(t, Set(host, 3128))
		})
	}
}

// auto 模式下在用的 PAC 记进本程序的地址再切 manual，Clear 据此还原；地址为空或只剩本程序的不记。
func TestSetKeepsUserPAC(t *testing.T) {
	const corp = "http://wpad.corp/proxy.pac"
	own := withUserPAC(PACURL("127.0.0.1", 3128, ""), corp)
	for _, tt := range []struct {
		name, url string
		write     bool
	}{
		{"用户的 PAC", "'" + corp + "'", true},
		{"本程序记着用户的", "'" + withUserPAC(PACURL("127.0.0.1", 8080, "v1"), corp) + "'", true},
		{"只剩本程序的", "'" + PACURL("127.0.0.1", 8080, "v1") + "'", false},
		{"自动发现", "''", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			steps := []commandStep{
				{args: []string{"get", "org.gnome.system.proxy", "mode"}, stdout: "'auto'"},
				{args: []string{"get", "org.gnome.system.proxy", "autoconfig-url"}, stdout: tt.url},
			}
			if tt.write {
				steps = append(steps, commandStep{args: []string{"set", "org.gnome.system.proxy", "autoconfig-url", own}})
			}
			mockCommand(t, "gsettings", append(steps, linuxSetSteps("127.0.0.1", "3128")...))
			require.NoError(t, Set("127.0.0.1", 3128))
		})
	}
}

func TestSetStopsOnFailure(t *testing.T) {
	for i := range linuxSetSteps("localhost", "8080") {
		t.Run(fmt.Sprintf("步骤%d", i+1), func(t *testing.T) {
			steps := linuxSetSteps("localhost", "8080")[:i+1]
			steps[i].stdout = "写入失败详情"
			steps[i].stderr = "权限不足"
			steps[i].exitCode = 7
			mockCommand(t, "gsettings", append([]commandStep{linuxModeRead}, steps...))

			err := Set("localhost", 8080)
			require.Error(t, err)
			var exitErr *exec.ExitError
			require.ErrorAs(t, err, &exitErr)
			assert.Equal(t, 7, exitErr.ExitCode())
			assert.Contains(t, err.Error(), fmt.Sprint(steps[i].args))
			assert.Contains(t, err.Error(), "写入失败详情")
			assert.Contains(t, err.Error(), "权限不足")
		})
	}
}

func TestClear(t *testing.T) {
	for _, code := range []int{0, 3} {
		t.Run(fmt.Sprintf("退出码%d", code), func(t *testing.T) {
			mockCommand(t, "gsettings", []commandStep{
				{args: []string{"get", "org.gnome.system.proxy", "autoconfig-url"}, stdout: "'http://wpad.corp/proxy.pac'"},
				{
					args:     []string{"set", "org.gnome.system.proxy", "mode", "none"},
					stderr:   "写入失败",
					exitCode: code,
				},
			})

			err := Clear()
			if code == 0 {
				require.NoError(t, err)
				return
			}
			var exitErr *exec.ExitError
			require.ErrorAs(t, err, &exitErr)
			assert.Equal(t, code, exitErr.ExitCode())
			assert.Contains(t, err.Error(), "写入失败")
		})
	}
}

func TestMissingGsettings(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	assert.ErrorIs(t, Set("localhost", 8080), errNoGsettings)
	assert.ErrorIs(t, Clear(), errNoGsettings)
	assert.ErrorIs(t, SetPAC("http://127.0.0.1:8080/sniffy.pac"), errNoGsettings)
	assert.False(t, PointsTo("localhost", 8080))
}

func TestPointsTo(t *testing.T) {
	for _, tt := range []struct {
		name, mode, host, port string
		failAt                 int
		reads                  int
		want                   bool
	}{
		{"匹配", "'manual'\n", "'localhost'\n", "8080\n", -1, 3, true},
		{"空白", " \t'manual'\r\n", " 'localhost' \n", " 8080\r\n", -1, 3, true},
		{"直连", "'none'", "", "", -1, 1, false},
		{"模式读取失败", "'manual'", "", "", 0, 1, false},
		{"主机读取失败", "'manual'", "'localhost'", "", 1, 2, false},
		{"主机不匹配", "'manual'", "'other'", "", -1, 2, false},
		{"端口读取失败", "'manual'", "'localhost'", "8080", 2, 3, false},
		{"端口不匹配", "'manual'", "'localhost'", "8081", -1, 3, false},
		{"端口畸形", "'manual'", "'localhost'", "invalid", -1, 3, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			steps := []commandStep{
				{args: []string{"get", "org.gnome.system.proxy", "mode"}, stdout: tt.mode},
				{args: []string{"get", "org.gnome.system.proxy.http", "host"}, stdout: tt.host},
				{args: []string{"get", "org.gnome.system.proxy.http", "port"}, stdout: tt.port},
			}[:tt.reads]
			if tt.failAt >= 0 {
				steps[tt.failAt].exitCode = 2
			}
			mockCommand(t, "gsettings", steps)
			assert.Equal(t, tt.want, PointsTo("localhost", 8080))
		})
	}
}

// auto 模式下看 PAC 地址：只认 host:port 上本程序的 PAC。
func TestPointsToPAC(t *testing.T) {
	for url, want := range map[string]bool{
		"'http://127.0.0.1:8080/sniffy.pac?v=abc'": true,
		"'http://127.0.0.1:8081/sniffy.pac?v=abc'": false,
		"'http://127.0.0.1:8080/proxy.pac'":        false,
		"'http://wpad.corp/sniffy.pac'":            false,
		"''":                                       false,
	} {
		t.Run(url, func(t *testing.T) {
			mockCommand(t, "gsettings", []commandStep{
				{args: []string{"get", "org.gnome.system.proxy", "mode"}, stdout: "'auto'"},
				{args: []string{"get", "org.gnome.system.proxy", "autoconfig-url"}, stdout: url},
			})
			assert.Equal(t, want, PointsTo("127.0.0.1", 8080))
		})
	}
}

// 在用（auto 模式）的用户 PAC 记进写入的地址；本程序的地址沿用它记下的；没在用的不记。
func TestSetPAC(t *testing.T) {
	const pac = "http://127.0.0.1:8080/sniffy.pac?v=1"
	const withCorp = "http://127.0.0.1:8080/sniffy.pac?prev=http%3A%2F%2Fwpad.corp%2Fproxy.pac&v=1"
	for _, tt := range []struct {
		name  string
		reads []commandStep
		want  string
	}{
		{"没有 PAC", []commandStep{
			{args: []string{"get", "org.gnome.system.proxy", "autoconfig-url"}, stdout: "''"},
			{args: []string{"get", "org.gnome.system.proxy", "mode"}, stdout: "'none'"},
		}, pac},
		{"用户的 PAC 在用", []commandStep{
			{args: []string{"get", "org.gnome.system.proxy", "autoconfig-url"}, stdout: "'http://wpad.corp/proxy.pac'"},
			{args: []string{"get", "org.gnome.system.proxy", "mode"}, stdout: "'auto'"},
		}, withCorp},
		{"用户的 PAC 没在用", []commandStep{
			{args: []string{"get", "org.gnome.system.proxy", "autoconfig-url"}, stdout: "'http://wpad.corp/proxy.pac'"},
			{args: []string{"get", "org.gnome.system.proxy", "mode"}, stdout: "'manual'"},
		}, pac},
		{"本程序的 PAC 沿用记下的", []commandStep{
			{args: []string{"get", "org.gnome.system.proxy", "autoconfig-url"}, stdout: "'http://127.0.0.1:8080/sniffy.pac?prev=http%3A%2F%2Fwpad.corp%2Fproxy.pac&v=0'"},
		}, withCorp},
	} {
		t.Run(tt.name, func(t *testing.T) {
			mockCommand(t, "gsettings", append(tt.reads,
				commandStep{args: []string{"set", "org.gnome.system.proxy", "autoconfig-url", tt.want}},
				commandStep{args: []string{"set", "org.gnome.system.proxy", "mode", "auto"}},
			))
			require.NoError(t, SetPAC(pac))
		})
	}
}

// 本程序的 PAC 记着用户原有的 PAC 时，撤销改为还原它并回到 auto 模式。
func TestClearRestoresUserPAC(t *testing.T) {
	mockCommand(t, "gsettings", []commandStep{
		{args: []string{"get", "org.gnome.system.proxy", "autoconfig-url"}, stdout: "'http://127.0.0.1:8080/sniffy.pac?prev=http%3A%2F%2Fwpad.corp%2Fproxy.pac&v=1'"},
		{args: []string{"set", "org.gnome.system.proxy", "autoconfig-url", "http://wpad.corp/proxy.pac"}},
		{args: []string{"set", "org.gnome.system.proxy", "mode", "auto"}},
	})
	require.NoError(t, Clear())
}

func TestPointsToIPv6(t *testing.T) {
	mockCommand(t, "gsettings", []commandStep{
		{args: []string{"get", "org.gnome.system.proxy", "mode"}, stdout: "'manual'"},
		{args: []string{"get", "org.gnome.system.proxy.http", "host"}, stdout: "'::1'"},
		{args: []string{"get", "org.gnome.system.proxy.http", "port"}, stdout: "65535"},
	})
	assert.True(t, PointsTo("::1", 65535))
}
