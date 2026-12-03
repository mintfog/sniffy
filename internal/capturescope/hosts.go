// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package capturescope

import (
	"fmt"
	"net"
	"net/netip"
	"strings"

	"github.com/mintfog/sniffy/internal/hostglob"
)

const (
	// MaxHosts 是一个方案的主机白名单最多的项数。
	MaxHosts = 256
	// maxHostLen 是 DNS 名称的长度上限。
	maxHostLen = 253
)

// NormalizeHosts 规整主机白名单：去空白、转小写，兼容粘贴的 URL（去掉 scheme 与路径）与带端口、带方括号的
// 写法，IP 写成标准形式，去重并保持原有顺序。空行忽略。写法见 Scope.HostAllows。
func NormalizeHosts(entries []string) ([]string, error) {
	out := make([]string, 0, len(entries))
	seen := make(map[string]bool, len(entries))
	for _, e := range entries {
		h, err := normalizeHost(e)
		if err != nil {
			return nil, err
		}
		if h == "" || seen[h] {
			continue
		}
		seen[h] = true
		out = append(out, h)
	}
	if len(out) > MaxHosts {
		return nil, fmt.Errorf("主机白名单最多 %d 项", MaxHosts)
	}
	return out, nil
}

func normalizeHost(entry string) (string, error) {
	h := hostglob.Clean(entry)
	if h == "" {
		return "", nil
	}
	if ip, ok := parseIP(h); ok {
		return ip.String(), nil
	}
	if host, _, err := net.SplitHostPort(h); err == nil {
		h = host
	}
	h = strings.TrimSuffix(h, ".")
	if ip, ok := parseIP(h); ok {
		return ip.String(), nil
	}
	if len(h) > maxHostLen {
		return "", fmt.Errorf("主机 %q 过长", entry)
	}
	if h == "" || strings.HasPrefix(h, ".") || strings.Contains(h, "..") {
		return "", fmt.Errorf("主机 %q 无效", entry)
	}
	for i := range len(h) {
		c := h[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '.' || c == '_' || c == '*') {
			return "", fmt.Errorf("主机 %q 含有不允许的字符", entry)
		}
	}
	return h, nil
}

// parseIP 解析 IP 字面量，IPv6 可带方括号；带区域（%eth0）的不接受，它不会出现在请求的主机里。
func parseIP(s string) (netip.Addr, bool) {
	s = strings.TrimSuffix(strings.TrimPrefix(s, "["), "]")
	ip, err := netip.ParseAddr(s)
	if err != nil || ip.Zone() != "" {
		return netip.Addr{}, false
	}
	return ip.Unmap(), true
}

// hostPattern 是规整后的一项白名单。不用正则：每个 CONNECT 都要对整份名单逐项比较。
type hostPattern struct {
	kind patternKind
	lit  string
}

type patternKind uint8

const (
	patternExact  patternKind = iota // 字面主机或 IP
	patternDomain                    // *.example.com：裸域与任意层级子域
	patternGlob                      // 其余含 * 的写法，* 匹配任意字符（含点）
)

func compileHost(h string) hostPattern {
	if rest, ok := strings.CutPrefix(h, "*."); ok && !strings.Contains(rest, "*") {
		return hostPattern{kind: patternDomain, lit: rest}
	}
	if strings.Contains(h, "*") {
		return hostPattern{kind: patternGlob, lit: h}
	}
	return hostPattern{kind: patternExact, lit: h}
}

func (p hostPattern) match(host string) bool {
	switch p.kind {
	case patternDomain:
		return host == p.lit || strings.HasSuffix(host, p.lit) && host[len(host)-len(p.lit)-1] == '.'
	case patternGlob:
		// 与 hostglob.Compile 一致：*.rest 同时匹配 rest 本身。
		if rest, ok := strings.CutPrefix(p.lit, "*."); ok && globMatch(rest, host) {
			return true
		}
		return globMatch(p.lit, host)
	default:
		return host == p.lit
	}
}

// globMatch 报告 s 是否匹配只含 * 通配的 pattern。
func globMatch(pattern, s string) bool {
	parts := strings.Split(pattern, "*")
	if len(parts) == 1 {
		return pattern == s
	}
	if !strings.HasPrefix(s, parts[0]) {
		return false
	}
	s = s[len(parts[0]):]
	last := parts[len(parts)-1]
	for _, part := range parts[1 : len(parts)-1] {
		i := strings.Index(s, part)
		if i < 0 {
			return false
		}
		s = s[i+len(part):]
	}
	return len(s) >= len(last) && strings.HasSuffix(s, last)
}

// matchHost 把判定用的主机规整成与白名单同样的形式：去端口与方括号、转小写、去掉结尾的点，IP 写成标准形式。
func matchHost(host string) string {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	if ip, ok := parseIP(host); ok {
		return ip.String()
	}
	return strings.TrimSuffix(strings.ToLower(host), ".")
}
