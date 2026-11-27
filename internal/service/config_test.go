// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mintfog/sniffy/internal/outboundtls"
)

// testDefaults 复用出厂配置,只把会话容量调小以便断言;供 configStore 级别的用例直接使用。
func testDefaults() AppConfig {
	c := defaultAppConfig()
	c.MaxFlows = 100
	return c
}

// TestDefaultConfig 出厂配置直接决定首次启动的行为,逐项守住。
func TestDefaultConfig(t *testing.T) {
	t.Parallel()
	cfg := newTestService(t).Config()

	if !cfg.EnableHTTPS || cfg.DecryptScope != "all" {
		t.Errorf("默认应全量解密 HTTPS: enableHTTPS=%v scope=%q", cfg.EnableHTTPS, cfg.DecryptScope)
	}
	if cfg.Port != 8080 || !cfg.Recording || !cfg.SystemProxy || !cfg.AutoProxy || !cfg.RunInBackground {
		t.Errorf("默认开关 = %+v", cfg)
	}
	if cfg.Throttle || cfg.ThrottleKiBps != defaultThrottleKiBps {
		t.Errorf("默认限速应关闭但速率有值: %v/%d", cfg.Throttle, cfg.ThrottleKiBps)
	}
	if !cfg.LargeBodyPassthrough || cfg.LargeBodyKiB != defaultLargeBodyKiB {
		t.Errorf("默认透传旁路 = %v/%d", cfg.LargeBodyPassthrough, cfg.LargeBodyKiB)
	}
	if cfg.Upstream || cfg.UpstreamAddr != "" {
		t.Errorf("默认不应启用上游代理: %+v", cfg)
	}
	if len(cfg.TLSInsecureHosts) != 0 {
		t.Fatalf("默认不应跳过任何源站的证书校验: %v", cfg.TLSInsecureHosts)
	}
	if !cfg.TunIPv6 || !cfg.TunBlockQUIC {
		t.Errorf("默认虚拟网卡参数 = IPv6 %v, 拦截 QUIC %v", cfg.TunIPv6, cfg.TunBlockQUIC)
	}
}

func TestEffectiveUpstream(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		cfg  AppConfig
		want string
	}{
		// 关闭开关时回空串,引擎据此判断直连。
		{"开关关闭时为空", AppConfig{Upstream: false, UpstreamAddr: "http://127.0.0.1:7890"}, ""},
		{"开启时取地址", AppConfig{Upstream: true, UpstreamAddr: "http://127.0.0.1:7890"}, "http://127.0.0.1:7890"},
		{"开启但地址为空", AppConfig{Upstream: true}, ""},
		{
			"认证关闭时不添加凭据",
			AppConfig{Upstream: true, UpstreamAddr: "proxy.example:8080", UpstreamUsername: "user", UpstreamPassword: "pass"},
			"proxy.example:8080",
		},
		{
			"关闭认证时移除地址内凭据",
			AppConfig{Upstream: true, UpstreamAddr: "http://old:secret@proxy.example:8080"},
			"http://proxy.example:8080",
		},
		{
			"认证开启时编码凭据",
			AppConfig{Upstream: true, UpstreamAddr: "proxy.example:8080", UpstreamAuth: true, UpstreamUsername: "user@example.com", UpstreamPassword: "p:a/ss"},
			"http://user%40example.com:p%3Aa%2Fss@proxy.example:8080",
		},
		{
			"独立凭据覆盖地址内旧凭据",
			AppConfig{Upstream: true, UpstreamAddr: "http://old:secret@proxy.example:8080", UpstreamAuth: true, UpstreamUsername: "new", UpstreamPassword: "password"},
			"http://new:password@proxy.example:8080",
		},
		// url.UserPassword("", "") 编码出的 "http://:@host" 会让链路发出 Basic Og==,
		// 足以让原本免认证的代理开始回 407。
		{
			"认证开启但凭据全空时不编码",
			AppConfig{Upstream: true, UpstreamAddr: "http://proxy.example:8080", UpstreamAuth: true},
			"http://proxy.example:8080",
		},
		{
			"认证开启但凭据全空时也清掉地址内旧凭据",
			AppConfig{Upstream: true, UpstreamAddr: "http://old:secret@proxy.example:8080", UpstreamAuth: true},
			"http://proxy.example:8080",
		},
		{
			"仅有账号时照常编码",
			AppConfig{Upstream: true, UpstreamAddr: "proxy.example:8080", UpstreamAuth: true, UpstreamUsername: "user"},
			"http://user:@proxy.example:8080",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := tt.cfg.EffectiveUpstream(); got != tt.want {
				t.Errorf("EffectiveUpstream() = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestPatchInt64 前端经 JSON 传来的整数是 float64,桌面端直传 Go 值时可能是 int;带小数的值应被拒。
func TestPatchInt64(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		in     any
		want   int64
		wantOK bool
	}{
		{"int", 42, 42, true},
		{"int64", int64(42), 42, true},
		{"整数 float64", float64(42), 42, true},
		{"零值", float64(0), 0, true},
		{"负数", float64(-8), -8, true},
		{"带小数被拒", 42.5, 42, false},
		{"字符串被拒", "42", 0, false},
		{"nil 被拒", nil, 0, false},
		{"bool 被拒", true, 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, ok := patchInt64(tt.in)
			if ok != tt.wantOK {
				t.Fatalf("ok = %v, want %v", ok, tt.wantOK)
			}
			if ok && got != tt.want {
				t.Errorf("值 = %d, want %d", got, tt.want)
			}
		})
	}
}

func TestToStringSlice(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		in   any
		want []string
	}{
		{"[]any 全字符串", []any{"a", "b"}, []string{"a", "b"}},
		{"[]any 混杂时跳过非字符串", []any{"a", 1, nil, "b"}, []string{"a", "b"}},
		{"空 []any 得到空切片", []any{}, []string{}},
		{"原生 []string 直通", []string{"a"}, []string{"a"}},
		{"其它类型为 nil", "a", nil},
		{"nil 为 nil", nil, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := toStringSlice(tt.in); !slices.Equal(got, tt.want) {
				t.Errorf("toStringSlice() = %#v, want %#v", got, tt.want)
			}
		})
	}
}

// tunAppPath 是未规范化的绝对路径，各平台都是绝对路径。filepath.Join 自己就会 Clean，要拼出来。
var tunAppPath = os.TempDir() + string(filepath.Separator) + "sniffy-apps" + string(filepath.Separator) + ".." + string(filepath.Separator) + "app"

