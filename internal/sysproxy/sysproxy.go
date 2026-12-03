// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

// Package sysproxy 控制操作系统级的 HTTP/HTTPS 代理设置,使本机其它应用的流量
// 经 Sniffy 监听端口转发。Set 把系统代理指向 host:port 并排除本地直连地址,
// SetPAC 改用 PAC 脚本(由代理端口答复,只让抓取范围方案白名单里的主机经代理),
// Clear 关闭系统代理并撤销本程序设过的 PAC。均为平台相关实现(见 sysproxy_<goos>.go),
// 不支持的平台返回错误。
package sysproxy

import (
	"net"
	"net/url"
	"strconv"
	"strings"

	"github.com/mintfog/sniffy/internal/capturescope"
)

// parseNetworkServices 解析 `networksetup -listallnetworkservices`(macOS)的输出:
// 首行是说明性表头需丢弃;以 "*" 前缀标记的是被禁用的服务,同样跳过。
func parseNetworkServices(raw string) []string {
	lines := strings.Split(raw, "\n")
	out := make([]string, 0, len(lines))
	for i, ln := range lines {
		name := strings.TrimSpace(ln)
		if i == 0 || name == "" || strings.HasPrefix(name, "*") {
			continue
		}
		out = append(out, name)
	}
	return out
}

// parseGetWebProxy 解析 `networksetup -getwebproxy <svc>`(macOS)的输出,
// 形如 "Enabled: Yes / Server: 127.0.0.1 / Port: 8080"。供探测系统代理是否指向本程序。
func parseGetWebProxy(raw string) (enabled bool, server, port string) {
	for _, ln := range strings.Split(raw, "\n") {
		key, val, ok := strings.Cut(ln, ":")
		if !ok {
			continue
		}
		val = strings.TrimSpace(val)
		switch strings.TrimSpace(key) {
		case "Enabled":
			enabled = strings.EqualFold(val, "Yes")
		case "Server":
			server = val
		case "Port":
			port = val
		}
	}
	return
}

// PACURL 返回代理端口上 PAC 脚本的地址。version 随主机白名单变化，迫使系统与浏览器重新拉取。
func PACURL(host string, port int, version string) string {
	u := url.URL{Scheme: "http", Host: net.JoinHostPort(host, strconv.Itoa(port)), Path: capturescope.PACPath}
	if version != "" {
		u.RawQuery = "v=" + url.QueryEscape(version)
	}
	return u.String()
}

// pacTarget 解析本程序设过的 PAC 地址：回环地址上的 PACPath。不是本程序的返回 false。
func pacTarget(raw string) (host string, port int, ok bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "http" || u.Path != capturescope.PACPath {
		return "", 0, false
	}
	ip := net.ParseIP(u.Hostname())
	if ip == nil || !ip.IsLoopback() {
		return "", 0, false
	}
	port, err = strconv.Atoi(u.Port())
	if err != nil {
		return "", 0, false
	}
	return u.Hostname(), port, true
}

// isOwnPAC 报告 raw 是否本程序设过的 PAC 地址（任意端口）。
func isOwnPAC(raw string) bool {
	_, _, ok := pacTarget(raw)
	return ok
}

// prevPACParam 是本程序的 PAC 地址里记下用户原有 PAC 地址的查询参数。原地址存在系统设置本身里，
// 程序崩溃退出后，下次撤销照样能还原。
const prevPACParam = "prev"

// withUserPAC 返回要写入系统的 PAC 地址：current 是写入前系统里的 PAC 地址（未启用时传空串）。
// 它是用户自己的，就记进 pacURL；是本程序的，沿用它记下的那个。
func withUserPAC(pacURL, current string) string {
	user := strings.TrimSpace(current)
	if isOwnPAC(user) {
		user = userPAC(user)
	}
	if user == "" {
		return pacURL
	}
	u, err := url.Parse(pacURL)
	if err != nil {
		return pacURL
	}
	q := u.Query()
	q.Set(prevPACParam, user)
	u.RawQuery = q.Encode()
	return u.String()
}

// userPAC 返回本程序的 PAC 地址 own 里记下的用户原有 PAC 地址，没有时为空串。
func userPAC(own string) string {
	u, err := url.Parse(strings.TrimSpace(own))
	if err != nil {
		return ""
	}
	return u.Query().Get(prevPACParam)
}

// pacPointsTo 报告 raw 是否指向 host:port 上本程序的 PAC。
func pacPointsTo(raw, host string, port int) bool {
	h, p, ok := pacTarget(raw)
	return ok && h == host && p == port
}

// parseGetAutoProxyURL 解析 `networksetup -getautoproxyurl <svc>`(macOS)的输出,形如
// "URL: http://127.0.0.1:8080/sniffy.pac?v=… / Enabled: Yes"。
func parseGetAutoProxyURL(raw string) (pacURL string, enabled bool) {
	for _, ln := range strings.Split(raw, "\n") {
		key, val, ok := strings.Cut(ln, ":")
		if !ok {
			continue
		}
		val = strings.TrimSpace(val)
		switch strings.TrimSpace(key) {
		case "URL":
			pacURL = val
		case "Enabled":
			enabled = strings.EqualFold(val, "Yes")
		}
	}
	return
}
