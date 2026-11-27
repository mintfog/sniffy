// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package mcp

import (
	"path/filepath"
	"strings"
)

// clientProgram 返回连上 socket 的程序名。对端多半是中继，它由客户端拉起，显示拉起它的程序才看得出是谁。
func clientProgram(pid int) string {
	name, ppid, ok := processInfo(pid)
	if !ok {
		return ""
	}
	if isRelay(name) {
		if parent, _, ok := processInfo(ppid); ok {
			return parent
		}
	}
	return name
}

// isRelay 判断程序是不是中继：桌面版的 sniffy-mcp，或 headless 的 sniffy -mcp-relay。
func isRelay(name string) bool {
	base := strings.ToLower(filepath.Base(name))
	base = strings.TrimSuffix(base, ".exe")
	return base == "sniffy-mcp" || base == "sniffy"
}
