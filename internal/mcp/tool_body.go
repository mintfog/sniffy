// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package mcp

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mintfog/sniffy/internal/service"
)

type bodyInput struct {
	ID         string `json:"id" jsonschema:"session id"`
	Side       string `json:"side" jsonschema:"request or response"`
	Mode       string `json:"mode,omitempty" jsonschema:"text (default), json, shape, grep, hex or image"`
	Offset     int64  `json:"offset,omitempty" jsonschema:"byte offset into the decoded text (text, grep) or the raw body (hex); use nextOffset from the previous call"`
	Limit      int    `json:"limit,omitempty" jsonschema:"bytes to read: text 16384 by default and at most 131072, hex 512 by default and at most 4096"`
	Pointer    string `json:"pointer,omitempty" jsonschema:"JSON Pointer such as /data/items/0 for json and shape modes; empty means the whole document"`
	Pattern    string `json:"pattern,omitempty" jsonschema:"RE2 regular expression for grep mode, matched line by line; prefix (?i) to ignore case"`
	Context    int    `json:"context,omitempty" jsonschema:"grep: lines of context around each match, at most 5"`
	MaxMatches int    `json:"maxMatches,omitempty" jsonschema:"grep: results to return, 20 by default and at most 200; a short line counts once however many matches it holds"`
	Reveal     bool   `json:"reveal,omitempty" jsonschema:"show credentials unredacted; works only when the user has allowed it in Sniffy"`
}

var readBodyTool = &sdk.Tool{
	Name:  "read_body",
	Title: "Read a captured body",
	Description: "Read a request or response body beyond the get_session preview. Modes: text reads the decoded text in chunks (follow nextOffset); " +
		"json prints the value at a JSON Pointer; shape outlines the structure with key names, types and array lengths, the cheapest way into a large JSON body; " +
		"grep finds regex matches with their offsets; hex dumps raw bytes; image returns PNG, JPEG, GIF or WebP up to 1 MiB as an image. " +
		"Credentials are redacted in every mode except hex and image, which refuse bodies that need redaction.",
	InputSchema: bodyInputSchema(),
	Annotations: readOnly(),
	Meta:        sdk.Meta{"anthropic/maxResultSizeChars": maxBodyOutputChars},
}

func bodyInputSchema() *jsonschema.Schema {
	sch := mustSchema[bodyInput]()
	setEnum(sch, "side", service.BodySideRequest, service.BodySideResponse)
	setEnum(sch, "mode", service.BodyModeText, service.BodyModeJSON, service.BodyModeShape, service.BodyModeGrep, service.BodyModeHex, service.BodyModeImage)
	sch.Properties["offset"].Minimum = new(0.0)
	sch.Properties["limit"].Minimum = new(0.0)
	sch.Properties["limit"].Maximum = new(float64(service.BodyTextMaxBytes))
	sch.Properties["context"].Minimum = new(0.0)
	sch.Properties["maxMatches"].Minimum = new(0.0)
	return sch
}

func (s *Server) readBody(ctx context.Context, req *sdk.CallToolRequest, in bodyInput) (*sdk.CallToolResult, any, error) {
	if ask, err := s.checkReveal(req, "read_body", in.Reveal); ask != nil || err != nil {
		return ask, nil, err
	}
	release, err := s.acquireHeavy(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer release()
	res, err := s.svc.ReadAgentBody(in.ID, service.BodyReadRequest{
		Side: in.Side, Mode: in.Mode, Offset: in.Offset, Limit: in.Limit, Pointer: in.Pointer,
		Pattern: in.Pattern, Context: in.Context, MaxMatches: in.MaxMatches, Reveal: in.Reveal,
	})
	if err != nil {
		return nil, nil, err
	}
	if res.Image != nil {
		return &sdk.CallToolResult{Content: []sdk.Content{
			&sdk.TextContent{Text: bodyHeading(in, res)},
			&sdk.ImageContent{Data: res.Image, MIMEType: http.DetectContentType(res.Image)},
		}}, nil, nil
	}
	return textResult(bodyText(in, res)), nil, nil
}

// bodyText 是 read_body 读文本时的输出，正文资源也用它。
func bodyText(in bodyInput, res *service.BodyReadResult) string {
	body := res.Text
	// grep、hex 与 shape 的输出是 Sniffy 逐行写的，最后的换行不属于正文。
	if res.Mode == service.BodyModeGrep || res.Mode == service.BodyModeHex || res.Mode == service.BodyModeShape {
		body = strings.TrimSuffix(body, "\n")
	}
	text := bodyHeading(in, res) + captured(body) + continuation(res)
	return fitText(text, maxBodyOutputChars, "read a smaller limit or a narrower pointer")
}

func bodyHeading(in bodyInput, res *service.BodyReadResult) string {
	parts := []string{res.MIME}
	if res.Charset != "" {
		parts = append(parts, "decoded from "+res.Charset)
	}
	parts = append(parts, sizeText(res.Size))
	if res.Transformed {
		parts = append(parts, "redacted or re-encoded, so offsets refer to the text shown here, not to the raw body")
	}
	if res.Partial {
		parts = append(parts, "incomplete: the upstream connection ended early")
	}
	head := fmt.Sprintf("%s body of %s, mode %s (%s)\n", in.Side, in.ID, res.Mode, joinNonEmpty(", ", parts...))
	switch res.Mode {
	case service.BodyModeText:
		head += fmt.Sprintf("bytes %d to %d of %d\n", res.Offset, res.Offset+int64(len(res.Text)), res.Total)
	case service.BodyModeHex:
		// 转储文本比原始字节长，范围按原始字节给出。
		end := res.Total
		if res.More {
			end = res.NextOffset
		}
		head += fmt.Sprintf("bytes %d to %d of %d\n", res.Offset, end, res.Total)
	case service.BodyModeJSON:
		head += fmt.Sprintf("%d of %d bytes of the pretty-printed value\n", len(res.Text), res.Total)
	case service.BodyModeGrep:
		head += fmt.Sprintf("%d matches from offset %d; each line starts with @offset, : for a match and - for context\n", res.Matches, res.Offset)
	}
	return head
}

func continuation(res *service.BodyReadResult) string {
	if !res.More {
		return ""
	}
	switch res.Mode {
	case service.BodyModeGrep:
		return fmt.Sprintf("more of the body is unsearched or has more matches; call again with offset=%d and the same pattern\n", res.NextOffset)
	case service.BodyModeJSON:
		// json 模式不按偏移续读，只能换一个更小的子树或放大上限。
		return fmt.Sprintf("the value is cut off; use a deeper pointer, mode=shape for its outline, or a larger limit (at most %d)\n", service.BodyTextMaxBytes)
	}
	return fmt.Sprintf("more follows; call again with offset=%d\n", res.NextOffset)
}
