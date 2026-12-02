// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package mcp

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/jsonschema-go/jsonschema"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mintfog/sniffy/internal/flow"
	"github.com/mintfog/sniffy/internal/service"
)

type messagesInput struct {
	ID        string `json:"id" jsonschema:"WebSocket connection or stream session id from search_sessions"`
	Kind      string `json:"kind,omitempty" jsonschema:"websocket or stream; found by id when omitted"`
	Direction string `json:"direction,omitempty" jsonschema:"only messages in this direction"`
	Pattern   string `json:"pattern,omitempty" jsonschema:"RE2 regex matched against the redacted message text; binary messages never match"`
	Offset    int    `json:"offset,omitempty" jsonschema:"skip this many matching messages; use nextOffset from the previous call"`
	Limit     int    `json:"limit,omitempty" jsonschema:"messages to return, default 50, at most 200"`
	MaxBytes  int    `json:"maxBytes,omitempty" jsonschema:"bytes of data shown per message, default 512, at most 16384"`
	Assemble  string `json:"assemble,omitempty" jsonschema:"auto joins the data events of an SSE stream into the full output: text, tool calls with their arguments, and usage"`
	Reveal    bool   `json:"reveal,omitempty" jsonschema:"show credentials unredacted; works only when the user has allowed it in Sniffy"`
}

var getMessagesTool = &sdk.Tool{
	Name:  "get_messages",
	Title: "Read WebSocket or stream messages",
	Description: "List the messages of a WebSocket connection or a streaming session (SSE, gRPC, chunked), oldest first, with time, direction, type, SSE event, size and data " +
		"(cut at 512 bytes by default; binary shown as hex of the first 64 bytes). Filter by direction or regex and page with offset. " +
		"Sniffy keeps the most recent 500 messages per session, each up to 1 MiB. " +
		"assemble auto rebuilds an LLM response from an SSE stream (OpenAI Chat Completions, OpenAI Responses or Anthropic Messages; other streams are joined as raw data) " +
		"and returns the full text, tool calls with arguments and usage alongside the page.",
	InputSchema: messagesInputSchema(),
	Annotations: readOnly(),
}

func messagesInputSchema() *jsonschema.Schema {
	sch := mustSchema[messagesInput]()
	setEnum(sch, "kind", service.QueryKindWebSocket, service.QueryKindStream)
	setEnum(sch, "direction", flow.WSClientToServer, flow.WSServerToClient)
	setEnum(sch, "assemble", "auto", "none")
	sch.Properties["offset"].Minimum = new(0.0)
	sch.Properties["limit"].Minimum = new(0.0)
	sch.Properties["limit"].Maximum = new(200.0)
	sch.Properties["maxBytes"].Minimum = new(0.0)
	sch.Properties["maxBytes"].Maximum = new(float64(service.AgentMessageMaxBytes))
	return sch
}

func (s *Server) getMessages(_ context.Context, req *sdk.CallToolRequest, in messagesInput) (*sdk.CallToolResult, any, error) {
	if ask, err := s.checkReveal(req, "get_messages", in.Reveal); ask != nil || err != nil {
		return ask, nil, err
	}
	if in.Assemble != "" && in.Assemble != "auto" && in.Assemble != "none" {
		return nil, nil, fmt.Errorf("unknown assemble %q; use auto or none", in.Assemble)
	}
	res, err := s.svc.AgentMessages(service.MessagesQuery{
		ID: in.ID, Kind: in.Kind, Direction: in.Direction, Pattern: in.Pattern,
		Offset: in.Offset, Limit: in.Limit, MaxBytes: in.MaxBytes, Assemble: in.Assemble == "auto", Reveal: in.Reveal,
	})
	if err != nil {
		return nil, nil, err
	}
	return textResult(renderMessages(res, in.Offset, maxOutputChars)), nil, nil
}

// maxToolArgChars 是拼接结果里单个工具调用参数的展示上限。
const maxToolArgChars = 4_000

