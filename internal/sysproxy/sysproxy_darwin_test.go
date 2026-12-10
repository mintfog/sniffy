// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

//go:build darwin

package sysproxy

import (
	"cmp"
	"errors"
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

func darwinListStep() commandStep {
	return commandStep{
		args: []string{"-listallnetworkservices"},
		stdout: "An asterisk (*) denotes that a network service is disabled.\n" +
			"Wi-Fi\n*Bluetooth PAN\n办公网络's $(name); USB\n",
	}
}

func darwinWriteSteps(clear bool) []commandStep {
	steps := []commandStep{darwinListStep()}
	for _, svc := range []string{"Wi-Fi", "办公网络's $(name); USB"} {
		if clear {
			steps = append(steps,
				commandStep{args: []string{"-setwebproxystate", svc, "off"}},
				commandStep{args: []string{"-setsecurewebproxystate", svc, "off"}},
			)
		} else {
			steps = append(steps,
				commandStep{args: []string{"-setwebproxy", svc, "::1", "3128"}},
				commandStep{args: []string{"-setsecurewebproxy", svc, "::1", "3128"}},
				commandStep{args: []string{"-setproxybypassdomains", svc, "localhost", "127.0.0.1", "::1", "*.local", "169.254/16"}},
			)
		}
	}
	return steps
}

var darwinServices = []string{"Wi-Fi", "办公网络's $(name); USB"}

// darwinTakeOverReads 是 Set、SetPAC 写入前对一个服务的读取：先看是否本程序设的(pac 是 -getautoproxyurl 的
// 输出)，不是的话记下它原有的设置。
func darwinTakeOverReads(svc, pac string, record bool) []commandStep {
	steps := []commandStep{
		{args: []string{"-getwebproxy", svc}, stdout: "Enabled: No\nServer: \nPort: 0\n"},
		{args: []string{"-getautoproxyurl", svc}, stdout: pac},
	}
	if record {
		steps = append(steps,
			commandStep{args: []string{"-getwebproxy", svc}, stdout: "Enabled: No\nServer: \nPort: 0\n"},
			commandStep{args: []string{"-getsecurewebproxy", svc}, stdout: "Enabled: No\nServer: \nPort: 0\n"},
			commandStep{args: []string{"-getproxybypassdomains", svc}, stdout: "There aren't any bypass domains set on " + svc + ".\n"},
		)
	}
	return steps
}

// darwinNoPAC 是没有启用自动代理的服务的 -getautoproxyurl 输出。
const darwinNoPAC = "URL: (null)\nEnabled: No\n"

// withTakeOver 在 Set 的写入步骤前插入写入前的读取(列举网络服务之后)。
func withTakeOver(steps []commandStep) []commandStep {
	return slices.Concat(steps[:1],
		darwinTakeOverReads(darwinServices[0], darwinNoPAC, true),
		darwinTakeOverReads(darwinServices[1], darwinNoPAC, true),
		steps[1:])
}

// darwinPACReads 是 Set、Clear 末尾逐个服务读自动代理设置的步骤；读到的不是本程序的 PAC，不再停用。
func darwinPACReads() []commandStep {
	var steps []commandStep
	for _, svc := range darwinServices {
		steps = append(steps, commandStep{args: []string{"-getautoproxyurl", svc}, stdout: "URL: (null)\nEnabled: No\n"})
	}
	return steps
}

func TestProxyWrites(t *testing.T) {
	for _, clear := range []bool{false, true} {
		t.Run(fmt.Sprintf("清除=%v", clear), func(t *testing.T) {
			invoke := func() error {
				if clear {
					return Clear()
				}
				return Set("::1", 3128)
			}
			reads := func(steps []commandStep) []commandStep {
				if clear {
					return steps
				}
				return withTakeOver(steps)
			}
			t.Run("全部成功", func(t *testing.T) {
				mockCommand(t, "networksetup", append(reads(darwinWriteSteps(clear)), darwinPACReads()...))
				require.NoError(t, invoke())
			})
			for i := 1; i < len(darwinWriteSteps(clear)); i++ {
				t.Run(fmt.Sprintf("步骤%d失败后继续", i), func(t *testing.T) {
					steps := darwinWriteSteps(clear)
					steps[i].exitCode = 5
					steps[i].stdout = "写入详情"
					steps[i].stderr = "权限不足"
					mockCommand(t, "networksetup", append(reads(steps), darwinPACReads()...))
					err := invoke()
					var exitErr *exec.ExitError
					require.ErrorAs(t, err, &exitErr)
					assert.Equal(t, 5, exitErr.ExitCode())
					assert.Contains(t, err.Error(), strings.Join(steps[i].args, " "))
					assert.Contains(t, err.Error(), "写入详情")
					assert.Contains(t, err.Error(), "权限不足")
				})
			}
			t.Run("聚合多个错误", func(t *testing.T) {
				steps := darwinWriteSteps(clear)
				for i := 1; i < len(steps); i++ {
					steps[i].exitCode = i
					steps[i].stderr = fmt.Sprintf("失败%d", i)
				}
				mockCommand(t, "networksetup", append(reads(steps), darwinPACReads()...))
				err := invoke()
				require.Error(t, err)
				joined, ok := err.(interface{ Unwrap() []error })
				require.True(t, ok, "聚合错误应保留每个子错误")
				require.Len(t, joined.Unwrap(), len(steps)-1)
				for i, child := range joined.Unwrap() {
					var exitErr *exec.ExitError
					require.ErrorAs(t, child, &exitErr)
					assert.Equal(t, i+1, exitErr.ExitCode())
					assert.Contains(t, child.Error(), fmt.Sprintf("失败%d", i+1))
				}
			})
		})
	}
}

// Set、Clear 只停用本程序设过的 PAC；SetPAC 写入地址并关掉 Web/安全 Web 代理。
func TestDarwinPAC(t *testing.T) {
	const corp = "http://wpad.corp/proxy.pac"
	own := PACURL("127.0.0.1", 8080, "v1")
	ownWithCorp := withUserPAC(own, corp)

	t.Run("Clear 撤销本程序的 PAC，记着用户的就还原", func(t *testing.T) {
		reads := []commandStep{
			{args: []string{"-getautoproxyurl", darwinServices[0]}, stdout: "URL: " + own + "\nEnabled: Yes\n"},
			{args: []string{"-setautoproxystate", darwinServices[0], "off"}},
			{args: []string{"-getautoproxyurl", darwinServices[1]}, stdout: "URL: " + ownWithCorp + "\nEnabled: Yes\n"},
			{args: []string{"-setautoproxyurl", darwinServices[1], corp}},
		}
		mockCommand(t, "networksetup", append(darwinWriteSteps(true), reads...))
		require.NoError(t, Clear())
	})
	t.Run("Clear 不动用户的 PAC", func(t *testing.T) {
		var reads []commandStep
		for _, svc := range darwinServices {
			reads = append(reads, commandStep{args: []string{"-getautoproxyurl", svc}, stdout: "URL: " + corp + "\nEnabled: Yes\n"})
		}
		mockCommand(t, "networksetup", append(darwinWriteSteps(true), reads...))
		require.NoError(t, Clear())
	})

	t.Run("Set 接管在用的 PAC，只剩本程序的就停用", func(t *testing.T) {
		corpOn, ownOn := "URL: "+corp+"\nEnabled: Yes\n", "URL: "+own+"\nEnabled: Yes\n"
		reads := []commandStep{
			{args: []string{"-getautoproxyurl", darwinServices[0]}, stdout: corpOn},
			{args: []string{"-setautoproxyurl", darwinServices[0], withUserPAC(PACURL("::1", 3128, ""), corp)}},
			{args: []string{"-getautoproxyurl", darwinServices[1]}, stdout: ownOn},
			{args: []string{"-setautoproxystate", darwinServices[1], "off"}},
		}
		// 用着本程序 PAC 的服务已是本程序设的，没有备份可沿用，不记。
		writes := darwinWriteSteps(false)
		steps := slices.Concat(writes[:1],
			darwinTakeOverReads(darwinServices[0], corpOn, true),
			darwinTakeOverReads(darwinServices[1], ownOn, false),
			writes[1:], reads)
		mockCommand(t, "networksetup", steps)
		require.NoError(t, Set("::1", 3128))
	})
	t.Run("SetPAC 记下在用的用户 PAC", func(t *testing.T) {
		current := map[string]string{
			darwinServices[0]: "URL: " + corp + "\nEnabled: Yes\n",
			darwinServices[1]: "URL: " + corp + "\nEnabled: No\n",
		}
		want := map[string]string{darwinServices[0]: ownWithCorp, darwinServices[1]: own}
		steps := slices.Concat([]commandStep{darwinListStep()},
			darwinTakeOverReads(darwinServices[0], current[darwinServices[0]], true),
			darwinTakeOverReads(darwinServices[1], current[darwinServices[1]], true))
		for _, svc := range darwinServices {
			steps = append(steps,
				commandStep{args: []string{"-getautoproxyurl", svc}, stdout: current[svc]},
				commandStep{args: []string{"-setautoproxyurl", svc, want[svc]}},
				commandStep{args: []string{"-setwebproxystate", svc, "off"}},
				commandStep{args: []string{"-setsecurewebproxystate", svc, "off"}},
			)
		}
		mockCommand(t, "networksetup", steps)
		require.NoError(t, SetPAC(own))
	})
	t.Run("PointsTo 认本程序的 PAC", func(t *testing.T) {
		mockCommand(t, "networksetup", []commandStep{
			darwinListStep(),
			{args: []string{"-getwebproxy", darwinServices[0]}, stdout: "Enabled: No\n"},
			{args: []string{"-getwebproxy", darwinServices[1]}, stdout: "Enabled: No\n"},
			{args: []string{"-getautoproxyurl", darwinServices[0]}, stdout: "URL: " + own + "\nEnabled: Yes\n"},
		})
		assert.True(t, PointsTo("127.0.0.1", 8080))
	})
}

func TestUnavailableServices(t *testing.T) {
	for _, tt := range []struct {
		name, output string
		exitCode     int
	}{
		{"列举失败", "说明\nWi-Fi\n", 4},
		{"空输出", "", 0},
		{"仅表头", "说明\n", 0},
		{"全部禁用", "说明\n*Wi-Fi\n*Ethernet\n", 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			for _, op := range []string{"Set", "Clear", "PointsTo"} {
				t.Run(op, func(t *testing.T) {
					mockCommand(t, "networksetup", []commandStep{
						{
							args:     []string{"-listallnetworkservices"},
							stdout:   tt.output,
							exitCode: tt.exitCode,
						},
					})
					if op == "PointsTo" {
						assert.False(t, PointsTo("localhost", 8080))
						return
					}

					var err error
					if op == "Set" {
						err = Set("localhost", 8080)
					} else {
						err = Clear()
					}
					require.Error(t, err)
					if tt.exitCode != 0 {
						var exitErr *exec.ExitError
						require.ErrorAs(t, err, &exitErr)
						assert.Equal(t, tt.exitCode, exitErr.ExitCode())
						assert.Contains(t, err.Error(), "列举网络服务失败")
					} else {
						assert.EqualError(t, err, "未找到可用网络服务")
					}
				})
			}
		})
	}
}

