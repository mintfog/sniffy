// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package mcp

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mintfog/sniffy/internal/service"
)

type sessionInput struct {
	ID           string `json:"id" jsonschema:"session id from search_sessions"`
	BodyMaxBytes int    `json:"bodyMaxBytes,omitempty" jsonschema:"body preview per side in bytes, default 4096, at most 65536"`
	Reveal       bool   `json:"reveal,omitempty" jsonschema:"show credentials unredacted; works only when the user has allowed it in Sniffy"`
}

var getSessionTool = &sdk.Tool{
	Name:  "get_session",
	Title: "Show a captured HTTP session",
	Description: "Show one HTTP session: request line, status, timing, process, the rules and plugins that ran, headers in wire order (long ones cut) and a preview of each body " +
		"(4 KiB per side by default, decoded to UTF-8, complete JSON pretty-printed when it fits). Credentials are redacted. " +
		"Use read_body to read the rest of a body. Sessions still in progress show only the request line and headers published so far.",
	InputSchema: sessionInputSchema(),
	Annotations: readOnly(),
	Meta:        sdk.Meta{"anthropic/maxResultSizeChars": maxBodyOutputChars},
}

func sessionInputSchema() *jsonschema.Schema {
	sch := mustSchema[sessionInput]()
	sch.Properties["bodyMaxBytes"].Minimum = new(0.0)
	sch.Properties["bodyMaxBytes"].Maximum = new(float64(service.AgentBodyMaxBytes))
	return sch
}

func (s *Server) getSession(_ context.Context, req *sdk.CallToolRequest, in sessionInput) (*sdk.CallToolResult, any, error) {
	if ask, err := s.checkReveal(req, "get_session", in.Reveal); ask != nil || err != nil {
		return ask, nil, err
	}
	text, err := s.sessionText(in)
	if err != nil {
		return nil, nil, err
	}
	return textResult(text), nil, nil
}

// sessionText 是 get_session 的输出，会话资源也用它。
func (s *Server) sessionText(in sessionInput) (string, error) {
	d, err := s.svc.AgentSession(in.ID, service.AgentDetailOptions{BodyMaxBytes: in.BodyMaxBytes, Reveal: in.Reveal})
	if err != nil {
		return "", err
	}
	// 输出上限只在显式要更大的正文预览时放宽。
	limit, hint := maxOutputChars, fmt.Sprintf("read the bodies with read_body; a bodyMaxBytes above %d raises the limit to %d", service.AgentBodyDefaultBytes, maxBodyOutputChars)
	if in.BodyMaxBytes > service.AgentBodyDefaultBytes {
		limit, hint = maxBodyOutputChars, "lower bodyMaxBytes or read the bodies with read_body"
	}
	return fitText(renderSession(d, bodiesStored), limit, hint), nil
}

// renderSession 把会话详情写成紧凑的文本。抓到的头部与正文包在不可信标记里，标记外的单个字段经 inline 转义。
// bodyAccess 说明 read_body 能不能读这条会话的正文：存储里的能读，断点暂停中的还不能。
type bodyAccess bool

const (
	bodiesStored   bodyAccess = true
	bodiesInFlight bodyAccess = false
)

func renderSession(d *service.AgentSession, access bodyAccess) string {
	var b strings.Builder
	url := inline(truncate(d.URL, maxDetailURLChars))
	b.WriteString(joinNonEmpty(" ", field(d.Method), url, field(d.Proto)) + "\n")
	if len(d.URL) > maxDetailURLChars {
		fmt.Fprintf(&b, "(the URL is cut at %d of its %d bytes)\n", maxDetailURLChars, len(d.URL))
	}
	if r := d.Response; r != nil {
		fmt.Fprintf(&b, "→ %s\n", joinNonEmpty(" · ", statusLine(r), durationText(d.DurationMs), bodySizeText(r.Body)))
	}
	fmt.Fprintf(&b, "id: %s · %s · %s\n", d.ID, d.RequestAt.UTC().Format(time.RFC3339Nano), sessionState(d))
	if facts := sessionFacts(d); facts != "" {
		b.WriteString(facts + "\n")
	}
	if d.Error != "" {
		fmt.Fprintf(&b, "error: %s\n", inline(truncate(d.Error, maxErrorChars)))
	}
	writeMessage(&b, service.BodySideRequest, d.Request, access)
	if r := d.Response; r != nil {
		writeMessage(&b, service.BodySideResponse, r.AgentMessage, access)
		if len(r.Trailers) > 0 {
			b.WriteString("\n# response trailers\n")
			writeHeaders(&b, r.Trailers)
		}
	}
	return b.String()
}

