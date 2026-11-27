// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package service

import (
	"bytes"
	"fmt"
	"net/http"
	"strings"
)

// read_body 的模式。
const (
	BodyModeText  = "text"
	BodyModeJSON  = "json"
	BodyModeShape = "shape"
	BodyModeGrep  = "grep"
	BodyModeHex   = "hex"
	BodyModeImage = "image"
)

const (
	// BodyTextDefaultBytes 与 BodyTextMaxBytes 是文本模式与 JSON 子树一次返回的长度。
	BodyTextDefaultBytes = 16 << 10
	BodyTextMaxBytes     = 128 << 10
	// BodyHexDefaultBytes 与 BodyHexMaxBytes 是十六进制模式一次返回的字节数。
	BodyHexDefaultBytes = 512
	BodyHexMaxBytes     = 4 << 10
	// BodyImageMaxBytes 是图片模式能返回的图片大小上限。
	BodyImageMaxBytes = 1 << 20
)

// BodyReadRequest.Side 的取值。
const (
	BodySideRequest  = "request"
	BodySideResponse = "response"
)

// BodyReadRequest 是一次按需读取正文的参数。
type BodyReadRequest struct {
	Side string
	Mode string
	// Offset 用于 text、grep 与 hex：text 与 grep 按 UTF-8 文本计，hex 按原始字节计。
	// Limit 用于 text、json 与 hex，为 0 时取各模式的默认值；grep 的输出量由 MaxMatches 决定。
	Offset int64
	Limit  int
	// Pointer 是 json 模式的 RFC 6901 JSON Pointer，空串表示整个文档；shape 模式从这里开始描述。
	Pointer string
	// Pattern、Context 与 MaxMatches 用于 grep；MaxMatches 是结果条数，有多个匹配的短行算一条。
	Pattern    string
	Context    int
	MaxMatches int
	Fields     []string
	Reveal     bool
}

// BodyReadResult 是一次读取的结果。
type BodyReadResult struct {
	MIME    string `json:"mime"`
	Charset string `json:"charset,omitempty"`
	Size    int64  `json:"size"`
	Mode    string `json:"mode"`
	Text    string `json:"text,omitempty"`
	// Offset 是本块实际的起点，Total 是偏移所在空间的总长度。
	Offset int64 `json:"offset"`
	Total  int64 `json:"total"`
	// More 为真时还有后续，NextOffset 是下一次的 offset。
	More       bool  `json:"more,omitempty"`
	NextOffset int64 `json:"nextOffset,omitempty"`
	// Transformed 为真时文本经过转码或脱敏，偏移与原始字节不对应。
	Transformed bool `json:"transformed,omitempty"`
	// Matches 是 grep 给出的匹配数。
	Matches int    `json:"matches,omitempty"`
	Image   []byte `json:"-"`
	Partial bool   `json:"partial,omitempty"`
}

// ReadAgentBody 按模式读取会话一侧的正文。进行中的会话正文仍在改写，不可读取。
func (s *Service) ReadAgentBody(id string, req BodyReadRequest) (*BodyReadResult, error) {
	f, _, pending, ok := s.sessions.stableView(id)
	if !ok {
		return nil, s.missingSession(id)
	}
	if pending {
		return nil, agentErrorf("session is still in progress; read its body after it completes")
	}
	var b *agentBody
	switch {
	case req.Side == BodySideRequest && f.Request != nil:
		b = requestBody(f).cacheTexts(s.agentTexts, f, req.Side)
	case req.Side == BodySideResponse && f.Response != nil:
		b = responseBody(f.Response).cacheTexts(s.agentTexts, f, req.Side)
	case req.Side != BodySideRequest && req.Side != BodySideResponse:
		return nil, agentErrorf("side must be request or response")
	default:
		return nil, agentErrorf("session has no %s", req.Side)
	}
	if b.size == 0 {
		return nil, agentErrorf("the %s body is empty", req.Side)
	}
	info, err := classifyBody(b)
	if err != nil {
		return nil, err
	}
	res := &BodyReadResult{MIME: info.mime, Size: b.size, Mode: req.Mode, Partial: b.truncated}
	if info.enc != nil {
		res.Charset = info.charset
	}
	r := NewAgentRedactor(req.Fields, req.Reveal)
	switch req.Mode {
	case BodyModeText, "":
		res.Mode = BodyModeText
		err = readText(res, b, info, r, req)
	case BodyModeJSON, BodyModeShape:
		err = readJSON(res, b, info, r, req)
	case BodyModeGrep:
		err = readGrep(res, b, info, r, req)
	case BodyModeHex:
		err = readHex(res, b, info, r, req)
	case BodyModeImage:
		err = readImage(res, b, info, r)
	default:
		err = agentErrorf("unknown mode %q; use text, json, shape, grep, hex or image", req.Mode)
	}
	if err != nil {
		return nil, err
	}
	return res, nil
}

func limitOr(n, def, max int) int {
	if n <= 0 {
		return def
	}
	return min(n, max)
}

func readText(res *BodyReadResult, b *agentBody, info bodyInfo, r *AgentRedactor, req BodyReadRequest) error {
	src, err := b.openText(info, r)
	if err != nil {
		return err
	}
	defer src.close()
	if req.Offset < 0 || req.Offset > src.size {
		return agentErrorf("offset %d is outside the text, which is %d bytes", req.Offset, src.size)
	}
	text, start, next, err := src.readChunk(req.Offset, limitOr(req.Limit, BodyTextDefaultBytes, BodyTextMaxBytes))
	if err != nil {
		return err
	}
	res.Text, res.Offset, res.Total, res.Transformed = text, start, src.size, src.transformed
	if next < src.size {
		res.More, res.NextOffset = true, next
	}
	return nil
}

