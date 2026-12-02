// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package clientconfig

import (
	"strconv"
	"strings"
)

// readCodexCommand 在 Codex 的 config.toml 里找 [mcp_servers.sniffy] 表的 command。只认表头写法，
// codex mcp add 写的就是这种；只读不写，不需要完整的 TOML 解析。
func readCodexCommand(data []byte) (string, bool, error) {
	var command string
	found, inTable := false, false
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") {
			inTable = isSniffyTable(line)
			found = found || inTable
			continue
		}
		if !inTable {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if ok && strings.TrimSpace(key) == "command" {
			command = tomlString(strings.TrimSpace(value))
		}
	}
	return command, found, nil
}

// isSniffyTable 报告表头是不是 [mcp_servers.sniffy]，键可以带引号、点两边可以有空格。
func isSniffyTable(line string) bool {
	if strings.HasPrefix(line, "[[") {
		return false
	}
	end := strings.IndexByte(line, ']')
	if end < 0 {
		return false
	}
	parts := strings.Split(line[1:end], ".")
	if len(parts) != 2 {
		return false
	}
	for i, p := range parts {
		parts[i] = strings.Trim(strings.TrimSpace(p), `"'`)
	}
	return parts[0] == "mcp_servers" && parts[1] == ServerName
}

// tomlString 取基本字符串或字面量字符串的值，取不出时为空。基本字符串的转义与 Go 的相容，
// Windows 路径里的 \\ 由此还原。
func tomlString(v string) string {
	switch {
	case strings.HasPrefix(v, `"`):
		quoted, err := strconv.QuotedPrefix(v)
		if err != nil {
			return ""
		}
		s, _ := strconv.Unquote(quoted)
		return s
	case strings.HasPrefix(v, "'"):
		if end := strings.IndexByte(v[1:], '\''); end >= 0 {
			return v[1 : end+1]
		}
	}
	return ""
}