func statusLine(r *service.AgentResponse) string {
	text := r.StatusText
	if text == "" {
		text = http.StatusText(r.Status)
	}
	return joinNonEmpty(" ", strconv.Itoa(r.Status), field(text))
}

func durationText(ms int64) string {
	if ms <= 0 {
		return ""
	}
	return fmt.Sprintf("%d ms", ms)
}

func bodySizeText(body *service.AgentBody) string {
	if body == nil {
		return ""
	}
	return joinNonEmpty(" · ", sizeText(body.Size), body.MIME)
}

func sessionState(d *service.AgentSession) string {
	if d.Pending {
		return "in progress"
	}
	if len(d.Flags) == 0 {
		return "completed"
	}
	return strings.Join(d.Flags, ", ")
}

// sessionFacts 是进程、客户端地址、命中的规则与插件、业务状态码。
func sessionFacts(d *service.AgentSession) string {
	var parts []string
	if p := d.Process; p != nil {
		proc := "process: " + field(p.Name)
		if p.PID != 0 {
			proc += fmt.Sprintf(" (pid %d)", p.PID)
		}
		parts = append(parts, proc)
	}
	if d.ClientIP != "" {
		parts = append(parts, "client: "+field(d.ClientIP))
	}
	if len(d.Executions) > 0 {
		ran := make([]string, len(d.Executions))
		for i, e := range d.Executions {
			ran[i] = fmt.Sprintf("%s %s (%s)", e.Kind, field(e.Name), e.Phase)
		}
		parts = append(parts, "ran: "+strings.Join(ran, ", "))
	}
	if biz := d.Biz; biz != nil {
		state := "ok"
		if biz.Failed {
			state = "failed"
		}
		parts = append(parts, fmt.Sprintf("business status: %s %s", field(biz.Code), state))
	}
	return strings.Join(parts, " · ")
}

func writeMessage(b *strings.Builder, side string, m service.AgentMessage, access bodyAccess) {
	title := side + " headers"
	if m.HeadersFirstValueOnly {
		title += " (first value of each header; the session is still in progress)"
	}
	fmt.Fprintf(b, "\n# %s\n", title)
	if len(m.Headers) == 0 {
		b.WriteString("none\n")
	} else {
		writeHeaders(b, m.Headers)
	}
	if m.Body != nil {
		writeBody(b, side, m.Body, access)
	}
}

// writeHeaders 写出一组头部，每行至多 maxHeaderLineChars、整组至多 maxHeaderChars 字符：头部没有别的工具能续读，
// 超出的只报条数，后面的正文预览与续读提示才不会被挤掉。
func writeHeaders(b *strings.Builder, headers []service.AgentHeader) {
	lines := make([]string, 0, len(headers))
	size := 0
	for _, h := range headers {
		line := truncate(h.Name+": "+h.Value, maxHeaderLineChars)
		if size+len(line) > maxHeaderChars {
			break
		}
		lines = append(lines, line)
		size += len(line) + 1
	}
	b.WriteString(captured(strings.Join(lines, "\n")))
	if rest := len(headers) - len(lines); rest > 0 {
		fmt.Fprintf(b, "%d more headers not shown (headers are limited to %d characters per block)\n", rest, maxHeaderChars)
	}
}

// field 渲染标记外的短字段：截短后经 inline 转义。
func field(s string) string {
	return inline(truncate(s, maxFieldChars))
}

func writeBody(b *strings.Builder, side string, body *service.AgentBody, access bodyAccess) {
	desc := []string{body.MIME}
	if body.Charset != "" {
		desc = append(desc, "decoded from "+body.Charset)
	}
	desc = append(desc, sizeText(body.Size))
	if body.Pretty {
		desc = append(desc, "pretty-printed")
	}
	if body.Partial {
		desc = append(desc, "incomplete: the upstream connection ended early")
	}
	fmt.Fprintf(b, "\n# %s body (%s)\n", side, joinNonEmpty(", ", desc...))
	switch {
	case body.Withheld != "":
		fmt.Fprintf(b, "not shown: %s\n", body.Withheld)
	case body.Binary && access == bodiesInFlight:
		b.WriteString("binary; read_body can read it after the flow finishes\n")
	case body.Binary:
		fmt.Fprintf(b, "binary; read it with read_body side=%s mode=hex, or mode=image for PNG, JPEG, GIF and WebP\n", side)
	case body.Size == 0:
		b.WriteString("empty\n")
	default:
		b.WriteString(captured(body.Text))
		switch {
		case body.More && access == bodiesInFlight:
			b.WriteString("preview only; raise bodyMaxBytes to see more while it is paused, or read_body after the flow finishes\n")
		case body.More:
			fmt.Fprintf(b, "preview only; read_body side=%s offset=%d continues\n", side, body.NextOffset)
		}
	}
}