// renderMessages 在 limit 以内写出拼接结果与消息页。消息逐条放入，放不下的留给下一页，
// nextOffset 指向第一条没有写出的消息，续读不会跳过。
func renderMessages(res *service.MessagesResult, offset, limit int) string {
	budget := limit - pageOverhead
	var assembled string
	if a := res.Assembled; a != nil {
		textBudget := budget
		if len(res.Messages) > 0 {
			textBudget = budget / 2
		}
		assembled = renderAssembled(a, textBudget)
		budget -= len(assembled)
	}
	blocks := make([]string, 0, len(res.Messages))
	for i, m := range res.Messages {
		block := messageBlock(m)
		if len(block) > budget && i == 0 {
			block = fitText(block, max(budget, 0), "lower maxBytes")
		}
		if len(block) > budget {
			break
		}
		blocks = append(blocks, block)
		budget -= len(block) + 1
	}
	next := res.NextOffset
	if len(blocks) < len(res.Messages) {
		next = offset + len(blocks)
	}

	var b strings.Builder
	fmt.Fprintf(&b, "%s %s: %d messages, %d retained, %d match", res.Kind, field(res.ID), res.Total, res.Retained, res.Matched)
	if len(blocks) > 0 {
		fmt.Fprintf(&b, "; showing %d–%d", offset+1, offset+len(blocks))
	}
	b.WriteString("\n")
	if next > 0 {
		fmt.Fprintf(&b, "nextOffset: %d\n", next)
	}
	b.WriteString(assembled)
	if len(blocks) > 0 {
		b.WriteString("\n# messages\n")
		b.WriteString(captured(strings.Join(blocks, "\n")))
	}
	// 工具调用很多时拼接结果自己就会超出上限，消息页这时一条也放不下，nextOffset 仍指向本页开头。
	return fitText(b.String(), limit, "the assembled tool calls are cut; read the events with offset and assemble none")
}

// messageBlock 是一条消息的两行：#位置 时间 方向 类型 大小，下一行是数据，数据里的换行经 inline 转义。
func messageBlock(m service.AgentStreamMessage) string {
	var b strings.Builder
	kind := joinNonEmpty(" ", m.Type, m.SSEType, eventLabel(m.Event))
	notes := joinNonEmpty(", ", flagText(m.Truncated, "truncated"), flagText(m.Binary, "hex"))
	fmt.Fprintf(&b, "#%d %s %s %s %s", m.Index, m.Time.UTC().Format(time.RFC3339Nano), m.Direction, kind, sizeText(m.Size))
	if notes != "" {
		fmt.Fprintf(&b, " (%s)", notes)
	}
	switch {
	case m.Withheld != "":
		fmt.Fprintf(&b, "\n[withheld: %s]", m.Withheld)
	case m.Data != "":
		b.WriteString("\n" + inline(m.Data))
	}
	return b.String()
}

func eventLabel(event string) string {
	if event == "" {
		return ""
	}
	return "event=" + event
}

func flagText(on bool, text string) string {
	if on {
		return text
	}
	return ""
}

// renderAssembled 先写用量与工具调用，最后写全文；全文超过 textBudget 时截断并说明。
func renderAssembled(a *service.AssembledStream, textBudget int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "\n# assembled (%s)\n", a.Format)
	if a.Partial != "" {
		fmt.Fprintf(&b, "incomplete: %s\n", a.Partial)
	}
	if a.Usage != "" {
		b.WriteString("usage:\n" + captured(truncate(a.Usage, maxToolArgChars)))
	}
	for i, c := range a.ToolCalls {
		fmt.Fprintf(&b, "tool call %d:\n", i+1)
		args := "arguments: " + truncate(c.Arguments, maxToolArgChars)
		b.WriteString(captured(joinNonEmpty("\n", labeled("id", c.ID), labeled("name", c.Name), args)))
	}
	text := a.Text
	if room := textBudget - b.Len() - len(capturedOpen) - len(capturedClose) - 128; len(text) > room {
		cut := max(room, 0)
		for cut > 0 && !utf8.RuneStart(text[cut]) {
			cut--
		}
		fmt.Fprintf(&b, "text (first %d of %d bytes; the events below hold the rest, page with offset):\n", cut, len(a.Text))
		text = text[:cut]
	} else {
		b.WriteString("text:\n")
	}
	b.WriteString(captured(text))
	return b.String()
}

func labeled(label, value string) string {
	if value == "" {
		return ""
	}
	return label + ": " + value
}