// TestConfigStoreUpdateValidation patch 直接来自前端,非法值应被丢弃而不是写进配置并落盘。
func TestConfigStoreUpdateValidation(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		patch map[string]any
		field func(AppConfig) any
		want  any
	}{
		{"端口下界", map[string]any{"port": float64(1)}, func(c AppConfig) any { return c.Port }, 1},
		{"端口上界", map[string]any{"port": float64(65535)}, func(c AppConfig) any { return c.Port }, 65535},
		{"端口 0 被拒", map[string]any{"port": float64(0)}, func(c AppConfig) any { return c.Port }, 8080},
		{"端口越界被拒", map[string]any{"port": float64(65536)}, func(c AppConfig) any { return c.Port }, 8080},
		{"端口类型不符被拒", map[string]any{"port": "8081"}, func(c AppConfig) any { return c.Port }, 8080},
		{"maxFlows 正数生效", map[string]any{"maxFlows": float64(20)}, func(c AppConfig) any { return c.MaxFlows }, 20},
		{"maxFlows 非正被拒", map[string]any{"maxFlows": float64(0)}, func(c AppConfig) any { return c.MaxFlows }, 100},
		{"限速下界", map[string]any{"throttleKiBps": float64(minThrottleKiBps)}, func(c AppConfig) any { return c.ThrottleKiBps }, minThrottleKiBps},
		{"限速上界", map[string]any{"throttleKiBps": float64(maxThrottleKiBps)}, func(c AppConfig) any { return c.ThrottleKiBps }, maxThrottleKiBps},
		{"限速 0 被拒", map[string]any{"throttleKiBps": float64(0)}, func(c AppConfig) any { return c.ThrottleKiBps }, defaultThrottleKiBps},
		{"限速超上界被拒", map[string]any{"throttleKiBps": float64(maxThrottleKiBps + 1)}, func(c AppConfig) any { return c.ThrottleKiBps }, defaultThrottleKiBps},
		{"旁路阈值正数生效", map[string]any{"largeBodyKiB": float64(512)}, func(c AppConfig) any { return c.LargeBodyKiB }, int64(512)},
		{"旁路阈值非正被拒", map[string]any{"largeBodyKiB": float64(0)}, func(c AppConfig) any { return c.LargeBodyKiB }, defaultLargeBodyKiB},
		{"网卡 IPv6 开关直写", map[string]any{"tunIPv6": false}, func(c AppConfig) any { return c.TunIPv6 }, false},
		{"拦截 QUIC 开关直写", map[string]any{"tunBlockQUIC": false}, func(c AppConfig) any { return c.TunBlockQUIC }, false},
		{"MCP 总开关直写", map[string]any{"mcpEnabled": true}, func(c AppConfig) any { return c.MCPEnabled }, true},
		{"MCP 修改档直写", map[string]any{"mcpAllowModify": true}, func(c AppConfig) any { return c.MCPAllowModify }, true},
		{"MCP 发请求档直写", map[string]any{"mcpAllowNetwork": true}, func(c AppConfig) any { return c.MCPAllowNetwork }, true},
		{"MCP 读取原文直写", map[string]any{"mcpRevealSecrets": true}, func(c AppConfig) any { return c.MCPRevealSecrets }, true},
		{"MCP 管理全部直写", map[string]any{"mcpManageAll": true}, func(c AppConfig) any { return c.MCPManageAll }, true},
		{"MCP 开关类型不符被拒", map[string]any{"mcpEnabled": "true"}, func(c AppConfig) any { return c.MCPEnabled }, false},
		{"绕过列表规范化", map[string]any{"tunBypass": []any{" 10.1.2.3/8 ", "", "192.168.1.5", "10.0.0.0/8", "2001:DB8::/32", "fe80::1"}},
			func(c AppConfig) any { return c.TunBypass }, []string{"10.0.0.0/8", "192.168.1.5/32", "2001:db8::/32", "fe80::1/128"}},
		{"绕过列表可清空", map[string]any{"tunBypass": []any{}}, func(c AppConfig) any { return c.TunBypass }, []string{}},
		{"绕过列表有无效项时整体被拒", map[string]any{"tunBypass": []any{"10.0.0.0/8", "example.com"}}, func(c AppConfig) any { return c.TunBypass }, []string(nil)},
		{"绕过列表范围过大被拒", map[string]any{"tunBypass": []any{"0.0.0.0/1"}}, func(c AppConfig) any { return c.TunBypass }, []string(nil)},
		{"绕过列表带 zone 被拒", map[string]any{"tunBypass": []any{"fe80::1%eth0"}}, func(c AppConfig) any { return c.TunBypass }, []string(nil)},
		{"绕过列表 IPv4 映射地址被拒", map[string]any{"tunBypass": []any{"::ffff:10.0.0.0/104"}}, func(c AppConfig) any { return c.TunBypass }, []string(nil)},
		{"绕过列表非字符串被拒", map[string]any{"tunBypass": []any{"10.0.0.0/8", float64(1)}}, func(c AppConfig) any { return c.TunBypass }, []string(nil)},
		{"应用抓取模式直写", map[string]any{"tunAppMode": "include"}, func(c AppConfig) any { return c.TunAppMode }, "include"},
		{"应用抓取模式无效值被拒", map[string]any{"tunAppMode": "only"}, func(c AppConfig) any { return c.TunAppMode }, "all"},
		{"应用抓取模式类型不符被拒", map[string]any{"tunAppMode": true}, func(c AppConfig) any { return c.TunAppMode }, "all"},
		{"只抓的名单规范化", map[string]any{"tunIncludeApps": []any{" chrome ", "", "chrome", tunAppPath, filepath.Join(os.TempDir(), "app")}},
			func(c AppConfig) any { return c.TunIncludeApps }, []string{"chrome", filepath.Join(os.TempDir(), "app")}},
		{"不抓的名单规范化", map[string]any{"tunExcludeApps": []any{" steam ", "steam"}}, func(c AppConfig) any { return c.TunExcludeApps }, []string{"steam"}},
		{"应用名单可清空", map[string]any{"tunIncludeApps": []any{}}, func(c AppConfig) any { return c.TunIncludeApps }, []string{}},
		{"应用名单有相对路径时整体被拒", map[string]any{"tunExcludeApps": []any{"chrome", "bin/curl"}}, func(c AppConfig) any { return c.TunExcludeApps }, []string(nil)},
		{"布尔开关直写", map[string]any{"enableHTTPS": false}, func(c AppConfig) any { return c.EnableHTTPS }, false},
		{"字符串直写", map[string]any{"decryptScope": "deny"}, func(c AppConfig) any { return c.DecryptScope }, "deny"},
		{"上游地址直写", map[string]any{"upstreamAddr": "http://127.0.0.1:7890"}, func(c AppConfig) any { return c.UpstreamAddr }, "http://127.0.0.1:7890"},
		{"上游认证开关直写", map[string]any{"upstreamAuth": true}, func(c AppConfig) any { return c.UpstreamAuth }, true},
		{"上游账号直写", map[string]any{"upstreamUsername": "proxy-user"}, func(c AppConfig) any { return c.UpstreamUsername }, "proxy-user"},
		{"关闭认证时密码被清除", map[string]any{"upstreamPassword": "proxy-pass"}, func(c AppConfig) any { return c.UpstreamPassword }, ""},
		{"本地代理认证开关直写", map[string]any{"proxyAuth": true}, func(c AppConfig) any { return c.ProxyAuth }, true},
		{"本地代理账号直写", map[string]any{"proxyUsername": "sniffy-user"}, func(c AppConfig) any { return c.ProxyUsername }, "sniffy-user"},
		{"本地代理密码直写", map[string]any{"proxyAuth": true, "proxyPassword": "proxy-pass"}, func(c AppConfig) any { return c.ProxyPassword }, "proxy-pass"},
		{"本地认证关闭时密码被清除", map[string]any{"proxyPassword": "proxy-pass"}, func(c AppConfig) any { return c.ProxyPassword }, ""},
		{"未知字段被忽略", map[string]any{"nope": float64(1)}, func(c AppConfig) any { return c.Port }, 8080},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cs := newConfigStore("", testDefaults())
			got := tt.field(cs.update(tt.patch))
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("字段 = %#v, want %#v", got, tt.want)
			}
		})
	}
}

