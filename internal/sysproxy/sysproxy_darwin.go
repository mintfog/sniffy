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

// macProxy 是一个网络服务的 Web 或安全 Web 代理。
type macProxy struct {
	Enabled bool   `json:"enabled"`
	Server  string `json:"server"`
	Port    string `json:"port"`
}

// macSaved 是接管前一个网络服务的固定代理设置。
type macSaved struct {
	Web    macProxy `json:"web"`
	Secure macProxy `json:"secure"`
	Bypass []string `json:"bypass"`
}

// Set 把所有启用的网络服务的 Web/安全 Web 代理指向 host:port,并接管在用的 PAC(见 takeOverPAC)。原有的
// 固定代理设置先记下来,撤销时还原(见 keepMacManual)。
func Set(host string, port int) error {
	svcs, err := activeServices()
	if err != nil {
		return err
	}
	p := strconv.Itoa(port)
	if err := keepMacManual(svcs, host+":"+p); err != nil {
		return err
	}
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

// SetPAC 让所有启用的网络服务改用 pacURL 处的 PAC 脚本,并关掉 Web/安全 Web 代理。原有的固定代理设置先
// 记下来,各服务上用户原有且启用着的 PAC 记进写入的地址,撤销时还原。
func SetPAC(pacURL string) error {
	svcs, err := activeServices()
	if err != nil {
		return err
	}
	if err := keepMacManual(svcs, ""); err != nil {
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

// Clear 写回各网络服务接管前的固定代理设置,用户在接管期间自己改过的服务不动,没有备份的服务关闭 Web/安全 Web
// 代理;再撤销本程序设过的 PAC。
func Clear() error {
	svcs, err := activeServices()
	if err != nil {
		return err
	}
	b, _ := loadBackup[map[string]macSaved](systemBackup)
	var errs []error
	for _, svc := range svcs {
		saved, ok := b.Saved[svc]
		switch {
		case !ok:
			errs = append(errs,
				run("-setwebproxystate", svc, "off"),
				run("-setsecurewebproxystate", svc, "off"),
			)
		case macOwner(svc)(b.Proxy):
			errs = append(errs, restoreMacService(svc, saved))
		}
	}
	if err := errors.Join(append(errs, restoreUserPAC(svcs))...); err != nil {
		return err
	}
	return systemBackup.drop()
}

// macOwner 读一个服务的当前设置,返回据此判断它是否是本程序设的 owner。
func macOwner(svc string) owner {
	web, webOK := webProxy(svc, "-getwebproxy")
	pacURL, pacOn, pacOK := autoProxyURL(svc)
	return func(target string) bool {
		return (pacOK && pacOn && isOwnPAC(pacURL)) ||
			(target != "" && webOK && web.Enabled && web.Server+":"+web.Port == target)
	}
}

// keepMacManual 在写入前逐个服务记下原有的固定代理设置,规则同 keepBackup,只是按服务判断:仍是本程序设的服务
// 沿用记下的那份,其余重新读取。
func keepMacManual(svcs []string, target string) error {
	b, _ := loadBackup[map[string]macSaved](systemBackup)
	saved := make(map[string]macSaved, len(svcs))
	for _, svc := range svcs {
		owns := macOwner(svc)
		if !owns(b.Proxy) && !owns(target) {
			if s, ok := readMacService(svc); ok {
				saved[svc] = s
			}
		} else if prev, ok := b.Saved[svc]; ok {
			saved[svc] = prev
		}
	}
	return systemBackup.save(backup[map[string]macSaved]{Proxy: target, Saved: saved})
}

// readMacService 读一个服务的固定代理设置,读不全时 ok 为 false,撤销时按没有备份处理。
func readMacService(svc string) (macSaved, bool) {
	web, okWeb := webProxy(svc, "-getwebproxy")
	secure, okSecure := webProxy(svc, "-getsecurewebproxy")
	out, err := exec.Command("networksetup", "-getproxybypassdomains", svc).Output()
	if !okWeb || !okSecure || err != nil {
		return macSaved{}, false
	}
	return macSaved{Web: web, Secure: secure, Bypass: parseBypassDomains(string(out))}, true
}

func restoreMacService(svc string, saved macSaved) error {
	bypass := saved.Bypass
	if len(bypass) == 0 {
		bypass = []string{"Empty"} // networksetup 用 Empty 清空排除列表
	}
	return errors.Join(
		restoreMacProxy(svc, "-setwebproxy", "-setwebproxystate", saved.Web),
		restoreMacProxy(svc, "-setsecurewebproxy", "-setsecurewebproxystate", saved.Secure),
		run(append([]string{"-setproxybypassdomains", svc}, bypass...)...),
	)
}

// restoreMacProxy 写回一项代理的地址与开关。写地址的同时会打开代理,原来关着或没有地址的再关掉。
func restoreMacProxy(svc, setCmd, stateCmd string, p macProxy) error {
	if p.Server != "" {
		if err := run(setCmd, svc, p.Server, p.Port); err != nil {
			return err
		}
	}
	if p.Server == "" || !p.Enabled {
		return run(stateCmd, svc, "off")
	}
	return nil
}

// webProxy 读一个网络服务的 Web(-getwebproxy)或安全 Web(-getsecurewebproxy)代理,读不到时 ok 为 false。
func webProxy(svc, getCmd string) (macProxy, bool) {
	out, err := exec.Command("networksetup", getCmd, svc).Output()
	if err != nil {
		return macProxy{}, false
	}
	enabled, server, port := parseGetWebProxy(string(out))
	return macProxy{Enabled: enabled, Server: server, Port: port}, true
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
		if p, ok := webProxy(svc, "-getwebproxy"); ok && p.Enabled && p.Server == host && p.Port == want {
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
