// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

//go:build linux

package sysproxy

import (
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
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

// linuxModeRead 读代理模式，为 none 时既不碰 PAC 地址，也不算本程序设过的代理。
var linuxModeRead = commandStep{args: []string{"get", "org.gnome.system.proxy", "mode"}, stdout: "'none'"}

// linuxBackupReads 是接管前记下原有设置的读取。
func linuxBackupReads() []commandStep {
	return []commandStep{
		linuxModeRead,
		{args: []string{"get", "org.gnome.system.proxy.http", "host"}, stdout: "''"},
		{args: []string{"get", "org.gnome.system.proxy.http", "port"}, stdout: "8080"},
		{args: []string{"get", "org.gnome.system.proxy.https", "host"}, stdout: "''"},
		{args: []string{"get", "org.gnome.system.proxy.https", "port"}, stdout: "0"},
		{args: []string{"get", "org.gnome.system.proxy", "use-same-proxy"}, stdout: "true"},
		{args: []string{"get", "org.gnome.system.proxy", "ignore-hosts"}, stdout: "['localhost', '127.0.0.0/8', '::1']"},
	}
}

// linuxTakeOver 是 Set 写入前的读取：判断是否本程序设过的代理、记下原有设置、看要不要记下在用的 PAC。
func linuxTakeOver() []commandStep {
	return append(append([]commandStep{linuxModeRead}, linuxBackupReads()...), linuxModeRead)
}

func TestSet(t *testing.T) {
	for _, host := range []string{"127.0.0.1", "::1", "proxy's $(name); example"} {
		t.Run(host, func(t *testing.T) {
			mockCommand(t, "gsettings", append(linuxTakeOver(), linuxSetSteps(host, "3128")...))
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
			auto := []commandStep{
				{args: []string{"get", "org.gnome.system.proxy", "mode"}, stdout: "'auto'"},
				{args: []string{"get", "org.gnome.system.proxy", "autoconfig-url"}, stdout: tt.url},
			}
			steps := auto
			if !isOwnPAC(strings.Trim(tt.url, "'")) {
				steps = append(steps, linuxBackupReads()...)
			}
			steps = append(steps, auto...)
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
			mockCommand(t, "gsettings", append(linuxTakeOver(), steps...))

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
	manual := []commandStep{
		{args: []string{"get", "org.gnome.system.proxy", "mode"}, stdout: "'manual'"},
		{args: []string{"get", "org.gnome.system.proxy.http", "host"}, stdout: "'corp'"},
		{args: []string{"get", "org.gnome.system.proxy.http", "port"}, stdout: "3128"},
	}
	ownWithCorp := "'http://127.0.0.1:8080/sniffy.pac?prev=http%3A%2F%2Fwpad.corp%2Fproxy.pac&v=0'"
	for _, tt := range []struct {
		name  string
		reads []commandStep
		want  string
	}{
		{"没有 PAC", slices.Concat([]commandStep{linuxModeRead}, linuxBackupReads(), []commandStep{
			{args: []string{"get", "org.gnome.system.proxy", "autoconfig-url"}, stdout: "''"},
			{args: []string{"get", "org.gnome.system.proxy", "mode"}, stdout: "'none'"},
		}), pac},
		{"用户的 PAC 在用", slices.Concat([]commandStep{
			{args: []string{"get", "org.gnome.system.proxy", "mode"}, stdout: "'auto'"},
			{args: []string{"get", "org.gnome.system.proxy", "autoconfig-url"}, stdout: "'http://wpad.corp/proxy.pac'"},
		}, linuxBackupReads(), []commandStep{
			{args: []string{"get", "org.gnome.system.proxy", "autoconfig-url"}, stdout: "'http://wpad.corp/proxy.pac'"},
			{args: []string{"get", "org.gnome.system.proxy", "mode"}, stdout: "'auto'"},
		}), withCorp},
		{"用户的 PAC 没在用", slices.Concat(manual, linuxBackupReads(), []commandStep{
			{args: []string{"get", "org.gnome.system.proxy", "autoconfig-url"}, stdout: "'http://wpad.corp/proxy.pac'"},
			{args: []string{"get", "org.gnome.system.proxy", "mode"}, stdout: "'manual'"},
		}), pac},
		{"本程序的 PAC 沿用记下的", []commandStep{
			{args: []string{"get", "org.gnome.system.proxy", "mode"}, stdout: "'auto'"},
			{args: []string{"get", "org.gnome.system.proxy", "autoconfig-url"}, stdout: ownWithCorp},
			{args: []string{"get", "org.gnome.system.proxy", "autoconfig-url"}, stdout: ownWithCorp},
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

// gnomeDefaults 是测试里 GNOME 代理设置的初始值，与 gsettings-desktop-schemas 的默认值一致。
var gnomeDefaults = map[string]string{
	"org.gnome.system.proxy mode":           "'none'",
	"org.gnome.system.proxy autoconfig-url": "''",
	"org.gnome.system.proxy use-same-proxy": "true",
	"org.gnome.system.proxy ignore-hosts":   "['localhost', '127.0.0.0/8', '::1']",
	"org.gnome.system.proxy.http host":      "''",
	"org.gnome.system.proxy.http port":      "8080",
	"org.gnome.system.proxy.https host":     "''",
	"org.gnome.system.proxy.https port":     "0",
}

// statefulGsettings 是记住写入值的 gsettings 替身：set 的值像 gsettings 一样按 GVariant 文本解析，解析不了的
// 当作字符串加上引号。PATH 只含替身目录，脚本只用 shell 内建命令。
func statefulGsettings(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	state := filepath.Join(dir, "state")
	require.NoError(t, os.Mkdir(state, 0o700))
	for key, value := range gnomeDefaults {
		require.NoError(t, os.WriteFile(filepath.Join(state, key), []byte(value), 0o600))
	}
	script := `#!/bin/sh
f="` + state + `/$2 $3"
case "$1" in
get) [ -f "$f" ] || exit 1; IFS= read -r v < "$f"; printf '%s\n' "$v" ;;
set) v="$4"
  case "$v" in
  \'*|\"*|\[*|true|false) ;;
  ''|*[!0-9]*) v="'$v'" ;;
  esac
  printf '%s' "$v" > "$f" ;;
*) exit 2 ;;
esac
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "gsettings"), []byte(script), 0o700))
	t.Setenv("PATH", dir)
}

// realGsettings 让测试用本机的 gsettings，设置写进临时目录里的 keyfile，不碰当前桌面。
func realGsettings(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("gsettings"); err != nil {
		t.Skip("本机没有 gsettings")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("GSETTINGS_BACKEND", "keyfile")
	if _, err := getRaw("org.gnome.system.proxy", "mode"); err != nil {
		t.Skipf("本机没有 GNOME 代理设置的 schema: %v", err)
	}
	for key, value := range gnomeDefaults {
		schema, name, _ := strings.Cut(key, " ")
		require.NoError(t, run("set", schema, name, value))
	}
}

// 关闭系统代理时还原用户原有的设置：接管期间换端口、在固定代理与 PAC 间切换、程序崩溃后由下次运行撤销，都还原
// 接管前的那份；用户在接管期间自己改过的不动。
func TestClearRestoresManualProxy(t *testing.T) {
	const corpPAC = "http://wpad.corp/proxy.pac"
	manual := map[string]string{
		"org.gnome.system.proxy mode":         "'manual'",
		"org.gnome.system.proxy.http host":    "'corp-proxy.example'",
		"org.gnome.system.proxy.http port":    "3128",
		"org.gnome.system.proxy.https host":   "'corp-proxy.example'",
		"org.gnome.system.proxy.https port":   "3129",
		"org.gnome.system.proxy ignore-hosts": "['localhost', '*.corp.example', '10.0.0.0/8']",
	}
	for _, tt := range []struct {
		name    string
		initial map[string]string
		steps   []string
		// changed 是用户在接管期间自己改的设置。改过之后的整份设置在撤销后原样保留。
		changed map[string]string
	}{
		{name: "固定代理", initial: manual, steps: []string{"set 8080", "clear"}},
		{name: "原来直连，改过排除列表", initial: map[string]string{
			"org.gnome.system.proxy use-same-proxy": "false",
			"org.gnome.system.proxy ignore-hosts":   "['localhost', 'printer.lan']",
		}, steps: []string{"set 8080", "clear"}},
		{name: "原来用着 PAC", initial: map[string]string{
			"org.gnome.system.proxy mode":           "'auto'",
			"org.gnome.system.proxy autoconfig-url": "'" + corpPAC + "'",
		}, steps: []string{"set 8080", "clear"}},
		{name: "原来自动检测", initial: map[string]string{"org.gnome.system.proxy mode": "'auto'"}, steps: []string{"pac", "clear"}},
		{name: "固定代理改用 PAC", initial: manual, steps: []string{"pac", "clear"}},
		{name: "接管期间换端口、切换 PAC", initial: manual, steps: []string{"set 8080", "set 8081", "pac", "set 8082", "clear"}},
		{name: "崩溃后下次运行撤销", initial: manual, steps: []string{"set 8080", "restart", "clear"}},
		{name: "接管期间用户自己改了", initial: manual, steps: []string{"set 8080", "user", "clear"}, changed: map[string]string{
			"org.gnome.system.proxy.http host": "'other-proxy.example'",
			"org.gnome.system.proxy.http port": "8888",
		}},
		{name: "用户改过之后再次接管", initial: manual, steps: []string{"set 8080", "user", "set 8080", "clear"}, changed: map[string]string{
			"org.gnome.system.proxy.http host": "'other-proxy.example'",
			"org.gnome.system.proxy.http port": "8888",
		}},
	} {
		for _, backend := range []struct {
			name string
			use  func(*testing.T)
		}{{"替身", statefulGsettings}, {"真实 gsettings", realGsettings}} {
			t.Run(tt.name+"/"+backend.name, func(t *testing.T) {
				backupPath := isolateBackup(t)
				backend.use(t)
				want := maps.Clone(gnomeDefaults)
				for key, value := range tt.initial {
					schema, name, _ := strings.Cut(key, " ")
					require.NoError(t, run("set", schema, name, value))
					want[key] = value
				}
				for _, step := range tt.steps {
					switch step {
					case "set 8080", "set 8081", "set 8082":
						port, _ := strconv.Atoi(strings.TrimPrefix(step, "set "))
						require.NoError(t, Set("127.0.0.1", port))
						assert.True(t, PointsTo("127.0.0.1", port), step)
					case "pac":
						require.NoError(t, SetPAC(PACURL("127.0.0.1", 8080, "v1")))
						assert.True(t, PointsTo("127.0.0.1", 8080), step)
					case "restart":
						assert.FileExists(t, backupPath, "崩溃后备份应仍在配置区")
					case "user":
						for key, value := range tt.changed {
							schema, name, _ := strings.Cut(key, " ")
							require.NoError(t, run("set", schema, name, value))
						}
						for key := range want {
							schema, name, _ := strings.Cut(key, " ")
							var err error
							want[key], err = getRaw(schema, name)
							require.NoError(t, err)
						}
					case "clear":
						require.NoError(t, Clear())
					}
				}
				for key, value := range want {
					schema, name, _ := strings.Cut(key, " ")
					got, err := getRaw(schema, name)
					require.NoError(t, err)
					assert.Equal(t, value, got, key)
				}
				assert.NoFileExists(t, backupPath)
			})
		}
	}
}
