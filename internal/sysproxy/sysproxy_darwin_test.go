// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

//go:build darwin

package sysproxy

import (
	"errors"
	"fmt"
	"os/exec"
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
			t.Run("全部成功", func(t *testing.T) {
				mockCommand(t, "networksetup", append(darwinWriteSteps(clear), darwinPACReads()...))
				require.NoError(t, invoke())
			})
			for i := 1; i < len(darwinWriteSteps(clear)); i++ {
				t.Run(fmt.Sprintf("步骤%d失败后继续", i), func(t *testing.T) {
					steps := darwinWriteSteps(clear)
					steps[i].exitCode = 5
					steps[i].stdout = "写入详情"
					steps[i].stderr = "权限不足"
					mockCommand(t, "networksetup", append(steps, darwinPACReads()...))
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
				mockCommand(t, "networksetup", append(steps, darwinPACReads()...))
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
		reads := []commandStep{
			{args: []string{"-getautoproxyurl", darwinServices[0]}, stdout: "URL: " + corp + "\nEnabled: Yes\n"},
			{args: []string{"-setautoproxyurl", darwinServices[0], withUserPAC(PACURL("::1", 3128, ""), corp)}},
			{args: []string{"-getautoproxyurl", darwinServices[1]}, stdout: "URL: " + own + "\nEnabled: Yes\n"},
			{args: []string{"-setautoproxystate", darwinServices[1], "off"}},
		}
		mockCommand(t, "networksetup", append(darwinWriteSteps(false), reads...))
		require.NoError(t, Set("::1", 3128))
	})
	t.Run("SetPAC 记下在用的用户 PAC", func(t *testing.T) {
		current := map[string]string{
			darwinServices[0]: "URL: " + corp + "\nEnabled: Yes\n",
			darwinServices[1]: "URL: " + corp + "\nEnabled: No\n",
		}
		want := map[string]string{darwinServices[0]: ownWithCorp, darwinServices[1]: own}
		steps := []commandStep{darwinListStep()}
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
