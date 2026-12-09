// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package flow

// Flow.Error 里由 Sniffy 写的说明，界面原样显示。AI 助手读到的是英文：service 把这些说明换成英文，
// 其余的 Go 错误原文不变。
const (
	ErrTextReadRequestBody    = "读取请求体失败: "
	ErrTextResponseIncomplete = "响应体读取失败(内容不完整): "
	ErrTextTLSHandshake       = "TLS 握手失败: "
	ErrTextSelfRequest        = "请求目标是 Sniffy 的代理监听端口，请将此地址配置为代理服务器"
	ErrTextRequestTimeout     = "请求超时(响应体不完整)"
	ErrTextStopped            = "已停止(响应体不完整)"
	ErrTextBodyNotKept        = "原请求的请求体边收边发，会话里没有保存，无法重发"
	// ErrTextProxyLoop 是拨号被拒的原因，出现在 Go 错误的中间，如 Get "http://localhost:8080/": 后面。
	ErrTextProxyLoop = "拒绝连接代理自身的监听端口"
	// ErrTextOwnPort 是替 AI 助手发的请求连向 Sniffy 自己的监听端口时拨号被拒的原因，同样出现在 Go 错误中间。
	ErrTextOwnPort = "拒绝连接 Sniffy 自身的监听端口"
	// ErrTextOwnToken 是替 AI 助手发的请求带着 Sniffy 自己的管理 token 时被拒的原因。
	ErrTextOwnToken = "拒绝发送带有 Sniffy 自身 token 的请求"
)
