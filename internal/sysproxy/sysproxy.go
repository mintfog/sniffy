// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

// Package sysproxy 控制操作系统级的 HTTP/HTTPS 代理设置,使本机其它应用的流量
// 经 Sniffy 监听端口转发。Set 把系统代理指向 host:port 并排除本地直连地址,
// SetPAC 改用 PAC 脚本(由代理端口答复,只让抓取范围方案白名单里的主机经代理),
// Clear 撤销本程序的设置:还原用户原有的固定代理与 PAC,原来没有的关闭。均为平台相关实现
// (见 sysproxy_<goos>.go),不支持的平台返回错误。
package sysproxy

import (
	"encoding/json"
	"errors"
	"io/fs"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/mintfog/sniffy/internal/capturescope"
	"github.com/mintfog/sniffy/internal/platform"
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

// parseBypassDomains 解析 `networksetup -getproxybypassdomains <svc>`(macOS)的输出:每行一项,
// 没有设置时是一句 "There aren't any bypass domains set on <svc>."。
func parseBypassDomains(raw string) []string {
	if strings.HasPrefix(strings.TrimSpace(raw), "There aren't any") {
		return nil
	}
	var out []string
	for _, ln := range strings.Split(raw, "\n") {
		if d := strings.TrimSpace(ln); d != "" {
			out = append(out, d)
		}
	}
	return out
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

// backupStore 是配置区里保存用户原有固定代理设置的文件。Set / SetPAC 接管前写入,Clear 写回系统后删除。
// 固定代理的地址不像 PAC 地址那样能带上附加信息,只能另存;存在文件里,程序崩溃退出后,下次撤销照样能还原。
type backupStore struct {
	path func() (string, error)
}

var systemBackup = backupStore{path: func() (string, error) {
	dir, err := platform.ConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "system-proxy.json"), nil
}}

// backup 是接管前用户的设置 Saved,以及本程序写入的固定代理地址 Proxy(改用 PAC 时为空)。
type backup[T any] struct {
	Proxy string `json:"proxy"`
	Saved T      `json:"saved"`
}

// owner 报告系统里的设置是否是本程序的:固定代理启用且指向 addr(addr 为空时不算),或用着本程序的 PAC。
type owner func(addr string) bool

// keepBackup 在写入系统代理之前记下用户原有的设置,target 是这次要写入的固定代理地址(改用 PAC 时为空)。
// 系统里已是本程序的设置(接管期间换端口、在固定代理与 PAC 间切换)时沿用记下的那份;这时没有备份,说明
// 接管前的设置已无从得知,不记。owns 依据的是写入前的设置。
func keepBackup[T any](store backupStore, target string, owns owner, read func() (T, error)) error {
	b, ok := loadBackup[T](store)
	if (ok && owns(b.Proxy)) || owns(target) {
		if !ok {
			return nil
		}
		b.Proxy = target
		return store.save(b)
	}
	saved, err := read()
	if err != nil {
		return err
	}
	return store.save(backup[T]{Proxy: target, Saved: saved})
}

// loadBackup 读备份,没有或读不出时 ok 为 false。
func loadBackup[T any](store backupStore) (b backup[T], ok bool) {
	path, err := store.path()
	if err != nil {
		return b, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return b, false
	}
	return b, json.Unmarshal(data, &b) == nil
}

func (s backupStore) save(b any) error {
	path, err := s.path()
	if err != nil {
		return err
	}
	data, err := json.Marshal(b)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func (s backupStore) drop() error {
	path, err := s.path()
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}
