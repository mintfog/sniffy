// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package service

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/mintfog/sniffy/internal/flow"
)

// PluginHooks 是试运行用到的插件钩子，由调用方构建的独立插件实例提供。
type PluginHooks interface {
	OnRequest(context.Context, *flow.Flow) flow.Decision
	OnResponse(context.Context, *flow.Flow) flow.Decision
	OnWebSocketMessage(context.Context, *flow.WSMessage) flow.Decision
	OnStreamMessage(context.Context, *flow.StreamMessage) flow.Decision
}

// PluginTestQuery 选择试运行的对象：ID 是 HTTP 会话；Message 非空时是 WebSocket 连接或流式会话里
// 保留下来的第 Message 条消息（get_messages 的 index）。
type PluginTestQuery struct {
	ID      string
	Message *int
	Fields  []string
	Reveal  bool
}

// PluginPhaseResult 是一次钩子调用的处置。
type PluginPhaseResult struct {
	Phase         string `json:"phase"`
	Decision      string `json:"decision"`
	Reason        string `json:"reason,omitempty"`
	StatusOnAbort int    `json:"statusOnAbort,omitempty"`
	DurationMs    int64  `json:"durationMs"`
}

// PluginTestResult 是试运行的结果。Changes 是 HTTP 会话改动前后的对比，Message 是消息改动前后的数据。
type PluginTestResult struct {
	Phases  []PluginPhaseResult `json:"phases"`
	Changes *SessionComparison  `json:"changes,omitempty"`
	Message *MessageChange      `json:"message,omitempty"`
	// Notes 说明试运行与线上的差别，如插件看到的正文为空。
	Notes []string `json:"notes,omitempty"`
}

// MessageChange 是一条消息改动前后的数据，已脱敏；数据没变时 Changed 为假，Before / After 为空。
type MessageChange struct {
	Changed bool   `json:"changed"`
	Before  string `json:"before,omitempty"`
	After   string `json:"after,omitempty"`
}

// passthroughNote 说明透传旁路落盘的响应：插件在线上看到的也是空正文。
const passthroughNote = "the response body was forwarded without buffering, so plugins see it as empty, as they do on live traffic"

// TestPlugin 在会话或消息的副本上调用插件钩子，存储里的会话与线上管道都不受影响。
// HTTP 会话先跑 onRequest；处置是 continue 且会话有响应时再在抓到的响应上跑 onResponse。
// 不看原文时插件拿到的是脱敏后的副本：源码由模型写，钩子能把看到的值写进日志或别的字段。
func (s *Service) TestPlugin(ctx context.Context, q PluginTestQuery, hooks PluginHooks) (*PluginTestResult, error) {
	r := NewAgentRedactor(q.Fields, q.Reveal)
	if q.Message != nil {
		return s.testPluginOnMessage(ctx, *q.Message, q.ID, r, hooks)
	}
	orig, err := s.finishedFlow(q.ID)
	if err != nil {
		return nil, err
	}
	res := &PluginTestResult{}
	base := redactedCopy(orig, r, &res.Notes)
	work := base.Clone()
	d := runPhase(res, "request", func() flow.Decision { return hooks.OnRequest(ctx, work) })
	if d.Kind == flow.Continue && orig.Response != nil {
		if path, _ := orig.Response.BodyFile(); path != "" {
			res.Notes = append(res.Notes, passthroughNote)
		}
		res.Notes = append(res.Notes, "onResponse ran on the captured response; live traffic would get the response to the changed request")
		runPhase(res, "response", func() flow.Decision { return hooks.OnResponse(ctx, work) })
	}
	// 两侧都已脱敏，对比时不再脱敏：再套一次会把占位文本当成新值，算出不同的指纹。
	res.Changes = compareFlows(base, work, nil, NewAgentRedactor(nil, true))
	return res, nil
}

// redactedCopy 克隆会话并把凭据换成与 get_session 相同的占位文本；r 允许看原文时只克隆。
// 正文给插件的是 read_body 能读到的文本，读不到的（无法脱敏、过大）置空并写进 notes。
func redactedCopy(orig *flow.Flow, r *AgentRedactor, notes *[]string) *flow.Flow {
	c := orig.Clone()
	if r.z == nil {
		return c
	}
	c.Request.URL = r.wireURL(c.Request.URL)
	c.Error = r.ErrorText(c.Error, orig.Request.URL)
	redactFlowHeaders(c.Request.Header, c.Request.RawHeaders, r)
	c.Request.Body = visibleBody(requestBody(orig), r, "request", notes)
	if resp := c.Response; resp != nil {
		redactFlowHeaders(resp.Header, resp.RawHeaders, r)
		redactFlowHeaders(resp.Trailer, nil, r)
		if path, _ := resp.BodyFile(); path == "" {
			resp.Body = visibleBody(responseBody(orig.Response), r, "response", notes)
		}
	}
	return c
}