// 绕过列表条目上限按规范化（去重）之后的条数算。
func TestTunBypassLimit(t *testing.T) {
	t.Parallel()
	values := make([]string, 0, maxTunBypass+2)
	for i := range maxTunBypass {
		values = append(values, fmt.Sprintf("10.%d.%d.0/24", i/256, i%256))
	}
	values = append(values, values[0], " ")
	if got, err := normalizeTunBypass(values); err != nil || len(got) != maxTunBypass {
		t.Fatalf("恰好 %d 项（另有重复与空项）: %d 项, %v", maxTunBypass, len(got), err)
	}
	if _, err := normalizeTunBypass(append(values, "192.0.2.0/24")); err == nil {
		t.Error("超过上限时应报错")
	}
}

// 绕过列表的无效项按实际原因报错：带 zone 的地址不是网段，而不是范围过大。
func TestTunBypassReasons(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ value, reason string }{
		{"fe80::1%eth0", "不是有效的网段"},
		{"fe80::%eth0/64", "不是有效的网段"},
		{"::ffff:10.0.0.0/104", "不是有效的网段"},
		{"example.com", "不是有效的网段"},
		{"128.0.0.0/1", "范围过大"},
	} {
		if _, err := normalizeTunBypass([]string{tc.value}); err == nil || !strings.Contains(err.Error(), tc.reason) {
			t.Errorf("%q: %v，期望原因为「%s」", tc.value, err, tc.reason)
		}
	}
}

// TestConfigStorePersistRoundTrip 配置改完立刻落盘,重建 store 后应逐字段一致。
func TestConfigStorePersistRoundTrip(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), configFileName)
	cs := newConfigStore(path, testDefaults())

	saved := cs.update(map[string]any{
		"port":                 float64(9090),
		"enableHTTPS":          false,
		"recording":            false,
		"maxFlows":             float64(1234),
		"upstream":             true,
		"upstreamAddr":         "http://127.0.0.1:7890",
		"upstreamAuth":         true,
		"upstreamUsername":     "proxy-user",
		"upstreamPassword":     "proxy-pass",
		"autoSystemProxy":      false,
		"throttle":             true,
		"throttleKiBps":        float64(256),
		"largeBodyPassthrough": false,
		"largeBodyKiB":         float64(512),
		"runInBackground":      false,
		"decryptScope":         "allow",
		"decryptAllow":         []any{"*.example.com"},
		"decryptDeny":          []any{"ads.example.com"},
		"tlsInsecureHosts":     []any{"DEV.EXAMPLE.TEST.", "127.0.0.1"},
		"tunIPv6":              false,
		"tunBlockQUIC":         false,
		"tunBypass":            []any{"10.0.0.0/8", "2001:db8::/32"},
	})

	if got := newConfigStore(path, testDefaults()).get(); !reflect.DeepEqual(got, saved) {
		t.Fatalf("重载配置 = %+v\nwant %+v", got, saved)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != 0o600 {
			t.Fatalf("配置文件权限 = %o, want 600", got)
		}
	}
}

func TestConfigStoreNormalizesLegacyUpstreamCredentials(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), configFileName)
	legacy := `{"upstream":true,"upstreamAddr":"http://old-user:old-password@proxy.example:8080","upstreamPassword":"stored-password"}`
	if err := os.WriteFile(path, []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}

	got := newConfigStore(path, testDefaults()).get()
	if got.UpstreamAddr != "http://proxy.example:8080" {
		t.Fatalf("遗留地址 = %q, want 无 userinfo 的地址", got.UpstreamAddr)
	}
	if got.UpstreamPassword != "" {
		t.Fatalf("关闭认证后遗留密码仍在内存中: %q", got.UpstreamPassword)
	}
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(saved), "old-password") || strings.Contains(string(saved), "stored-password") {
		t.Fatalf("规范化后的配置仍含旧密码: %s", saved)
	}
}

func TestConfigStoreMigratesLegacyUpstreamCredentials(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), configFileName)
	legacy := `{"upstream":true,"upstreamAddr":"http://old-user:old-password@proxy.example:8080"}`
	if err := os.WriteFile(path, []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}

	got := newConfigStore(path, testDefaults()).get()
	if !got.UpstreamAuth || got.UpstreamUsername != "old-user" || got.UpstreamPassword != "old-password" {
		t.Fatalf("旧凭据未迁移: %+v", got)
	}
	// 迁移后仍要能拼回可用的上游地址,否则升级即掉认证。
	if want := "http://old-user:old-password@proxy.example:8080"; got.EffectiveUpstream() != want {
		t.Fatalf("EffectiveUpstream() = %q, want %q", got.EffectiveUpstream(), want)
	}
	if view := PublicConfig(got); view.UpstreamAddr != "http://proxy.example:8080" || !view.UpstreamPasswordSet {
		t.Fatalf("对外视图 = %+v", view)
	}
}

func TestConfigStoreClearsPasswordWhenAuthDisabled(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), configFileName)
	cs := newConfigStore(path, testDefaults())
	cs.update(map[string]any{
		"upstream":         true,
		"upstreamAddr":     "http://old-user:old-password@proxy.example:8080",
		"upstreamAuth":     true,
		"upstreamPassword": "secret",
	})

	got := cs.update(map[string]any{"upstreamAuth": false})
	if got.UpstreamAddr != "http://proxy.example:8080" {
		t.Fatalf("关闭认证后地址 = %q, want 无 userinfo 的地址", got.UpstreamAddr)
	}
	if got.UpstreamPassword != "" {
		t.Fatalf("关闭认证后密码 = %q, want 空", got.UpstreamPassword)
	}
	reloaded := newConfigStore(path, testDefaults()).get()
	if reloaded.UpstreamPassword != "" {
		t.Fatalf("重载后密码 = %q, want 空", reloaded.UpstreamPassword)
	}
}

