// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

// Package socketpath 给出 MCP 本机 socket 的路径。Sniffy 与中继 sniffy-mcp 共用，只依赖标准库，
// 中继因此不链接 MCP SDK。
package socketpath

import (
	"fmt"
	"os"
	"path/filepath"
)

// EnvVar 覆盖默认路径，Sniffy 与中继须设成同一个值。
const EnvVar = "SNIFFY_MCP_SOCKET"

// Path 返回 socket 的路径：EnvVar 有值时用它，否则是当前用户的固定位置，中继不需要发现机制。
func Path() (string, error) {
	if p := os.Getenv(EnvVar); p != "" {
		// 两端的工作目录不同，相对路径会解析到不同位置。
		if !filepath.IsAbs(p) {
			return "", fmt.Errorf("%s must be an absolute path, got %q", EnvVar, p)
		}
		return filepath.Clean(p), nil
	}
	dir, err := defaultDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "mcp.sock"), nil
}
