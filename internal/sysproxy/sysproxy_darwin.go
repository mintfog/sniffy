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
	"strconv"
	"strings"
)

// bypassDomains 是设置代理时排除的本地域/网段(直连,不走代理)。
var bypassDomains = []string{"localhost", "127.0.0.1", "::1", "*.local", "169.254/16"}

// Set 把所有启用的网络服务的 Web/安全 Web 代理指向 host:port,并接管在用的 PAC(见 takeOverPAC)。
func Set(host string, port int) error {
	svcs, err := activeServices()
	if err != nil {
		return err
	}
	p := strconv.Itoa(port)
	var errs []error
	for _, svc := range svcs {
		// setwebproxy/setsecurewebproxy 在写入地址的同时会把对应代理状态置为 on。
		errs = append(errs,
			run("-setwebproxy", svc, host, p),
			run("-setsecurewebproxy", svc, host, p),
			run(append([]string{"-setproxybypassdomains", svc}, bypassDomains...)...),
		)
	}
	return errors.Join(append(errs, takeOverPAC(svcs, host, port))...)
}

// SetPAC 让所有启用的网络服务改用 pacURL 处的 PAC 脚本,并关掉 Web/安全 Web 代理。各服务上用户原有且
// 启用着的 PAC 记进写入的地址,撤销时还原。
func SetPAC(pacURL string) error {
	svcs, err := activeServices()
	if err != nil {
		return err
	}
	var errs []error
	for _, svc := range svcs {
		var current string
		if url, enabled, ok := autoProxyURL(svc); ok && (enabled || isOwnPAC(url)) {
			current = url
		}
		// setautoproxyurl 在写入地址的同时会把自动代理状态置为 on。
		errs = append(errs,
			run("-setautoproxyurl", svc, withUserPAC(pacURL, current)),
			run("-setwebproxystate", svc, "off"),
			run("-setsecurewebproxystate", svc, "off"),
		)
	}
	return errors.Join(errs...)
}

// Clear 关闭所有网络服务的 Web/安全 Web 代理,并撤销本程序设过的 PAC。
func Clear() error {
	svcs, err := activeServices()
	if err != nil {
		return err
	}
	var errs []error
	for _, svc := range svcs {
		errs = append(errs,
			run("-setwebproxystate", svc, "off"),
			run("-setsecurewebproxystate", svc, "off"),
		)
	}
	return errors.Join(append(errs, restoreUserPAC(svcs))...)
}

// takeOverPAC 让固定代理在服务用着 PAC 时也生效:启用的自动代理优先于 Web 代理。服务上启用着用户的 PAC,或本程序
// 记着用户 PAC 的地址时,换成本程序 host:port 上的 PAC 并记下用户原有的,撤销时还原;走固定代理时当前方案不带
// 主机白名单,按它答复的 PAC 让所有主机经代理。只剩本程序没记着用户 PAC 的地址时停用自动代理。读不到的服务跳过。
func takeOverPAC(svcs []string, host string, port int) error {
	var errs []error
	for _, svc := range svcs {
		current, enabled, ok := autoProxyURL(svc)
		if !ok || !enabled {
			continue
		}
		if isOwnPAC(current) && userPAC(current) == "" {
			errs = append(errs, run("-setautoproxystate", svc, "off"))
		} else {
			errs = append(errs, run("-setautoproxyurl", svc, withUserPAC(PACURL(host, port, ""), current)))
		}
	}
	return errors.Join(errs...)
}

// restoreUserPAC 撤销各服务上本程序设过的 PAC:还原它记下的用户原有 PAC,没有时停用自动代理。用户自己的
// PAC 不动,读不到的服务跳过。
func restoreUserPAC(svcs []string) error {
	var errs []error
	for _, svc := range svcs {
		pacURL, enabled, ok := autoProxyURL(svc)
		if !ok || !enabled || !isOwnPAC(pacURL) {
			continue
		}
		if user := userPAC(pacURL); user != "" {
			errs = append(errs, run("-setautoproxyurl", svc, user))
		} else {
			errs = append(errs, run("-setautoproxystate", svc, "off"))
		}
	}
	return errors.Join(errs...)
}

// autoProxyURL 读一个网络服务的自动代理设置,读不到时 ok 为 false。
func autoProxyURL(svc string) (pacURL string, enabled, ok bool) {
	out, err := exec.Command("networksetup", "-getautoproxyurl", svc).Output()
	if err != nil {
		return "", false, false
	}
	pacURL, enabled = parseGetAutoProxyURL(string(out))
	return pacURL, enabled, true
}

// PointsTo 报告是否有任一启用的网络服务的 Web 代理当前指向 host:port,或用的是 host:port 上本程序的 PAC。
func PointsTo(host string, port int) bool {
	svcs, err := activeServices()
	if err != nil {
		return false
	}
	want := strconv.Itoa(port)
	for _, svc := range svcs {
		out, err := exec.Command("networksetup", "-getwebproxy", svc).Output()
		if err != nil {
			continue
		}
		if enabled, server, p := parseGetWebProxy(string(out)); enabled && server == host && p == want {
			return true
		}
	}
	for _, svc := range svcs {
		if pacURL, enabled, ok := autoProxyURL(svc); ok && enabled && pacPointsTo(pacURL, host, port) {
			return true
		}
	}
	return false
}

// activeServices 返回当前启用的网络服务名(如 Wi-Fi、Ethernet)。
func activeServices() ([]string, error) {
	out, err := exec.Command("networksetup", "-listallnetworkservices").Output()
	if err != nil {
		return nil, fmt.Errorf("列举网络服务失败: %w", err)
	}
	svcs := parseNetworkServices(string(out))
	if len(svcs) == 0 {
		return nil, errors.New("未找到可用网络服务")
	}
	return svcs, nil
}

func run(args ...string) error {
	if out, err := exec.Command("networksetup", args...).CombinedOutput(); err != nil {
		return fmt.Errorf("networksetup %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}