func TestLoadSavedMigratesUpstreamCredentials(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, configFileName)
	if err := os.WriteFile(path, []byte(`{"upstreamAddr":"http://old-user:old-password@proxy.example:8080"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	got, ok := LoadSaved(dir)
	if !ok {
		t.Fatal("应读取旧配置")
	}
	if got.UpstreamAddr != "http://proxy.example:8080" {
		t.Fatalf("LoadSaved 地址 = %q, want 无 userinfo 的地址", got.UpstreamAddr)
	}
	// 旧版本只能靠地址内嵌凭据认证,丢弃而不迁移会让升级后的上游认证静默失效。
	if !got.UpstreamAuth || got.UpstreamUsername != "old-user" || got.UpstreamPassword != "old-password" {
		t.Fatalf("旧凭据未迁移到独立字段: auth=%v user=%q passSet=%v", got.UpstreamAuth, got.UpstreamUsername, got.UpstreamPassword != "")
	}
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(saved), "old-user:old-password@") {
		t.Fatalf("落盘配置仍在地址里内嵌凭据: %s", saved)
	}
}

// TestLoadSavedKeepsDefaultsForMissingFields LoadSaved 触发迁移时会整体回写 config.json,
// 以零值为底解码就会把文件里缺失的字段固化成 false。
func TestLoadSavedKeepsDefaultsForMissingFields(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, configFileName)
	partial := `{"port":9090,"upstream":true,"upstreamAddr":"http://u:p@proxy.example:8080"}`
	if err := os.WriteFile(path, []byte(partial), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := LoadSaved(dir); !ok {
		t.Fatal("应读取旧配置")
	}

	got := newConfigStore(path, testDefaults()).get()
	if !got.EnableHTTPS || !got.Recording || !got.SystemProxy || !got.AutoProxy || !got.RunInBackground || !got.LargeBodyPassthrough {
		t.Fatalf("缺失字段被回写成零值: %+v", got)
	}
	if got.Port != 9090 || !got.Upstream {
		t.Fatalf("文件中已有的字段被覆盖: %+v", got)
	}
}

// TestConfigFileWithBOM Windows PowerShell 5.1 的 Set-Content -Encoding UTF8 与旧版记事本保存时
// 都会写入 UTF-8 BOM，带 BOM 的配置不能被当作损坏而退回出厂默认值。
func TestConfigFileWithBOM(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, configFileName)
	content := "\ufeff" + `{"port":9090,"systemProxy":false,"autoSystemProxy":false}`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	saved, ok := LoadSaved(dir)
	if !ok || saved.Port != 9090 {
		t.Fatalf("LoadSaved 未读出带 BOM 的配置: ok=%v port=%d", ok, saved.Port)
	}
	got := newConfigStore(path, testDefaults()).get()
	if got.Port != 9090 || got.SystemProxy || got.AutoProxy {
		t.Fatalf("带 BOM 的配置未生效: %+v", got)
	}
}

func TestPublicConfigDoesNotExposePassword(t *testing.T) {
	view := PublicConfig(AppConfig{
		UpstreamAddr:     "http://user:secret@proxy.example:8080",
		UpstreamPassword: "secret",
		ProxyAuth:        true,
		ProxyUsername:    "sniffy-user",
		ProxyPassword:    "local-secret",
	})
	if !view.UpstreamPasswordSet {
		t.Fatal("已设置密码时 UpstreamPasswordSet 应为 true")
	}
	if !view.ProxyPasswordSet || view.ProxyUsername != "sniffy-user" || !view.ProxyAuth {
		t.Fatalf("本地代理认证视图不正确: %+v", view)
	}
	if view.UpstreamAddr != "http://proxy.example:8080" {
		t.Fatalf("公开配置地址仍含 userinfo: %q", view.UpstreamAddr)
	}
	data, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "secret") || strings.Contains(string(data), "local-secret") ||
		strings.Contains(string(data), `"upstreamPassword":`) || strings.Contains(string(data), `"proxyPassword":`) {
		t.Fatalf("公开配置不应包含密码字段: %s", data)
	}
}

// TestPublicConfigKeepsUnparsableAddrWithoutCredentials 地址解析不了时不能整串丢弃:
// IPv6 zone、未转义的 % 这类不含凭据的地址也解析不了,回空串会让前端以为地址被清空。
func TestPublicConfigKeepsUnparsableAddrWithoutCredentials(t *testing.T) {
	t.Parallel()
	for _, addr := range []string{"http://[fe80::1%eth0]:8080", "http://gw%.example:3128", "proxy%"} {
		if got := PublicConfig(AppConfig{UpstreamAddr: addr}).UpstreamAddr; got != addr {
			t.Errorf("PublicConfig(%q).UpstreamAddr = %q, want 原样保留", addr, got)
		}
	}
	// 不可解析但带凭据时仍不能泄露。
	got := PublicConfig(AppConfig{UpstreamAddr: "http://user:pa/ss@gw%.example:3128"}).UpstreamAddr
	if strings.Contains(got, "pa/ss") || strings.Contains(got, "user") {
		t.Fatalf("对外视图泄露了凭据: %q", got)
	}
	if got == "" {
		t.Fatal("对外视图不应整串丢弃地址")
	}
}

// TestPublicConfigDoesNotLeakSentinelAccount 对外视图会被前端回灌再下发,其中留下
// "xxxxx@" 哨兵就会被当成合法 userinfo 迁成一个不存在的账号,并把 upstreamAuth 置真。
func TestPublicConfigDoesNotLeakSentinelAccount(t *testing.T) {
	t.Parallel()
	// 未转义的 % 让 url.Parse 失败,凭据不会被规范化剥离。
	const raw = "http://user:pa%ss@proxy.example:8080"
	view := PublicConfig(AppConfig{UpstreamAddr: raw})
	if strings.Contains(view.UpstreamAddr, "@") {
		t.Fatalf("对外视图不应留下 userinfo 残留: %q", view.UpstreamAddr)
	}
	if !strings.Contains(view.UpstreamAddr, "proxy.example:8080") {
		t.Fatalf("对外视图丢失了地址主体: %q", view.UpstreamAddr)
	}

	cs := newConfigStore(filepath.Join(t.TempDir(), configFileName), defaultAppConfig())
	cs.cfg.UpstreamAddr = raw
	got := cs.update(map[string]any{"upstreamAddr": view.UpstreamAddr})
	if got.UpstreamAuth || got.UpstreamUsername != "" {
		t.Fatalf("回灌对外视图不应凭空造出账号: auth=%v user=%q", got.UpstreamAuth, got.UpstreamUsername)
	}
}

// TestConfigStoreLoadKeepsDefaultsForMissingFields 旧版本写下的 config.json 缺字段时,缺的部分保持出厂值而非清零。
func TestConfigStoreLoadKeepsDefaultsForMissingFields(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), configFileName)
	if err := os.WriteFile(path, []byte(`{"port":9090}`), 0o644); err != nil {
		t.Fatal(err)
	}

	got := newConfigStore(path, testDefaults()).get()
	if got.Port != 9090 {
		t.Errorf("文件里的字段应生效: port=%d", got.Port)
	}
	if !got.EnableHTTPS || !got.RunInBackground || got.LargeBodyKiB != defaultLargeBodyKiB {
		t.Errorf("缺失字段应保持默认: %+v", got)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("载入旧配置后权限 = %o, want 600", perm)
		}
	}
}

// TestConfigStoreLoadRepairsInvalidValues 手改坏的数值型配置(0 速率、非正阈值)在载入时修回默认值。
func TestConfigStoreLoadRepairsInvalidValues(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		content string
		check   func(*testing.T, AppConfig)
	}{
		{
			name:    "限速为 0",
			content: `{"throttle":true,"throttleKiBps":0}`,
			check: func(t *testing.T, c AppConfig) {
				if c.ThrottleKiBps != defaultThrottleKiBps {
					t.Errorf("限速 = %d, want %d", c.ThrottleKiBps, defaultThrottleKiBps)
				}
			},
		},
		{
			name:    "限速超上界",
			content: `{"throttleKiBps":99999999999}`,
			check: func(t *testing.T, c AppConfig) {
				if c.ThrottleKiBps != defaultThrottleKiBps {
					t.Errorf("限速 = %d, want %d", c.ThrottleKiBps, defaultThrottleKiBps)
				}
			},
		},
		{
			name:    "旁路阈值为负",
			content: `{"largeBodyKiB":-1}`,
			check: func(t *testing.T, c AppConfig) {
				if c.LargeBodyKiB != defaultLargeBodyKiB {
					t.Errorf("阈值 = %d, want %d", c.LargeBodyKiB, defaultLargeBodyKiB)
				}
			},
		},
		{
			name:    "整个文件是坏 JSON",
			content: `{ 坏掉了`,
			check: func(t *testing.T, c AppConfig) {
				if !reflect.DeepEqual(c, testDefaults()) {
					t.Errorf("坏文件应整体退回默认值: %+v", c)
				}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), configFileName)
			if err := os.WriteFile(path, []byte(tt.content), 0o644); err != nil {
				t.Fatal(err)
			}
			tt.check(t, newConfigStore(path, testDefaults()).get())
		})
	}
}

// TestLoadSaved 装配层在引擎创建前读回上次的设置;读不到时回 false,由调用方走默认值。
func TestLoadSaved(t *testing.T) {
	t.Parallel()

	t.Run("目录为空", func(t *testing.T) {
		t.Parallel()
		if _, ok := LoadSaved(""); ok {
			t.Error("空目录应返回 false")
		}
	})
	t.Run("文件不存在", func(t *testing.T) {
		t.Parallel()
		if _, ok := LoadSaved(t.TempDir()); ok {
			t.Error("无配置文件应返回 false")
		}
	})
	t.Run("坏 JSON", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, configFileName), []byte("{坏"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, ok := LoadSaved(dir); ok {
			t.Error("坏 JSON 应返回 false")
		}
	})
	t.Run("正常读取", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		newConfigStore(filepath.Join(dir, configFileName), testDefaults()).update(map[string]any{"port": float64(9091)})
		got, ok := LoadSaved(dir)
		if !ok || got.Port != 9091 {
			t.Fatalf("读取结果 = %+v ok=%v", got, ok)
		}
	})
}

// TestAlignSystemProxyPersists 桌面端启动时自动开启系统代理,该状态要写回并落盘配置。
func TestAlignSystemProxyPersists(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	svc := New(nil, nil, dir, "")
	svc.UpdateConfig(map[string]any{"autoSystemProxy": true})
	svc.SetSystemProxyApplier(func(bool) error { return nil })

	svc.AlignSystemProxy()
	if !svc.Config().SystemProxy {
		t.Error("状态未写入内存配置")
	}
	if got, ok := LoadSaved(dir); !ok || !got.SystemProxy {
		t.Errorf("状态未落盘: %+v ok=%v", got, ok)
	}
}

func TestUpdateConfigParsesDecryptScope(t *testing.T) {
	t.Parallel()
	svc := newTestService(t)

	var got struct {
		enabled bool
		mode    string
		allow   []string
		deny    []string
		calls   int
	}
	svc.SetDecryptScopeApplier(func(enabled bool, mode string, allow, deny []string) error {
		got.enabled, got.mode, got.allow, got.deny = enabled, mode, allow, deny
		got.calls++
		return nil
	})

	// 模拟 JSON 解码后的 patch:数组元素为 []any。
	svc.UpdateConfig(map[string]any{
		"enableHTTPS":  true,
		"decryptScope": "allow",
		"decryptAllow": []any{"*.example.com", "api.test.com"},
		"decryptDeny":  []any{"ads.example.com"},
	})

	if got.calls != 1 {
		t.Fatalf("applier 应被调用 1 次,实际 %d", got.calls)
	}
	if !got.enabled || got.mode != "allow" {
		t.Errorf("enabled/mode = %v/%q, want true/allow", got.enabled, got.mode)
	}
	if !slices.Equal(got.allow, []string{"*.example.com", "api.test.com"}) {
		t.Errorf("allow = %v", got.allow)
	}
	if !slices.Equal(got.deny, []string{"ads.example.com"}) {
		t.Errorf("deny = %v", got.deny)
	}

	cfg := svc.Config()
	if cfg.DecryptScope != "allow" || len(cfg.DecryptAllow) != 2 || len(cfg.DecryptDeny) != 1 {
		t.Errorf("配置未正确保存: %+v", cfg)
	}
}

func TestUpdateConfigClearsDecryptList(t *testing.T) {
	t.Parallel()
	svc := newTestService(t)
	svc.UpdateConfig(map[string]any{"decryptAllow": []any{"a.com"}})
	if len(svc.Config().DecryptAllow) != 1 {
		t.Fatalf("初始白名单未写入")
	}
	// 传空数组应清空列表。
	svc.UpdateConfig(map[string]any{"decryptAllow": []any{}})
	if len(svc.Config().DecryptAllow) != 0 {
		t.Errorf("空数组应清空白名单,实际 %v", svc.Config().DecryptAllow)
	}
}

func TestUpdateConfigAppliesThrottle(t *testing.T) {
	t.Parallel()
	svc := newTestService(t)

	type throttleCall struct {
		enabled bool
		rate    int64
	}
	var got []throttleCall
	svc.SetThrottleApplier(func(enabled bool, rate int64) error {
		got = append(got, throttleCall{enabled: enabled, rate: rate})
		return nil
	})

	cfg := svc.UpdateConfig(map[string]any{"throttle": true, "throttleKiBps": float64(256)})
	if !cfg.Throttle || cfg.ThrottleKiBps != 256 {
		t.Fatalf("限速配置未写入: %+v", cfg)
	}
	cfg = svc.UpdateConfig(map[string]any{"throttleKiBps": float64(64)})
	if !cfg.Throttle || cfg.ThrottleKiBps != 64 {
		t.Fatalf("单独修改速率未生效: %+v", cfg)
	}
	cfg = svc.UpdateConfig(map[string]any{"throttleKiBps": float64(0)})
	if cfg.ThrottleKiBps != 64 {
		t.Fatalf("非法速率覆盖了有效配置: %+v", cfg)
	}
	// 与限速无关的字段变更不该重建限速器。
	svc.UpdateConfig(map[string]any{"port": float64(8081)})
	cfg = svc.UpdateConfig(map[string]any{"throttle": false})
	if cfg.Throttle {
		t.Fatal("throttle 应可关闭")
	}
	want := []throttleCall{
		{enabled: true, rate: 256},
		{enabled: true, rate: 64},
		{enabled: false, rate: 64},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("throttle applier = %v, want %v", got, want)
	}
}

func TestThrottleRateDefaultsForLegacyConfig(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), configFileName)
	if err := os.WriteFile(path, []byte(`{"throttle":true}`), 0o644); err != nil {
		t.Fatal(err)
	}
	cs := newConfigStore(path, AppConfig{ThrottleKiBps: defaultThrottleKiBps})
	if got := cs.get().ThrottleKiBps; got != defaultThrottleKiBps {
		t.Fatalf("旧配置限速默认值 = %d KiB/s,期望 %d", got, defaultThrottleKiBps)
	}
}

// TestUpdateConfigAppliesUpstream 上游地址以合并后的最终配置下发(引擎侧幂等),关掉开关时下发空串。
func TestUpdateConfigAppliesUpstream(t *testing.T) {
	t.Parallel()
	svc := newTestService(t)
	var got []string
	svc.SetUpstreamApplier(func(addr string) error {
		got = append(got, addr)
		return nil
	})

	svc.UpdateConfig(map[string]any{
		"upstream": true, "upstreamAddr": "http://127.0.0.1:7890",
		"upstreamAuth": true, "upstreamUsername": "user", "upstreamPassword": "p:a/ss",
	})
	svc.UpdateConfig(map[string]any{"upstream": false})

	want := []string{"http://user:p%3Aa%2Fss@127.0.0.1:7890", ""}
	if !slices.Equal(got, want) {
		t.Fatalf("upstream applier = %v, want %v", got, want)
	}
}

// TestUpdateConfigSystemProxyOnlyOnChange 前端每次推送都带 systemProxy,
// 仅在值变化时才执行外部命令。
func TestUpdateConfigSystemProxyOnlyOnChange(t *testing.T) {
	t.Parallel()
	svc := newTestService(t)
	var got []bool
	svc.SetSystemProxyApplier(func(enabled bool) error {
		got = append(got, enabled)
		return nil
	})

	svc.UpdateConfig(map[string]any{"systemProxy": true}) // 与当前值相同:不动
	svc.UpdateConfig(map[string]any{"port": float64(8081)})
	svc.UpdateConfig(map[string]any{"systemProxy": false})
	svc.UpdateConfig(map[string]any{"systemProxy": false}) // 重复推送:不动
	svc.UpdateConfig(map[string]any{"systemProxy": true})

	if want := []bool{false, true}; !slices.Equal(got, want) {
		t.Fatalf("系统代理 applier = %v, want %v", got, want)
	}
}

// TestPassthroughApplier 旁路开关与阈值要在注入时立刻按持久化配置生效一次,
// 之后仅在这两个字段变化时下发。
func TestPassthroughApplier(t *testing.T) {
	t.Parallel()
	svc := newTestService(t)

	type call struct {
		enabled   bool
		threshold int64
	}
	var got []call
	svc.SetPassthroughApplier(func(enabled bool, threshold int64) error {
		got = append(got, call{enabled, threshold})
		return nil
	})

	svc.UpdateConfig(map[string]any{"largeBodyKiB": float64(512)})
	svc.UpdateConfig(map[string]any{"largeBodyPassthrough": false})
	svc.UpdateConfig(map[string]any{"largeBodyKiB": float64(0)}) // 非法值:既不写入也不下发
	svc.UpdateConfig(map[string]any{"port": float64(8081)})      // 无关字段:不下发

	want := []call{
		{true, defaultLargeBodyKiB * 1024},
		{true, 512 * 1024},
		{false, 512 * 1024},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("旁路 applier = %v, want %v", got, want)
	}
}

func TestUpdateConfigTogglesRecording(t *testing.T) {
	t.Parallel()
	svc := newTestService(t)
	if !svc.IsRecording() {
		t.Fatal("默认应处于录制态")
	}
	svc.UpdateConfig(map[string]any{"recording": false})
	if svc.IsRecording() {
		t.Error("配置关闭录制后应停止录制")
	}
	svc.UpdateConfig(map[string]any{"port": float64(8081)})
	if svc.IsRecording() {
		t.Error("无关配置变更不应重新打开录制")
	}
	svc.UpdateConfig(map[string]any{"recording": true})
	if !svc.IsRecording() {
		t.Error("配置开启录制后应恢复录制")
	}
}

// TestUpdateConfigResizesSessionStore 调小会话上限应立刻生效并淘汰超出的旧记录。
func TestUpdateConfigResizesSessionStore(t *testing.T) {
	t.Parallel()
	svc := newTestService(t)
	for _, id := range []string{"a", "b", "c", "d"} {
		svc.RecordFlowStarted(newFlow(id))
	}

	svc.UpdateConfig(map[string]any{"maxFlows": float64(2)})

	list, total := svc.Sessions(1, 10)
	if total != 2 {
		t.Fatalf("缩容后总数 = %d, want 2", total)
	}
	if got := sessionIDs(list); !slices.Equal(got, []string{"d", "c"}) {
		t.Fatalf("缩容应淘汰最旧的,剩下 %v", got)
	}
	// 非法值不该动存储。
	svc.UpdateConfig(map[string]any{"maxFlows": float64(0)})
	if _, total := svc.Sessions(1, 10); total != 2 {
		t.Fatalf("非法上限不应改动存储,总数 = %d", total)
	}
}

// TestUpdateConfigWithoutAppliers headless 与浏览器预览下多数 applier 未注入,配置更新应静默跳过。
func TestUpdateConfigWithoutAppliers(t *testing.T) {
	t.Parallel()
	svc := New(nil, nil, "", "")
	cfg := svc.UpdateConfig(map[string]any{
		"upstream": true, "upstreamAddr": "http://127.0.0.1:7890",
		"systemProxy": false, "throttle": true, "throttleKiBps": float64(64),
		"largeBodyPassthrough": false, "largeBodyKiB": float64(128),
		"enableHTTPS": false, "decryptScope": "deny", "decryptDeny": []any{"a.com"},
	})
	if cfg.UpstreamAddr != "http://127.0.0.1:7890" || cfg.ThrottleKiBps != 64 || cfg.LargeBodyKiB != 128 {
		t.Fatalf("未注入 applier 时配置本身仍应写入: %+v", cfg)
	}
}

// TestRedactUpstreamError url.Parse 的错误串原样回显输入地址,而不可解析的地址不会
// 被规范化剥离凭据,只能在写进日志前抹掉。
func TestRedactUpstreamError(t *testing.T) {
	t.Parallel()
	_, err := url.Parse("http://user:sup3rsecret@proxy.example:8o8o/x")
	if err == nil {
		t.Fatal("用例地址应解析失败")
	}
	got := RedactUpstreamError(err).Error()
	if strings.Contains(got, "sup3rsecret") || strings.Contains(got, "user") {
		t.Fatalf("错误串仍含凭据: %s", got)
	}
	if !strings.Contains(got, "proxy.example") {
		t.Fatalf("错误串丢失了定位信息: %s", got)
	}
	plain := errors.New("普通错误")
	if RedactUpstreamError(plain) != plain {
		t.Error("非 url.Error 应原样返回")
	}
}

func TestRedactUserinfo(t *testing.T) {
	t.Parallel()
	tests := []struct{ in, want string }{
		{"http://user:pass@proxy.example:8080", "http://xxxxx@proxy.example:8080"},
		{"user:pass@proxy.example:8080", "xxxxx@proxy.example:8080"},
		{"http://proxy.example:8080", "http://proxy.example:8080"},
		{"http://user:pa@ss@proxy.example/path", "http://xxxxx@proxy.example/path"},
		// 密码里未转义的 /?# 会把 authority 提前截断,凭据落在后面那段,只按 authority 找会漏掉。
		{"http://user:pa/ss@proxy.example:3128", "http://xxxxx@proxy.example:3128"},
		{"http://user:pa?ss@proxy.example:3128", "http://xxxxx@proxy.example:3128"},
		{"", ""},
	}
	for _, tt := range tests {
		if got := redactUserinfo(tt.in); got != tt.want {
			t.Errorf("redactUserinfo(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

// TestUpdateConfigAppliesInWriteOrder 锁定「写入顺序 = 下发顺序」:第一个更新在 applier
// 内部停住时第二个更新到来,若写入与下发不是一个整体,运行时会停在陈旧值上,与持久化
// 配置相矛盾 —— 配置显示认证已关闭,监听端却仍开着,或者反过来。
func TestUpdateConfigAppliesInWriteOrder(t *testing.T) {
	t.Parallel()
	svc := newTestService(t)

	var mu sync.Mutex
	var applied []bool
	entered := make(chan struct{})
	release := make(chan struct{})
	svc.SetProxyAuthApplier(func(enabled bool, _, _ string) error {
		if enabled { // 只有「开启」这一次停住，注入时的初始下发不受影响
			close(entered)
			<-release
		}
		// 记在等待之后:applied 的顺序即实际生效顺序。
		mu.Lock()
		applied = append(applied, enabled)
		mu.Unlock()
		return nil
	})

	firstDone := make(chan struct{})
	go func() {
		defer close(firstDone)
		svc.UpdateConfig(map[string]any{"proxyAuth": true, "proxyUsername": "u", "proxyPassword": "p"})
	}()
	<-entered

	secondDone := make(chan struct{})
	go func() {
		defer close(secondDone)
		svc.UpdateConfig(map[string]any{"proxyAuth": false})
	}()
	// 留出抢跑窗口:串行化后第二个更新必然还堵着,未串行化则早已跑完。
	select {
	case <-secondDone:
		t.Error("第二个更新在第一个仍持有下发过程时就完成了")
	case <-time.After(100 * time.Millisecond):
	}

	close(release)
	<-firstDone
	<-secondDone

	mu.Lock()
	last := applied[len(applied)-1]
	mu.Unlock()
	if got := svc.Config().ProxyAuth; last != got {
		t.Fatalf("运行时认证状态与持久化配置相反: 最后下发 %v, 配置 %v (下发序列 %v)", last, got, applied)
	}
	if last {
		t.Fatalf("最终应停在关闭状态, 下发序列 %v", applied)
	}
}

func TestTLSInsecureHostsPatch(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		in   any
		want []string
		ok   bool
	}{
		{"原生字符串数组", []string{"DEV.EXAMPLE.TEST.", "127.0.0.1", "dev.example.test"}, []string{"127.0.0.1", "dev.example.test"}, true},
		{"JSON 字符串数组", []any{"B.EXAMPLE.TEST", "a.example.test"}, []string{"a.example.test", "b.example.test"}, true},
		{"空 JSON 数组撤销", []any{}, nil, true},
		{"空原生数组撤销", []string{}, nil, true},
		{"混杂数字", []any{"dev.example.test", 1}, nil, false},
		{"混杂 null", []any{"dev.example.test", nil}, nil, false},
		{"字符串", "dev.example.test", nil, false},
		{"null", nil, nil, false},
		{"对象", map[string]any{"host": "dev.example.test"}, nil, false},
		{"空元素", []string{""}, nil, false},
		{"首尾空白", []string{" dev.example.test "}, nil, false},
		{"URL", []string{"https://dev.example.test"}, nil, false},
		{"端口", []string{"dev.example.test:443"}, nil, false},
		{"通配符", []string{"*.example.test"}, nil, false},
		{"部分合法", []string{"dev.example.test", "*.example.test"}, nil, false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			got, ok := stringListPatch(test.in, outboundtls.NormalizeHosts)
			if ok != test.ok || ok && !slices.Equal(got, test.want) {
				t.Fatalf("名单补丁 = %v/%v, want %v/%v", got, ok, test.want, test.ok)
			}
			store := newConfigStore("", defaultAppConfig())
			previous := []string{"existing.example.test"}
			store.update(map[string]any{"tlsInsecureHosts": previous})
			config := store.update(map[string]any{"tlsInsecureHosts": test.in, "recording": false})
			want := previous
			if test.ok {
				want = test.want
			}
			if !slices.Equal(config.TLSInsecureHosts, want) || config.Recording {
				t.Fatalf("名单补丁应独立合并并拒绝非法字段: %+v, want %v", config, want)
			}
		})
	}
}

func TestLoadTLSInsecureHosts(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		raw  string
		want []string
	}{
		{"缺失字段", `{"port":9090}`, nil},
		{"正规化", `{"port":9090,"tlsInsecureHosts":["DEV.EXAMPLE.TEST.","127.0.0.1","dev.example.test"]}`, []string{"127.0.0.1", "dev.example.test"}},
		{"非法通配符整表清空", `{"port":9090,"tlsInsecureHosts":["dev.example.test","*.example.test"]}`, nil},
		{"混杂类型整表清空", `{"port":9090,"tlsInsecureHosts":["dev.example.test",1]}`, nil},
		{"混杂 null 整表清空", `{"port":9090,"tlsInsecureHosts":["dev.example.test",null]}`, nil},
		{"字符串类型清空", `{"port":9090,"tlsInsecureHosts":"dev.example.test"}`, nil},
		{"对象类型清空", `{"port":9090,"tlsInsecureHosts":{"host":"dev.example.test"}}`, nil},
		{"空表", `{"port":9090,"tlsInsecureHosts":[]}`, nil},
		{"null", `{"port":9090,"tlsInsecureHosts":null}`, nil},
	}
	for _, test := range tests {
		for _, loader := range []string{"store", "saved"} {
			t.Run(test.name+"/"+loader, func(t *testing.T) {
				t.Parallel()
				dir := t.TempDir()
				path := filepath.Join(dir, configFileName)
				if err := os.WriteFile(path, []byte(test.raw), 0o600); err != nil {
					t.Fatal(err)
				}
				var config AppConfig
				if loader == "store" {
					config = newConfigStore(path, defaultAppConfig()).get()
				} else {
					var ok bool
					config, ok = LoadSaved(dir)
					if !ok {
						t.Fatal("TLS 名单损坏不应丢弃其他持久化设置")
					}
				}
				if config.Port != 9090 || !config.EnableHTTPS || !slices.Equal(config.TLSInsecureHosts, test.want) {
					t.Fatalf("加载名单 = %+v, want port=9090 hosts=%v", config, test.want)
				}
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				var saved AppConfig
				if err := json.Unmarshal(data, &saved); err != nil {
					t.Fatalf("配置文件仍保留非法名单: %s: %v", data, err)
				}
				if !slices.Equal(saved.TLSInsecureHosts, test.want) {
					t.Fatalf("磁盘名单 = %v, want %v", saved.TLSInsecureHosts, test.want)
				}
			})
		}
	}
}

func TestTLSInsecureHostsApplier(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	New(nil, nil, dir, "").UpdateConfig(map[string]any{"tlsInsecureHosts": []string{"DEV.EXAMPLE.TEST."}})
	svc := New(nil, nil, dir, "")
	var calls [][]string
	svc.SetTLSInsecureHostsApplier(func(hosts []string) error {
		calls = append(calls, slices.Clone(hosts))
		return nil
	})
	svc.UpdateConfig(map[string]any{"tlsInsecureHosts": []any{"dev.example.test", 1}})
	svc.UpdateConfig(map[string]any{"tlsInsecureHosts": []any{"DEV.EXAMPLE.TEST."}})
	svc.UpdateConfig(map[string]any{"port": float64(9090)})
	svc.UpdateConfig(map[string]any{"tlsInsecureHosts": []any{"next.example.test"}})
	svc.UpdateConfig(map[string]any{"tlsInsecureHosts": []any{}})
	svc.UpdateConfig(map[string]any{"tlsInsecureHosts": []string{}})
	svc.SetTLSInsecureHostsApplier(nil)
	want := [][]string{{"dev.example.test"}, {"next.example.test"}, nil}
	if len(calls) != len(want) {
		t.Fatalf("名单回调 = %v, want %v", calls, want)
	}
	for i := range want {
		if !slices.Equal(calls[i], want[i]) {
			t.Fatalf("名单回调 = %v, want %v", calls, want)
		}
	}
	if config, ok := LoadSaved(dir); !ok || len(config.TLSInsecureHosts) != 0 {
		t.Fatalf("撤销名单未保存: %+v/%v", config, ok)
	}
}

func TestTLSInsecureHostsCopies(t *testing.T) {
	t.Parallel()
	want := []string{"dev.example.test"}
	defaults := defaultAppConfig()
	defaults.TLSInsecureHosts = slices.Clone(want)
	store := newConfigStore("", defaults)
	defaults.TLSInsecureHosts[0] = "defaults-mutation.example.test"
	if got := store.get().TLSInsecureHosts; !slices.Equal(got, want) {
		t.Fatalf("默认配置切片被外部修改: %v", got)
	}
	svc := newTestService(t)
	input := slices.Clone(want)
	config := svc.UpdateConfig(map[string]any{"tlsInsecureHosts": input})
	input[0] = "input-mutation.example.test"
	config.TLSInsecureHosts[0] = "result-mutation.example.test"
	config = svc.Config()
	view := PublicConfig(config)
	view.TLSInsecureHosts[0] = "view-mutation.example.test"
	config.TLSInsecureHosts[0] = "config-mutation.example.test"
	var callbackHosts []string
	svc.SetTLSInsecureHostsApplier(func(hosts []string) error {
		callbackHosts = hosts
		if len(hosts) != 0 {
			hosts[0] = "callback-mutation.example.test"
		}
		return nil
	})
	if !slices.Equal(svc.Config().TLSInsecureHosts, want) {
		t.Fatalf("名单被配置副本或初始回调修改: %v", svc.Config().TLSInsecureHosts)
	}
	config = svc.UpdateConfig(map[string]any{"tlsInsecureHosts": []string{"next.example.test"}})
	callbackHosts[0] = "retained-callback-mutation.example.test"
	want = []string{"next.example.test"}
	if !slices.Equal(config.TLSInsecureHosts, want) || !slices.Equal(svc.Config().TLSInsecureHosts, want) {
		t.Fatalf("名单被更新回调修改: result=%v config=%v", config.TLSInsecureHosts, svc.Config().TLSInsecureHosts)
	}
	data, err := json.Marshal(PublicConfig(svc.Config()))
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	if hosts, ok := fields["tlsInsecureHosts"].([]any); !ok || len(hosts) != 1 || hosts[0] != want[0] {
		t.Fatalf("对外视图缺失源站例外名单: %s", data)
	}
}

func TestTLSInsecureHostsAppliesInWriteOrder(t *testing.T) {
	t.Parallel()
	svc := newTestService(t)
	entered := make(chan struct{})
	release := make(chan struct{})
	var applied [][]string
	svc.SetTLSInsecureHostsApplier(func(hosts []string) error {
		if len(hosts) != 0 {
			close(entered)
			<-release
		}
		applied = append(applied, slices.Clone(hosts))
		return nil
	})
	firstDone := make(chan struct{})
	go func() {
		defer close(firstDone)
		svc.UpdateConfig(map[string]any{"tlsInsecureHosts": []string{"dev.example.test"}})
	}()
	<-entered
	secondDone := make(chan struct{})
	go func() {
		defer close(secondDone)
		svc.UpdateConfig(map[string]any{"tlsInsecureHosts": []any{}})
	}()
	select {
	case <-secondDone:
		t.Error("撤销在前一次名单下发完成前抢跑")
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	<-firstDone
	<-secondDone
	if len(applied) != 3 || len(applied[0]) != 0 || !slices.Equal(applied[1], []string{"dev.example.test"}) || len(applied[2]) != 0 {
		t.Fatalf("名单下发顺序 = %v", applied)
	}
	if len(svc.Config().TLSInsecureHosts) != 0 {
		t.Fatalf("最终配置应已撤销例外: %v", svc.Config().TLSInsecureHosts)
	}
}

// TestTunAppsApplier 注入时以持久化值下发一次，此后只在模式或当前模式那份名单变了时下发；两份名单各自
// 保留，名单是副本。
func TestTunAppsApplier(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	New(nil, nil, dir, "").UpdateConfig(map[string]any{"tunAppMode": "exclude", "tunExcludeApps": []any{"steam"}})
	svc := New(nil, nil, dir, "")
	type call struct {
		mode string
		apps []string
	}
	var calls []call
	svc.SetTunAppsApplier(func(mode string, apps []string) {
		calls = append(calls, call{mode, slices.Clone(apps)})
		if len(apps) > 0 {
			apps[0] = "callback-mutation"
		}
	})
	svc.UpdateConfig(map[string]any{"port": float64(9090)})
	svc.UpdateConfig(map[string]any{"tunIncludeApps": []any{"chrome"}})
	svc.UpdateConfig(map[string]any{"tunAppMode": "include"})
	svc.UpdateConfig(map[string]any{"tunIncludeApps": []any{"chrome", "bin/curl"}})
	svc.UpdateConfig(map[string]any{"tunIncludeApps": []any{"chrome", "curl"}})
	svc.UpdateConfig(map[string]any{"tunAppMode": "exclude"})
	svc.UpdateConfig(map[string]any{"tunAppMode": "all"})
	want := []call{
		{"exclude", []string{"steam"}},
		{"include", []string{"chrome"}},
		{"include", []string{"chrome", "curl"}},
		{"exclude", []string{"steam"}},
		{"all", nil},
	}
	if len(calls) != len(want) {
		t.Fatalf("下发 %+v，期望 %+v", calls, want)
	}
	for i := range want {
		if calls[i].mode != want[i].mode || !slices.Equal(calls[i].apps, want[i].apps) {
			t.Fatalf("下发 %+v，期望 %+v", calls, want)
		}
	}
	view := PublicConfig(svc.Config())
	if view.TunAppMode != "all" || !slices.Equal(view.TunIncludeApps, []string{"chrome", "curl"}) || !slices.Equal(view.TunExcludeApps, []string{"steam"}) {
		t.Fatalf("对外视图 %q %q %q", view.TunAppMode, view.TunIncludeApps, view.TunExcludeApps)
	}
	if saved, ok := LoadSaved(dir); !ok || !slices.Equal(saved.TunIncludeApps, []string{"chrome", "curl"}) || !slices.Equal(saved.TunExcludeApps, []string{"steam"}) {
		t.Fatalf("未保存: %+v/%v", saved, ok)
	}
}

// TestPublicConfigCarriesMCPSettings 设置页按对外视图显示 MCP 的开关。
func TestPublicConfigCarriesMCPSettings(t *testing.T) {
	view := PublicConfig(AppConfig{MCPEnabled: true, MCPAllowModify: true, MCPAllowNetwork: true, MCPRevealSecrets: true, MCPManageAll: true})
	if !view.MCPEnabled || !view.MCPAllowModify || !view.MCPAllowNetwork || !view.MCPRevealSecrets || !view.MCPManageAll {
		t.Errorf("对外视图丢了 MCP 开关: %+v", view)
	}
	if def := defaultAppConfig(); def.MCPEnabled || def.MCPAllowModify || def.MCPAllowNetwork || def.MCPRevealSecrets || def.MCPManageAll {
		t.Errorf("MCP 默认应全部关闭: %+v", def)
	}
}
