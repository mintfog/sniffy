// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package service

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"

	"github.com/mintfog/sniffy/internal/flow"
)

// 拼接时识别出的 SSE 格式。
const (
	SSEFormatOpenAIChat      = "openai-chat"
	SSEFormatOpenAIResponses = "openai-responses"
	SSEFormatAnthropic       = "anthropic"
	SSEFormatRaw             = "raw"
)

// maxAssembledBytes 是拼出的文本与每个工具调用参数的长度上限。
const maxAssembledBytes = 64 << 10

// AssembledStream 是把 SSE 数据事件拼回的完整输出。
type AssembledStream struct {
	Format    string              `json:"format"`
	Text      string              `json:"text"`
	ToolCalls []AssembledToolCall `json:"toolCalls,omitempty"`
	// Usage 是最后报告的用量，紧凑 JSON。
	Usage string `json:"usage,omitempty"`
	// Partial 说明拼出的内容不完整：最早的事件没有保留、单个事件被截断，或超出了长度上限。
	Partial string `json:"partial,omitempty"`
}

// AssembledToolCall 是一次工具调用，Arguments 是拼好的参数（JSON 时已脱敏）。
type AssembledToolCall struct {
	ID        string `json:"id,omitempty"`
	Name      string `json:"name,omitempty"`
	Arguments string `json:"arguments"`
}