func redactFlowHeaders(h map[string][]string, raw [][2]string, r *AgentRedactor) {
	for name, vals := range h {
		for i, v := range vals {
			vals[i] = r.Header(name, v)
		}
	}
	for i, kv := range raw {
		raw[i][1] = r.Header(kv[0], kv[1])
	}
}

// visibleBody 返回 Agent 经 read_body 能读到的正文：二进制原样，结构化正文脱敏，需要转码的转成 UTF-8。
func visibleBody(b *agentBody, r *AgentRedactor, side string, notes *[]string) []byte {
	if b.size == 0 || b.notKept {
		return nil
	}
	withhold := func(err error) []byte {
		*notes = append(*notes, "the "+side+" body was withheld from the plugin: "+err.Error())
		return nil
	}
	info, err := classifyBody(b)
	if err != nil {
		return withhold(err)
	}
	if info.class == bodyBinary {
		data, err := b.readAll()
		if err != nil {
			return withhold(err)
		}
		return data
	}
	src, err := b.openText(info, r)
	if err != nil {
		return withhold(err)
	}
	defer src.close()
	data := make([]byte, src.size)
	if _, err := src.r.ReadAt(data, 0); err != nil && !errors.Is(err, io.EOF) {
		return withhold(err)
	}
	return data
}

func runPhase(res *PluginTestResult, phase string, call func() flow.Decision) flow.Decision {
	start := time.Now()
	d := call()
	res.Phases = append(res.Phases, PluginPhaseResult{
		Phase: phase, Decision: d.Kind.String(), Reason: d.Reason, StatusOnAbort: d.StatusOnAbort,
		DurationMs: time.Since(start).Milliseconds(),
	})
	return d
}

func (s *Service) testPluginOnMessage(ctx context.Context, i int, id string, r *AgentRedactor, hooks PluginHooks) (*PluginTestResult, error) {
	res := &PluginTestResult{}
	var before, after []byte
	var err error
	if ws, ok := s.ws.get(id); ok {
		if i < 0 || i >= len(ws.Messages) {
			return nil, agentErrorf("message %d is out of range; the connection has %d retained messages", i, len(ws.Messages))
		}
		m := ws.Messages[i]
		m.URL = r.wireURL(m.URL)
		if m.Data, err = visibleMessage(rawMessage{data: m.Data, typ: m.Type, isWS: true}, r); err != nil {
			return nil, err
		}
		before = bytes.Clone(m.Data)
		runPhase(res, "websocket", func() flow.Decision { return hooks.OnWebSocketMessage(ctx, &m) })
		after = m.Data
	} else if ss, ok := s.stream.get(id); ok {
		if i < 0 || i >= len(ss.Messages) {
			return nil, agentErrorf("message %d is out of range; the stream has %d retained messages", i, len(ss.Messages))
		}
		m := ss.Messages[i]
		m.URL = r.wireURL(m.URL)
		if m.Data, err = visibleMessage(rawMessage{data: m.Data}, r); err != nil {
			return nil, err
		}
		before = bytes.Clone(m.Data)
		runPhase(res, "stream", func() flow.Decision { return hooks.OnStreamMessage(ctx, &m) })
		after = m.Data
	} else {
		_, _, _, err := s.messageSource(id, "")
		return nil, err
	}
	res.Message = messageChange(before, after)
	return res, nil
}

// visibleMessage 返回插件试跑时给的消息数据：文本经 WSText 脱敏；二进制消息 get_messages 只给前 64 字节，
// 不看原文时不交给插件。
func visibleMessage(m rawMessage, r *AgentRedactor) ([]byte, error) {
	if r.z == nil {
		return bytes.Clone(m.data), nil
	}
	text, binary, withheld := messageText(m, r)
	switch {
	case binary:
		return nil, agentErrorf("binary messages are only shown in part, so plugins can test them only with reveal")
	case withheld != "":
		return nil, agentErrorf("the message %s", withheld)
	}
	return []byte(text), nil
}

// messageChange 对比试跑前后的消息数据，两侧都已脱敏。
func messageChange(before, after []byte) *MessageChange {
	if bytes.Equal(before, after) {
		return &MessageChange{}
	}
	show := func(b []byte) string {
		if flow.IsBinary(b) || !utf8.Valid(b) {
			return "[binary, " + strconv.Itoa(len(b)) + " bytes]"
		}
		return truncateText(string(b), AgentMessageMaxBytes)
	}
	return &MessageChange{Changed: true, Before: show(before), After: show(after)}
}
