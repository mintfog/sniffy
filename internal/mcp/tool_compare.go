// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package mcp

import (
	"context"
	"fmt"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mintfog/sniffy/internal/service"
)

type compareInput struct {
	A      string `json:"a" jsonschema:"id of the first HTTP session"`
	B      string `json:"b" jsonschema:"id of the second HTTP session"`
	Reveal bool   `json:"reveal,omitempty" jsonschema:"compare credentials unredacted; works only when the user has allowed it in Sniffy"`
}

var compareSessionsTool = &sdk.Tool{
	Name:  "compare_sessions",
	Title: "Compare two HTTP sessions",
	Description: "List what differs between two finished HTTP sessions: method, scheme, host, path and error; query parameters and headers (added, removed, changed; " +
		"header names case-insensitive, every value compared); bodies; and the response status, headers and body. JSON bodies are compared by JSON Pointer, " +
		"other text line by line (at most 200 entries per part), binary bodies and bodies over 256 KiB only as same or different. " +
		"Redacted values compare by fingerprint, so equal placeholders mean equal values. Use it to find why one request works and another fails.",
	InputSchema: mustSchema[compareInput](),
	Annotations: readOnly(),
}

func (s *Server) compareSessions(ctx context.Context, req *sdk.CallToolRequest, in compareInput) (*sdk.CallToolResult, any, error) {
	if ask, err := s.checkReveal(req, "compare_sessions", in.Reveal); ask != nil || err != nil {
		return ask, nil, err
	}
	release, err := s.acquireHeavy(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer release()
	c, err := s.svc.CompareSessions(in.A, in.B, service.AgentDetailOptions{Reveal: in.Reveal})
	if err != nil {
		return nil, nil, err
	}
	head := fmt.Sprintf("A is %s, B is %s.\n", field(in.A), field(in.B))
	return textResult(fitText(head+renderComparison(c), maxOutputChars, "compare fewer parts with get_session or read_body")), nil, nil
}

// renderComparison 把对比写成文本：每部分一个标题，不同之处包在不可信标记里，相同的部分只写一行。
func renderComparison(c *service.SessionComparison) string {
	var b strings.Builder
	writePart(&b, "request", c.Request)
	switch {
	case c.Response != nil:
		writePart(&b, "response", *c.Response)
	case c.ResponseNote != "":
		fmt.Fprintf(&b, "\n# response\n%s\n", c.ResponseNote)
	}
	return b.String()
}

func writePart(b *strings.Builder, side string, p service.PartComparison) {
	lineTitle := map[string]string{"request": "request line", "response": "response status"}[side]
	writeChanges(b, lineTitle, p.Line, 0)
	if side == "request" {
		writeChanges(b, "request query", p.Query, p.QueryMore)
	}
	writeChanges(b, side+" headers", p.Headers, p.HeadersMore)
	writeBodyComparison(b, side, p.Body)
}

func writeChanges(b *strings.Builder, title string, changes []service.FieldChange, more int) {
	if len(changes) == 0 && more == 0 {
		fmt.Fprintf(b, "\n# %s: same\n", title)
		return
	}
	fmt.Fprintf(b, "\n# %s: %d differences\n", title, len(changes)+more)
	b.WriteString(captured(changeLines(changes)))
	if more > 0 {
		fmt.Fprintf(b, "(%d more not shown)\n", more)
	}
}

// changeLines 每项一行：~ 是两侧都有但不同，- 是只有 A 有，+ 是只有 B 有。
func changeLines(changes []service.FieldChange) string {
	var b strings.Builder
	for _, c := range changes {
		switch c.Change {
		case service.ChangeChanged:
			fmt.Fprintf(&b, "~ %s: %s → %s\n", c.Name, oneLine(c.A), oneLine(c.B))
		case service.ChangeRemoved:
			fmt.Fprintf(&b, "- %s: %s\n", c.Name, oneLine(c.A))
		case service.ChangeAdded:
			fmt.Fprintf(&b, "+ %s: %s\n", c.Name, oneLine(c.B))
		}
	}
	return strings.TrimSuffix(b.String(), "\n")
}

// oneLine 截短值并转义换行，每项不同之处只占一行。
func oneLine(s string) string { return inline(truncate(s, maxHeaderLineChars)) }

func writeBodyComparison(b *strings.Builder, side string, body *service.BodyComparison) {
	title := side + " body"
	switch {
	case body == nil:
		fmt.Fprintf(b, "\n# %s: neither has one\n", title)
		return
	case body.Same:
		fmt.Fprintf(b, "\n# %s: same (%s)\n", title, sizeText(body.SizeA))
		return
	}
	fmt.Fprintf(b, "\n# %s: differs (A %s, B %s)\n", title, sizeText(body.SizeA), sizeText(body.SizeB))
	if body.Note != "" {
		b.WriteString(inline(body.Note) + "\n")
	}
	switch {
	case len(body.Changes) > 0:
		b.WriteString("compared as JSON by JSON Pointer\n")
		b.WriteString(captured(changeLines(body.Changes)))
	case len(body.Lines) > 0:
		b.WriteString("line diff: -N is line N of A, +N is line N of B\n")
		b.WriteString(captured(strings.Join(body.Lines, "\n")))
	}
	if body.More > 0 {
		fmt.Fprintf(b, "(%d more not shown)\n", body.More)
	}
}