// sseEvent 是三种格式的数据事件里拼接要用到的字段。
type sseEvent struct {
	Type string `json:"type"`

	// OpenAI Chat Completions。
	Choices []struct {
		Delta struct {
			Content   *string `json:"content"`
			ToolCalls []struct {
				Index    int    `json:"index"`
				ID       string `json:"id"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"delta"`
	} `json:"choices"`

	// Anthropic Messages：Delta 是对象；OpenAI Responses：Delta 是字符串。
	Index        int             `json:"index"`
	Delta        json.RawMessage `json:"delta"`
	ContentBlock *struct {
		Type string `json:"type"`
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"content_block"`
	Message *struct {
		Usage json.RawMessage `json:"usage"`
	} `json:"message"`

	// OpenAI Responses。
	ItemID string `json:"item_id"`
	Item   *struct {
		Type   string `json:"type"`
		ID     string `json:"id"`
		CallID string `json:"call_id"`
		Name   string `json:"name"`
	} `json:"item"`
	Response *struct {
		Usage json.RawMessage `json:"usage"`
	} `json:"response"`

	Usage json.RawMessage `json:"usage"`
}

type anthropicDelta struct {
	Type        string `json:"type"`
	Text        string `json:"text"`
	PartialJSON string `json:"partial_json"`
}

// assembler 累计拼接的结果，工具调用按各格式自己的键（下标或条目 ID）归并。
type assembler struct {
	format string
	text   strings.Builder
	calls  []*AssembledToolCall
	keys   map[string]*AssembledToolCall
	usage  map[string]json.RawMessage
	raw    strings.Builder
	cut    bool
}

// assembleSSE 按第一个能识别的数据事件判定格式，把保留下来的服务端数据事件拼成完整输出；都不认识时按 data 原样拼接。
func assembleSSE(msgs []rawMessage, total int, r *AgentRedactor) *AssembledStream {
	a := &assembler{keys: map[string]*AssembledToolCall{}, usage: map[string]json.RawMessage{}}
	truncatedEvent := false
	for _, m := range msgs {
		if m.direction != flow.WSServerToClient || m.sseType != "" {
			continue
		}
		truncatedEvent = truncatedEvent || m.retentionTruncated
		if a.format == "" {
			a.raw.WriteString(rawEventText(m, r))
		}
		data := bytes.TrimSpace(m.data)
		var ev sseEvent
		if bytes.Equal(data, []byte("[DONE]")) || json.Unmarshal(data, &ev) != nil {
			continue
		}
		a.add(&ev)
	}
	return a.result(r, total-len(msgs), truncatedEvent)
}

// rawEventText 是原样拼接时一条事件的文本，与 get_messages 列出的一样经过脱敏。
func rawEventText(m rawMessage, r *AgentRedactor) string {
	text, binary, withheld := messageText(m, r)
	switch {
	case binary:
		return "[binary event]"
	case withheld != "":
		return "[withheld event]"
	}
	return text
}

func (a *assembler) add(ev *sseEvent) {
	if a.format == "" {
		a.format = detectSSEFormat(ev)
	}
	switch a.format {
	case SSEFormatOpenAIChat:
		a.addOpenAIChat(ev)
	case SSEFormatOpenAIResponses:
		a.addOpenAIResponses(ev)
	case SSEFormatAnthropic:
		a.addAnthropic(ev)
	}
}

func detectSSEFormat(ev *sseEvent) string {
	switch {
	case len(ev.Choices) > 0:
		return SSEFormatOpenAIChat
	case strings.HasPrefix(ev.Type, "response."):
		return SSEFormatOpenAIResponses
	case strings.HasPrefix(ev.Type, "message_") || strings.HasPrefix(ev.Type, "content_block_"):
		return SSEFormatAnthropic
	}
	return ""
}

func (a *assembler) addOpenAIChat(ev *sseEvent) {
	a.addUsage(ev.Usage)
	if len(ev.Choices) == 0 {
		return
	}
	d := ev.Choices[0].Delta
	if d.Content != nil {
		a.appendText(*d.Content)
	}
	for _, tc := range d.ToolCalls {
		c := a.call(jsonIndexKey(tc.Index))
		c.ID = firstNonEmpty(c.ID, tc.ID)
		c.Name = firstNonEmpty(c.Name, tc.Function.Name)
		a.appendArgs(c, tc.Function.Arguments)
	}
}

func (a *assembler) addOpenAIResponses(ev *sseEvent) {
	switch ev.Type {
	case "response.output_text.delta":
		var s string
		if json.Unmarshal(ev.Delta, &s) == nil {
			a.appendText(s)
		}
	case "response.output_item.added":
		if it := ev.Item; it != nil && it.Type == "function_call" {
			c := a.call(it.ID)
			c.ID, c.Name = firstNonEmpty(it.CallID, it.ID), it.Name
		}
	case "response.function_call_arguments.delta":
		var s string
		if json.Unmarshal(ev.Delta, &s) == nil {
			a.appendArgs(a.call(ev.ItemID), s)
		}
	case "response.completed", "response.incomplete", "response.failed":
		if ev.Response != nil {
			a.addUsage(ev.Response.Usage)
		}
	}
}

func (a *assembler) addAnthropic(ev *sseEvent) {
	switch ev.Type {
	case "message_start":
		if ev.Message != nil {
			a.addUsage(ev.Message.Usage)
		}
	case "message_delta":
		a.addUsage(ev.Usage)
	case "content_block_start":
		if b := ev.ContentBlock; b != nil && b.Type == "tool_use" {
			c := a.call(jsonIndexKey(ev.Index))
			c.ID, c.Name = b.ID, b.Name
		}
	case "content_block_delta":
		var d anthropicDelta
		if json.Unmarshal(ev.Delta, &d) != nil {
			return
		}
		switch d.Type {
		case "text_delta":
			a.appendText(d.Text)
		case "input_json_delta":
			a.appendArgs(a.call(jsonIndexKey(ev.Index)), d.PartialJSON)
		}
	}
}

func jsonIndexKey(i int) string {
	b, _ := json.Marshal(i)
	return string(b)
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// call 返回 key 对应的工具调用，第一次见到时按出现顺序新建。
func (a *assembler) call(key string) *AssembledToolCall {
	if c, ok := a.keys[key]; ok {
		return c
	}
	c := &AssembledToolCall{}
	a.keys[key] = c
	a.calls = append(a.calls, c)
	return c
}

func (a *assembler) appendText(s string) {
	if a.text.Len()+len(s) > maxAssembledBytes {
		a.cut = true
		return
	}
	a.text.WriteString(s)
}

func (a *assembler) appendArgs(c *AssembledToolCall, s string) {
	if len(c.Arguments)+len(s) > maxAssembledBytes {
		a.cut = true
		return
	}
	c.Arguments += s
}

// addUsage 把用量对象的字段并进已有的用量：Anthropic 在开头与结尾各报一部分。
func (a *assembler) addUsage(raw json.RawMessage) {
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil {
		return
	}
	for k, v := range m {
		a.usage[k] = v
	}
}

func (a *assembler) result(r *AgentRedactor, dropped int, truncatedEvent bool) *AssembledStream {
	out := &AssembledStream{Format: a.format, Text: a.text.String()}
	if out.Format == "" {
		out.Format = SSEFormatRaw
		raw := a.raw.String()
		if len(raw) > maxAssembledBytes {
			raw, a.cut = string(trimIncompleteRune([]byte(raw[:maxAssembledBytes]))), true
		}
		out.Text = raw
	}
	for _, c := range a.calls {
		args, ok := r.WSText(c.Arguments)
		if !ok {
			args = "[withheld: the arguments look like JSON but can't be parsed for redaction]"
		}
		out.ToolCalls = append(out.ToolCalls, AssembledToolCall{ID: c.ID, Name: c.Name, Arguments: args})
	}
	if len(a.usage) > 0 {
		b, _ := json.Marshal(a.usage)
		out.Usage = string(b)
	}
	var partial []string
	if dropped > 0 {
		partial = append(partial, "the first "+strconv.Itoa(dropped)+" messages were not retained")
	}
	if truncatedEvent {
		partial = append(partial, "some events were cut at 1 MiB when recorded")
	}
	if a.cut {
		partial = append(partial, "output was cut at "+strconv.Itoa(maxAssembledBytes)+" bytes")
	}
	out.Partial = strings.Join(partial, "; ")
	return out
}
