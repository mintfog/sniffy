// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package service

import (
	"encoding/hex"
	"regexp"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/mintfog/sniffy/internal/flow"
)

const (
	defaultMessageLimit = 50
	maxMessageLimit     = 200
	// AgentMessageDefaultBytes 与 AgentMessageMaxBytes 是每条消息数据的默认与最大显示长度。
	AgentMessageDefaultBytes = 512
	AgentMessageMaxBytes     = 16 << 10
	// binaryPreviewBytes 是二进制消息给出十六进制的字节数。
	binaryPreviewBytes = 64
)

// MessagesQuery 描述一次消息读取。Direction 取 flow.WSClientToServer 或 flow.WSServerToClient，为空不过滤；
// Pattern 是按脱敏后文本匹配的 RE2 正则。Assemble 为真时把 SSE 流的数据事件拼成完整输出，只对 SSE 流有效。
type MessagesQuery struct {
	ID        string
	Kind      string
	Direction string
	Pattern   string
	Offset    int
	Limit     int
	MaxBytes  int
	Assemble  bool
	Fields    []string
	Reveal    bool
}

// AgentStreamMessage 是一条 WebSocket 或流消息。
type AgentStreamMessage struct {
	// Index 是消息在保留下来的消息里的位置，从 0 数。
	Index     int       `json:"index"`
	Time      time.Time `json:"time"`
	Direction string    `json:"direction"`
	// Type 是 WebSocket 帧的类型（text、binary、close、ping、pong），或流的类型（sse、grpc、chunk）。
	Type string `json:"type"`
	// Event 是 SSE 的 event 字段；SSEType 是 comment 或 control，数据事件为空。
	Event   string `json:"event,omitempty"`
	SSEType string `json:"sseType,omitempty"`
	Size    int64  `json:"size"`
	Data    string `json:"data,omitempty"`
	// Binary 为真时 Data 是开头至多 64 字节的十六进制。
	Binary bool `json:"binary,omitempty"`
	// Truncated 为真时 Data 只是开头一段：显示长度所限，或录制时只保留了前 1 MiB。
	Truncated bool `json:"truncated,omitempty"`
	// Withheld 是数据没有给出的原因。
	Withheld string `json:"withheld,omitempty"`
}

// MessagesResult 是一页消息。
type MessagesResult struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	// Total 是会话里的消息总数，Retained 是内存里保留下来的条数（只留最近的），Matched 是过滤后的条数。
	Total      int                  `json:"total"`
	Retained   int                  `json:"retained"`
	Matched    int                  `json:"matched"`
	Messages   []AgentStreamMessage `json:"messages"`
	NextOffset int                  `json:"nextOffset,omitempty"`
	Assembled  *AssembledStream     `json:"assembled,omitempty"`
}

// rawMessage 是两类消息共有的字段。
type rawMessage struct {
	at                       time.Time
	direction, typ           string
	event, sseType           string
	data                     []byte
	size                     int64
	retentionTruncated, isWS bool
}

// AgentMessages 读取 WebSocket 或流式会话的消息。kind 为空时先按 WebSocket 连接找，再按流式会话找。
func (s *Service) AgentMessages(q MessagesQuery) (*MessagesResult, error) {
	var pattern *regexp.Regexp
	if q.Pattern != "" {
		re, err := regexp.Compile(q.Pattern)
		if err != nil {
			return nil, agentErrorf("invalid pattern: %v; use RE2 syntax", err)
		}
		pattern = re
	}
	if q.Direction != "" && q.Direction != flow.WSClientToServer && q.Direction != flow.WSServerToClient {
		return nil, agentErrorf("unknown direction %q; use %s or %s", q.Direction, flow.WSClientToServer, flow.WSServerToClient)
	}
	res, msgs, streamKind, err := s.messageSource(q.ID, q.Kind)
	if err != nil {
		return nil, err
	}
	if q.Assemble && streamKind != flow.StreamSSE {
		return nil, agentErrorf("assemble only applies to SSE streams; this session is %s", res.Kind)
	}
	r := NewAgentRedactor(q.Fields, q.Reveal)
	maxBytes := limitOr(q.MaxBytes, AgentMessageDefaultBytes, AgentMessageMaxBytes)
	var matched []AgentStreamMessage
	for i, m := range msgs {
		if q.Direction != "" && m.direction != q.Direction {
			continue
		}
		text, binary, withheld := messageText(m, r)
		if pattern != nil && (binary || withheld != "" || !pattern.MatchString(text)) {
			continue
		}
		matched = append(matched, agentMessage(i, m, text, binary, withheld, maxBytes))
	}
	res.Matched = len(matched)
	offset := max(q.Offset, 0)
	limit := limitOr(q.Limit, defaultMessageLimit, maxMessageLimit)
	page := matched[min(offset, len(matched)):min(offset+limit, len(matched))]
	res.Messages = slices.Clone(page)
	if end := offset + len(page); end < len(matched) {
		res.NextOffset = end
	}
	if q.Assemble {
		res.Assembled = assembleSSE(msgs, res.Total, r)
	}
	return res, nil
}

