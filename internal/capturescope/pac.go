// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package capturescope

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
)

// PACPath 是代理端口上答复 PAC 脚本的路径。
const PACPath = "/sniffy.pac"

// PAC 生成系统代理用的 PAC 脚本：白名单内的主机经 proxy（host:port）转发，其余直连。hosts 须已经
// NormalizeHosts 规整；为空时一律经代理。
func PAC(hosts []string, proxy string) string {
	var b strings.Builder
	b.WriteString("function FindProxyForURL(url, host) {\n")
	b.WriteString("  var h = host.toLowerCase();\n")
	b.WriteString("  if (h.charAt(0) == \"[\") h = h.substring(1, h.length - 1);\n")
	target := strconv.Quote("PROXY " + proxy)
	if len(hosts) == 0 {
		b.WriteString("  return " + target + ";\n}\n")
		return b.String()
	}
	for _, h := range hosts {
		b.WriteString("  if (" + pacCondition(compileHost(h)) + ") return " + target + ";\n")
	}
	b.WriteString("  return \"DIRECT\";\n}\n")
	return b.String()
}

// pacCondition 把一项白名单翻译成与 hostPattern.match 等价的 PAC 表达式。白名单只含 ASCII 的主机字符，
// strconv.Quote 的结果同时是合法的 JS 字符串字面量。
func pacCondition(p hostPattern) string {
	lit := strconv.Quote(p.lit)
	switch p.kind {
	case patternDomain:
		return "h == " + lit + " || dnsDomainIs(h, " + strconv.Quote("."+p.lit) + ")"
	case patternGlob:
		cond := "shExpMatch(h, " + lit + ")"
		if rest, ok := strings.CutPrefix(p.lit, "*."); ok {
			cond = "shExpMatch(h, " + strconv.Quote(rest) + ") || " + cond
		}
		return cond
	default:
		return "h == " + lit
	}
}

// PACVersion 是白名单的摘要，拼进 PAC 地址的查询参数：白名单一变地址就变，迫使系统与浏览器重新拉取。
func PACVersion(hosts []string) string {
	sum := sha256.Sum256([]byte(strings.Join(hosts, "\n")))
	return hex.EncodeToString(sum[:6])
}