func TestMissingNetworksetup(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	assert.True(t, errors.Is(Set("localhost", 8080), exec.ErrNotFound))
	assert.True(t, errors.Is(Clear(), exec.ErrNotFound))
	assert.True(t, errors.Is(SetPAC("http://127.0.0.1:8080/sniffy.pac"), exec.ErrNotFound))
	assert.False(t, PointsTo("localhost", 8080))
}

func TestPointsTo(t *testing.T) {
	const match = "Enabled: Yes\nServer: ::1\nPort: 3128\n"
	for _, tt := range []struct {
		name, first, second string
		firstExit           int
		reads               int
		want                bool
	}{
		{"首个服务匹配即停止", match, "", 0, 1, true},
		{"后续服务匹配", "Enabled: No\nServer: ::1\nPort: 3128", match, 0, 2, true},
		{"读取失败后继续", match, match, 2, 2, true},
		{"已禁用", "Enabled: No\nServer: ::1\nPort: 3128", "", 0, 2, false},
		{"主机不匹配", "Enabled: Yes\nServer: other\nPort: 3128", "", 0, 2, false},
		{"端口不匹配", "Enabled: Yes\nServer: ::1\nPort: 8080", "", 0, 2, false},
		{"畸形输出", "garbage", "Port: 3128", 0, 2, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			steps := []commandStep{
				darwinListStep(),
				{args: []string{"-getwebproxy", "Wi-Fi"}, stdout: tt.first, exitCode: tt.firstExit},
				{args: []string{"-getwebproxy", "办公网络's $(name); USB"}, stdout: tt.second},
			}[:tt.reads+1]
			if !tt.want {
				steps = append(steps, darwinPACReads()...)
			}
			mockCommand(t, "networksetup", steps)
			assert.Equal(t, tt.want, PointsTo("::1", 3128))
		})
	}
}