func readJSON(res *BodyReadResult, b *agentBody, info bodyInfo, r *AgentRedactor, req BodyReadRequest) error {
	if !info.json {
		return agentErrorf("body is %s, not JSON; use text or grep mode", info.mime)
	}
	doc, err := wholeText(b, info, r)
	if err != nil {
		return err
	}
	value, err := jsonPointer(doc, req.Pointer)
	if err != nil {
		return err
	}
	res.Transformed = r.z != nil || info.enc != nil
	if req.Mode == BodyModeShape {
		res.Text, err = jsonShape(value)
		return err
	}
	var pretty bytes.Buffer
	if err := jsonIndent(&pretty, value); err != nil {
		return agentErrorf("body is not valid JSON: %v; use text mode", err)
	}
	limit := limitOr(req.Limit, BodyTextDefaultBytes, BodyTextMaxBytes)
	text := pretty.Bytes()
	res.Total = int64(len(text))
	if len(text) > limit {
		text = trimIncompleteRune(text[:limit])
		res.More = true
	}
	res.Text = string(text)
	return nil
}

// wholeText 返回整段正文的 UTF-8 文本，JSON Pointer 与结构视图都要完整解析。
func wholeText(b *agentBody, info bodyInfo, r *AgentRedactor) ([]byte, error) {
	src, err := b.openText(info, r)
	if err != nil {
		return nil, err
	}
	defer src.close()
	if src.size > maxSanitizeBodyBytes {
		return nil, agentErrorf("body is %d bytes; json and shape modes parse at most %d bytes, use grep or text mode", src.size, maxSanitizeBodyBytes)
	}
	text, _, _, err := src.readChunk(0, int(src.size))
	// 不转码也不脱敏的正文是原始字节，BOM 还在开头。
	return bytes.TrimPrefix([]byte(text), []byte(byteOrderMark)), err
}

// rawBytesHidden 在正文按字段脱敏时拒绝给出原始字节：hex 与 image 模式绕不过脱敏。拒绝时指向能读脱敏文本的模式；
// 没法脱敏、整段扣下的正文（multipart、解析不了的、过大的）没有这样的模式，说明它被扣下。
func rawBytesHidden(b *agentBody, info bodyInfo, r *AgentRedactor) error {
	if info.class != bodyStructured || r.z == nil {
		return nil
	}
	src, err := b.openText(info, r)
	if err != nil {
		return agentErrorf("%v; hex and image modes don't show its raw bytes either", err)
	}
	src.close()
	modes := "text or grep"
	if info.json {
		modes = "text or json"
	}
	return agentErrorf("body is %s, which is redacted field by field; raw bytes are not shown, use %s mode", info.mime, modes)
}

func readHex(res *BodyReadResult, b *agentBody, info bodyInfo, r *AgentRedactor, req BodyReadRequest) error {
	if err := rawBytesHidden(b, info, r); err != nil {
		return err
	}
	if req.Offset < 0 || req.Offset > b.size {
		return agentErrorf("offset %d is outside the body, which is %d bytes", req.Offset, b.size)
	}
	raw, err := b.readRange(req.Offset, limitOr(req.Limit, BodyHexDefaultBytes, BodyHexMaxBytes))
	if err != nil {
		return err
	}
	res.Text, res.Offset, res.Total = hexDump(raw, req.Offset), req.Offset, b.size
	if next := req.Offset + int64(len(raw)); next < b.size {
		res.More, res.NextOffset = true, next
	}
	return nil
}

// hexDump 输出 hexdump -C 风格的行，行首偏移从 base 起算。
func hexDump(raw []byte, base int64) string {
	var sb strings.Builder
	for i := 0; i < len(raw); i += 16 {
		line := raw[i:min(i+16, len(raw))]
		fmt.Fprintf(&sb, "%08x  % -48x |", base+int64(i), line)
		for _, c := range line {
			if c < 0x20 || c > 0x7e {
				c = '.'
			}
			sb.WriteByte(c)
		}
		sb.WriteString("|\n")
	}
	return sb.String()
}

// 图片模式支持的格式，按 http.DetectContentType 的嗅探结果判断，不信 Content-Type。
var agentImageTypes = map[string]bool{
	"image/png": true, "image/jpeg": true, "image/gif": true, "image/webp": true,
}

func readImage(res *BodyReadResult, b *agentBody, info bodyInfo, r *AgentRedactor) error {
	if err := rawBytesHidden(b, info, r); err != nil {
		return err
	}
	if b.size > BodyImageMaxBytes {
		return agentErrorf("body is %d bytes; image mode returns images up to %d bytes", b.size, BodyImageMaxBytes)
	}
	raw, err := b.readAll()
	if err != nil {
		return err
	}
	kind := http.DetectContentType(raw)
	if !agentImageTypes[kind] {
		return agentErrorf("body is not a PNG, JPEG, GIF or WebP image (sniffed %s); use hex mode", kind)
	}
	res.MIME, res.Image, res.Total = kind, raw, b.size
	return nil
}
