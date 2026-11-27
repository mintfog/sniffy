// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package mcp

import (
	"errors"
	"fmt"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// confirmKey 是确认请求在 inputRequests 里的键。
const confirmKey = "sniffy_confirm"

// errDeclined 表示用户在客户端的确认对话框里拒绝了操作。
var errDeclined = errors.New("the user declined in the confirmation dialog")

// confirm 是第二道确认：客户端支持表单式确认时，第一次调用返回要回给客户端的 ask，客户端问过用户后
// 带着答复重发同一个调用（2026-07-28 的多轮请求；旧协议的持久连接上由 SDK 改发 elicitation 再重新调用）。
// 用户答应或客户端不支持确认时 ask 与 err 都为空，照常执行；用户拒绝时返回 errDeclined。
func confirm(req *sdk.CallToolRequest, message string) (ask *sdk.CallToolResult, err error) {
	if req == nil || req.Params == nil {
		return nil, nil
	}
	if answer, ok := req.Params.InputResponses[confirmKey]; ok {
		if r, ok := answer.(*sdk.ElicitResult); ok && r.Action == "accept" {
			return nil, nil
		}
		return nil, fmt.Errorf("%w; nothing was changed", errDeclined)
	}
	if !canConfirm(req) {
		return nil, nil
	}
	return &sdk.CallToolResult{InputRequests: sdk.InputRequestMap{confirmKey: &sdk.ElicitParams{
		Mode:            "form",
		Message:         message,
		RequestedSchema: map[string]any{"type": "object", "properties": map[string]any{}},
	}}}, nil
}

// canConfirm 判断客户端是否声明了表单式确认。无状态 HTTP 上的旧客户端没有会话，取不到它的能力，
// 当作不支持。
func canConfirm(req *sdk.CallToolRequest) bool {
	caps := req.ClientCapabilities()
	if caps == nil || caps.Elicitation == nil {
		return false
	}
	// 两种模式都没写时按规范当作支持表单。
	return caps.Elicitation.Form != nil || caps.Elicitation.URL == nil
}

// confirmRequired 与 confirm 一样先问用户，只是客户端没法确认时不放行，返回 unconfirmable。
func confirmRequired(req *sdk.CallToolRequest, message string, unconfirmable error) (*sdk.CallToolResult, error) {
	if req != nil && req.Params != nil {
		if _, answered := req.Params.InputResponses[confirmKey]; !answered && !canConfirm(req) {
			return nil, unconfirmable
		}
	}
	return confirm(req, message)
}