// darwinService 是 statefulNetworksetup 里一个网络服务的代理设置。
type darwinService struct {
	web, secure macProxy
	bypass      []string
	pac         string
	pacOn       bool
}

// statefulNetworksetup 是记住写入值的 networksetup 替身，按 networksetup 的输出格式答复读取。PATH 只含替身
// 目录，脚本只用 shell 内建命令；返回读取某个服务当前设置的函数。
func statefulNetworksetup(t *testing.T, initial map[string]darwinService) func(svc string) darwinService {
	t.Helper()
	dir := t.TempDir()
	state := filepath.Join(dir, "state")
	require.NoError(t, os.Mkdir(state, 0o700))
	put := func(svc, key, value string) {
		require.NoError(t, os.WriteFile(filepath.Join(state, svc+"."+key), []byte(value+"\n"), 0o600))
	}
	onOff := map[bool]string{true: "Yes", false: "No"}
	for _, svc := range darwinServices {
		s := initial[svc]
		for kind, p := range map[string]macProxy{"web": s.web, "sec": s.secure} {
			put(svc, kind+".on", onOff[p.Enabled])
			put(svc, kind+".server", p.Server)
			put(svc, kind+".port", cmp.Or(p.Port, "0"))
		}
		put(svc, "bypass", strings.Join(s.bypass, "\n"))
		put(svc, "pac", s.pac)
		put(svc, "pac.on", onOff[s.pacOn])
	}
	script := `#!/bin/sh
d="` + state + `"
get() { v=; [ -f "$d/$1" ] && IFS= read -r v < "$d/$1"; printf '%s' "$v"; }
put() { printf '%s\n' "$2" > "$d/$1"; }
svc=$2
case "$1" in
-listallnetworkservices) printf '%s\n' 'An asterisk (*) denotes that a network service is disabled.' 'Wi-Fi' '*Bluetooth PAN' "办公网络's \$(name); USB" ;;
-getwebproxy|-getsecurewebproxy) k=web; [ "$1" = -getsecurewebproxy ] && k=sec
  printf 'Enabled: %s\nServer: %s\nPort: %s\nAuthenticated Proxy Enabled: 0\n' "$(get "$svc.$k.on")" "$(get "$svc.$k.server")" "$(get "$svc.$k.port")" ;;
-setwebproxy|-setsecurewebproxy) k=web; [ "$1" = -setsecurewebproxy ] && k=sec
  put "$svc.$k.server" "$3"; put "$svc.$k.port" "$4"; put "$svc.$k.on" Yes ;;
-setwebproxystate|-setsecurewebproxystate) k=web; [ "$1" = -setsecurewebproxystate ] && k=sec
  if [ "$3" = on ]; then put "$svc.$k.on" Yes; else put "$svc.$k.on" No; fi ;;
-getproxybypassdomains) n=0
  while IFS= read -r l; do [ -n "$l" ] && { printf '%s\n' "$l"; n=1; }; done < "$d/$svc.bypass"
  [ "$n" = 1 ] || printf "There aren't any bypass domains set on %s.\n" "$svc" ;;
-setproxybypassdomains) f="$d/$svc.bypass"; shift 2; : > "$f"
  [ "$1" = Empty ] || for x; do printf '%s\n' "$x" >> "$f"; done ;;
-getautoproxyurl) u=$(get "$svc.pac"); printf 'URL: %s\nEnabled: %s\n' "${u:-(null)}" "$(get "$svc.pac.on")" ;;
-setautoproxyurl) put "$svc.pac" "$3"; put "$svc.pac.on" Yes ;;
-setautoproxystate) if [ "$3" = on ]; then put "$svc.pac.on" Yes; else put "$svc.pac.on" No; fi ;;
*) exit 2 ;;
esac
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "networksetup"), []byte(script), 0o700))
	t.Setenv("PATH", dir)
	return func(svc string) darwinService {
		web, ok := webProxy(svc, "-getwebproxy")
		require.True(t, ok)
		secure, ok := webProxy(svc, "-getsecurewebproxy")
		require.True(t, ok)
		out, err := exec.Command("networksetup", "-getproxybypassdomains", svc).Output()
		require.NoError(t, err)
		pac, pacOn, ok := autoProxyURL(svc)
		require.True(t, ok)
		if pac == "(null)" {
			pac = ""
		}
		return darwinService{web: web, secure: secure, bypass: parseBypassDomains(string(out)), pac: pac, pacOn: pacOn}
	}
}

// 关闭系统代理时还原各网络服务原有的设置，场景同 Linux 的 TestClearRestoresManualProxy；用户只改了其中一个服务
// 时，其余服务照样还原。原来没有地址的代理、停用的自动代理只关掉，留下的地址不比较。
func TestClearRestoresManualProxy(t *testing.T) {
	const corpPAC = "http://wpad.corp/proxy.pac"
	corp := darwinService{
		web:    macProxy{Enabled: true, Server: "corp-proxy.example", Port: "3128"},
		secure: macProxy{Enabled: true, Server: "corp-proxy.example", Port: "3129"},
		bypass: []string{"*.corp.example", "10.0.0.0/8"},
	}
	manual := map[string]darwinService{darwinServices[0]: corp}
	for _, tt := range []struct {
		name    string
		initial map[string]darwinService
		steps   []string
	}{
		{"固定代理", manual, []string{"set 8080", "clear"}},
		{"原来停用着固定代理", map[string]darwinService{darwinServices[0]: {
			web:    macProxy{Server: "old-proxy.example", Port: "3128"},
			bypass: []string{"printer.local"},
		}}, []string{"set 8080", "clear"}},
		{"原来用着 PAC", map[string]darwinService{
			darwinServices[0]: {pac: corpPAC, pacOn: true},
			darwinServices[1]: corp,
		}, []string{"set 8080", "clear"}},
		{"固定代理改用 PAC", manual, []string{"pac", "clear"}},
		{"接管期间换端口、切换 PAC", manual, []string{"set 8080", "set 8081", "pac", "set 8082", "clear"}},
		{"崩溃后下次运行撤销", manual, []string{"set 8080", "restart", "clear"}},
		{"接管期间用户自己改了", manual, []string{"set 8080", "user", "clear"}},
		{"用户改过之后再次接管", manual, []string{"set 8080", "user", "set 8080", "clear"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			backupPath := isolateBackup(t)
			read := statefulNetworksetup(t, tt.initial)
			want := maps.Clone(tt.initial)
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
					require.NoError(t, run("-setwebproxy", darwinServices[0], "other-proxy.example", "8888"))
					want[darwinServices[0]] = read(darwinServices[0])
				case "clear":
					require.NoError(t, Clear())
				}
			}
			for _, svc := range darwinServices {
				got, w := read(svc), want[svc]
				if !w.pacOn {
					got.pac, w.pac = "", ""
				}
				for _, p := range []struct{ got, want *macProxy }{{&got.web, &w.web}, {&got.secure, &w.secure}} {
					if p.want.Server == "" {
						*p.got, *p.want = macProxy{Enabled: p.got.Enabled}, macProxy{Enabled: p.want.Enabled}
					}
				}
				assert.Equal(t, w, got, svc)
			}
			assert.NoFileExists(t, backupPath)
		})
	}
}