// messageSource 找到会话并取出保留下来的消息。存储里的会话是快照，可直接读。
func (s *Service) messageSource(id, kind string) (*MessagesResult, []rawMessage, string, error) {
	if kind != QueryKindStream {
		if ws, ok := s.ws.get(id); ok {
			return &MessagesResult{ID: id, Kind: QueryKindWebSocket, Total: ws.MessageCount, Retained: len(ws.Messages)}, wsMessages(ws), "", nil
		}
	}
	if kind != QueryKindWebSocket {
		if ss, ok := s.stream.get(id); ok {
			return &MessagesResult{ID: id, Kind: ss.Kind, Total: ss.MessageCount, Retained: len(ss.Messages)}, streamMessages(ss), ss.Kind, nil
		}
	}
	if _, ok := s.sessions.get(id); ok {
		return nil, nil, "", agentErrorf("session %s is a plain HTTP session without messages; use get_session or read_body", id)
	}
	return nil, nil, "", errSessionGone
}

func wsMessages(ws *flow.WSSession) []rawMessage {
	out := make([]rawMessage, len(ws.Messages))
	for i, m := range ws.Messages {
		out[i] = rawMessage{at: m.Timestamp, direction: m.Direction, typ: m.Type, data: m.Data, size: m.PayloadSize(),
			retentionTruncated: m.Truncated(), isWS: true}
	}
	return out
}

func streamMessages(ss *flow.StreamSession) []rawMessage {
	out := make([]rawMessage, len(ss.Messages))
	for i, m := range ss.Messages {
		out[i] = rawMessage{at: m.Timestamp, direction: m.Direction, typ: m.Kind, event: m.EventType, sseType: m.SSEType,
			data: m.Data, size: m.PayloadSize(), retentionTruncated: m.Truncated()}
	}
	return out
}

// messageText 返回消息脱敏后的文本。二进制消息返回 binary=true，看起来是 JSON 却没法解析的文本扣下不给。
// WebSocket 文本消息里 Socket.IO 包的前缀原样保留，只脱敏其后的 JSON。
func messageText(m rawMessage, r *AgentRedactor) (text string, binary bool, withheld string) {
	data := m.data
	if m.retentionTruncated {
		data = trimIncompleteRune(data)
	}
	// 像 JSON 的消息先于二进制判断：归为二进制的话，十六进制预览会原样给出其中的凭据，
	// 例如二进制帧里的 JSON、夹着非法字节的 JSON。只保留了前一段的 JSON 没法解析，同样扣下。
	s := string(data)
	var n int
	if m.isWS && m.typ == flow.WSText {
		n = socketIOPrefixLen(s)
	}
	if r.z != nil && looksLikeJSON(s[n:]) {
		out, ok := r.WSText(s[n:])
		if !ok {
			return "", false, "looks like JSON but can't be parsed for redaction, so it is withheld"
		}
		return s[:n] + out, false, ""
	}
	if m.isWS && m.typ == "binary" || len(data) > 0 && (flow.IsBinary(data) || !utf8.Valid(data)) {
		return "", true, ""
	}
	return s, false, ""
}

func agentMessage(i int, m rawMessage, text string, binary bool, withheld string, maxBytes int) AgentStreamMessage {
	out := AgentStreamMessage{Index: i, Time: m.at, Direction: m.direction, Type: m.typ, Event: m.event, SSEType: m.sseType,
		Size: m.size, Truncated: m.retentionTruncated, Withheld: withheld}
	switch {
	case binary:
		out.Binary = true
		out.Data = hex.EncodeToString(m.data[:min(len(m.data), binaryPreviewBytes)])
		out.Truncated = out.Truncated || len(m.data) > binaryPreviewBytes
	case withheld == "":
		if len(text) > maxBytes {
			text, out.Truncated = string(trimIncompleteRune([]byte(text[:maxBytes]))), true
		}
		out.Data = text
	}
	return out
}
