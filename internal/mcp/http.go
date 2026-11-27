// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package mcp

import (
	"net/http"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// maxHTTPBodyBytes 是 HTTP 请求体的上限。
const maxHTTPBodyBytes = 4 << 20

// HTTPHandler 返回 Streamable HTTP 的处理器，由调用方挂在精确路径 /mcp 上并负责 token 校验。
//
// 无状态模式才接受 2026-07-28 的请求，2025-11-25 的工具调用照常工作。SDK 默认的 DNS rebinding
// 防护保持开启：经回环地址到达、Host 却不是本机名的请求返回 403。浏览器发起的跨源请求另行拒绝。
func (s *Server) HTTPHandler() http.Handler {
	h := sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return s.sdk }, &sdk.StreamableHTTPOptions{
		Stateless:                    true,
		PropagateRequestCancellation: true,
		MaxRequestBodyBytes:          maxHTTPBodyBytes,
	})
	return http.NewCrossOriginProtection().Handler(h)
}
