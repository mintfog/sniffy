// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package mcp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mintfog/sniffy/internal/platform"
)

// handshakeTimeout 覆盖中继等 socket 的 1 秒与一次 initialize。
const handshakeTimeout = 8 * time.Second

// maxHandshakeError 是握手失败时保留的中继 stderr 长度。
const maxHandshakeError = 400

// selfCheckClient 是自检时报给服务端的客户端名，它会短暂出现在在线的客户端里。
const selfCheckClient = "Sniffy self-check"

// Handshake 是经中继握手的结果。
type Handshake struct {
	Server   string `json:"server"`
	Version  string `json:"version"`
	Protocol string `json:"protocol"`
	Millis   int64  `json:"millis"`
}

// RelayHandshake 像 MCP 客户端那样拉起中继、完成一次 initialize 后断开，确认客户端照配置能连上 Sniffy。
// 不传 -socket，与客户端拉起时一样按默认位置连接。
func RelayHandshake(ctx context.Context, relay, version string) (Handshake, error) {
	ctx, cancel := context.WithTimeout(ctx, handshakeTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, relay, "-wait", "1s")
	platform.HideConsole(cmd)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	start := time.Now()
	client := sdk.NewClient(&sdk.Implementation{Name: selfCheckClient, Version: version}, nil)
	cs, err := client.Connect(ctx, &sdk.CommandTransport{Command: cmd}, nil)
	if err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return Handshake{}, errors.New(truncate(msg, maxHandshakeError))
		}
		return Handshake{}, fmt.Errorf("经中继握手: %w", err)
	}
	init := cs.InitializeResult()
	h := Handshake{Protocol: init.ProtocolVersion, Millis: time.Since(start).Milliseconds()}
	if init.ServerInfo != nil {
		h.Server, h.Version = init.ServerInfo.Name, init.ServerInfo.Version
	}
	_ = cs.Close()
	return h, nil
}
