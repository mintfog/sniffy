// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package service

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/mintfog/sniffy/internal/flow"
)

const (
	// AgentBodyDefaultBytes 是会话详情里每侧正文的默认长度。
	AgentBodyDefaultBytes = 4 << 10
	// AgentBodyMaxBytes 是会话详情里每侧正文可要求的最大长度。
	AgentBodyMaxBytes = 64 << 10
)

// AgentDetailOptions 控制面向 Agent 的会话详情。
type AgentDetailOptions struct {
	// BodyMaxBytes 是每侧正文的长度上限，0 取 AgentBodyDefaultBytes，超过 AgentBodyMaxBytes 时取上限。
	BodyMaxBytes int
	// Fields 是追加的敏感字段名，规则同 SanitizeOptions.Fields。
	Fields []string
	// Reveal 为真时不脱敏，由调用方确认用户已允许读取凭据原文。
	Reveal bool
}

// AgentSession 是面向 Agent 的 HTTP 会话详情：头部保留线上顺序与全部值，正文转成 UTF-8，
// 凭据按 HAR 导出的规则替换为带指纹的占位文本。
type AgentSession struct {
	ID string `json:"id"`
	// Pending 为真时会话仍在进行，只有已发布快照里的请求行与头部。
	Pending    bool             `json:"pending,omitempty"`
	Protocol   string           `json:"protocol"`
	Method     string           `json:"method"`
	URL        string           `json:"url"`
	Proto      string           `json:"proto,omitempty"`
	RequestAt  time.Time        `json:"requestAt"`
	DurationMs int64            `json:"durationMs,omitempty"`
	ClientIP   string           `json:"clientIp,omitempty"`
	Process    *AgentProcess    `json:"process,omitempty"`
	Flags      []string         `json:"flags,omitempty"`
	Executions []flow.Execution `json:"executions,omitempty"`
	Biz        *flow.BizStatus  `json:"biz,omitempty"`
	Error      string           `json:"error,omitempty"`
	Request    AgentMessage     `json:"request"`
	Response   *AgentResponse   `json:"response,omitempty"`
}

// AgentProcess 是发起请求的进程。
type AgentProcess struct {
	Name string `json:"name"`
	PID  uint32 `json:"pid,omitempty"`
	Path string `json:"path,omitempty"`
}

// AgentResponse 是响应的状态行、头部与正文。
type AgentResponse struct {
	Status     int    `json:"status"`
	StatusText string `json:"statusText,omitempty"`
	Proto      string `json:"proto,omitempty"`
	AgentMessage
	Trailers []AgentHeader `json:"trailers,omitempty"`
}

// AgentMessage 是一侧的头部与正文。
type AgentMessage struct {
	Headers []AgentHeader `json:"headers,omitempty"`
	// HeadersFirstValueOnly 为真时每个头只有首值（进行中会话的快照）。
	HeadersFirstValueOnly bool       `json:"headersFirstValueOnly,omitempty"`
	Body                  *AgentBody `json:"body,omitempty"`
}

// AgentHeader 是一个头部值。值里不是 UTF-8 的字节写成 \xNN。
type AgentHeader struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// AgentBody 是一侧正文的预览。
type AgentBody struct {
	MIME string `json:"mime"`
	// Charset 是转码前的字符集，正文本就是 UTF-8 时为空。
	Charset string `json:"charset,omitempty"`
	// Size 是 identity 字节数；没留副本的正文（透传的压缩响应、只带大小的 HAR 导入）是线上字节数。
	Size int64  `json:"size"`
	Text string `json:"text,omitempty"`
	// Pretty 为真时 Text 是格式化后的完整 JSON。
	Pretty bool `json:"pretty,omitempty"`
	// More 为真时 Text 只是开头一段，NextOffset 是 read_body 文本模式续读的偏移。
	More       bool  `json:"more,omitempty"`
	NextOffset int64 `json:"nextOffset,omitempty"`
	// Partial 为真时上游中途断流，正文本身不完整。
	Partial bool `json:"partial,omitempty"`
	Binary  bool `json:"binary,omitempty"`
	// Withheld 是正文存在却没有给出文本的原因。
	Withheld string `json:"withheld,omitempty"`
}

// AgentSession 返回面向 Agent 的会话详情。
func (s *Service) AgentSession(id string, opts AgentDetailOptions) (*AgentSession, error) {
	f, p, pending, ok := s.sessions.stableView(id)
	if !ok {
		return nil, s.missingSession(id)
	}
	r := NewAgentRedactor(opts.Fields, opts.Reveal)
	var out *AgentSession
	if pending {
		out = agentSessionFromSnapshot(f, p.snapshot, r)
	} else {
		out = s.agentSessionFromFlow(f, r, clampBodyBytes(opts.BodyMaxBytes))
	}
	return withAgentProcess(out, f), nil
}

// AgentFlow 是不在存储里的 flow 的会话详情，例如断点暂停中的快照；脱敏与正文预览同 AgentSession。
func (s *Service) AgentFlow(f *flow.Flow, opts AgentDetailOptions) *AgentSession {
	out := s.agentSessionFromFlow(f, NewAgentRedactor(opts.Fields, opts.Reveal), clampBodyBytes(opts.BodyMaxBytes))
	return withAgentProcess(out, f)
}

func withAgentProcess(out *AgentSession, f *flow.Flow) *AgentSession {
	if p := f.Process(); p != nil {
		out.Process = &AgentProcess{Name: p.Name, PID: p.PID, Path: p.Path}
	}
	return out
}

func clampBodyBytes(n int) int {
	if n <= 0 {
		return AgentBodyDefaultBytes
	}
	return min(n, AgentBodyMaxBytes)
}

func (s *Service) agentSessionFromFlow(f *flow.Flow, r *AgentRedactor, limit int) *AgentSession {
	v := newHTTPViewFromFlow(f)
	out := agentSessionHead(v, r)
	if req := f.Request; req != nil {
		out.Request = AgentMessage{
			Headers: redactHeaders(flow.OrderedRequestHeaders(req), r),
			Body:    previewAgentBody(requestBody(f).cacheTexts(s.agentTexts, f, BodySideRequest), r, limit),
		}
	}
	if res := f.Response; res != nil {
		out.Response = &AgentResponse{
			Status:     res.Status,
			StatusText: reasonPhrase(res.Status, res.StatusText),
			Proto:      res.Proto,
			AgentMessage: AgentMessage{
				Headers: redactHeaders(flow.OrderedResponseHeaders(res), r),
				Body:    previewAgentBody(responseBody(res).cacheTexts(s.agentTexts, f, BodySideResponse), r, limit),
			},
			Trailers: redactHeaders(sortedHeaderPairs(res.Trailer), r),
		}
	}
	return out
}

// reasonPhrase 返回状态行里状态码之后的原因短语：抓到的状态文本取自 net/http，形如 "404 Not Found"，
// 导入的 HAR 只有 "Not Found"。
func reasonPhrase(status int, text string) string {
	if rest, ok := strings.CutPrefix(text, strconv.Itoa(status)); ok && (rest == "" || rest[0] == ' ') {
		return strings.TrimSpace(rest)
	}
	return text
}

// agentSessionFromSnapshot 只用已发布快照：转发 goroutine 仍在改写 Flow 的头部与正文。
// 快照里每个头只有首值。
func agentSessionFromSnapshot(f *flow.Flow, d HTTPSessionDTO, r *AgentRedactor) *AgentSession {
	out := agentSessionHead(newHTTPViewFromSnapshot(f, d), r)
	out.Request = AgentMessage{
		Headers:               redactHeaders(snapshotHeaders(d.Request.Headers, d.Request.HeadersB64), r),
		HeadersFirstValueOnly: true,
	}
	if res := d.Response; res != nil {
		out.Response = &AgentResponse{
			Status:     res.Status,
			StatusText: reasonPhrase(res.Status, res.StatusText),
			Proto:      res.HTTPVersion,
			AgentMessage: AgentMessage{
				Headers:               redactHeaders(snapshotHeaders(res.Headers, res.HeadersB64), r),
				HeadersFirstValueOnly: true,
			},
		}
	}
	return out
}

// agentSessionHead 填入与正文无关的字段，与会话查询的结果行同源。
func agentSessionHead(v *httpView, r *AgentRedactor) *AgentSession {
	return &AgentSession{
		ID:         v.id,
		Pending:    v.pending,
		Protocol:   v.protocol,
		Method:     v.method,
		URL:        r.URL(v.rawURL),
		Proto:      v.reqProto,
		RequestAt:  v.at,
		DurationMs: v.durationMs,
		ClientIP:   v.clientIP,
		Flags:      v.flags(),
		Executions: append([]flow.Execution(nil), v.executions...),
		Biz:        v.biz,
		Error:      r.ErrorText(agentErrorText(v.errText, v.blocked), v.rawURL),
	}
}

// agentErrorTexts 是 Flow.Error 里由 Sniffy 写的说明对应的英文。
var agentErrorTexts = [][2]string{
	{flow.ErrTextReadRequestBody, "reading the request body failed: "},
	{flow.ErrTextResponseIncomplete, "reading the response body failed, so it is incomplete: "},
	{flow.ErrTextTLSHandshake, "TLS handshake failed: "},
	{flow.ErrTextSelfRequest, "the request was sent to Sniffy's own proxy port; set this address as the proxy instead"},
	{flow.ErrTextRequestTimeout, "the request timed out; the response body is incomplete"},
	{flow.ErrTextStopped, "the request was stopped; the response body is incomplete"},
	{flow.ErrTextBodyNotKept, "the original request body was streamed through without being kept, so the request can't be resent"},
}

// agentErrorReasons 换掉 Go 错误中间包着的说明。
var agentErrorReasons = strings.NewReplacer(flow.ErrTextProxyLoop,
	"refused to connect to Sniffy's own proxy port; set this address as the proxy instead",
	flow.ErrTextOwnPort, "refused to connect to one of Sniffy's own listening ports, which send_request can't reach",
	flow.ErrTextOwnToken, "refused to send Sniffy's own API token, which send_request can't use")

// untranslatedErrorLabel 是没有翻译的中文错误前面的说明。
const untranslatedErrorLabel = "untranslated error text, which may quote the server, the OS or an imported file: "

// agentErrorText 把 Sniffy 写的常见说明换成英文，Go 错误原文不变。出错的会话里剩下的中文可能是 Sniffy 写的少见说明，
// 也可能引用了上游的响应、本地化的系统错误或导入文件，只标明它没有翻译、不替它认定来源；
// 被拦截的会话的原因由规则或插件的作者写，原样给出。
func agentErrorText(text string, blocked bool) string {
	for _, t := range agentErrorTexts {
		if rest, ok := strings.CutPrefix(text, t[0]); ok {
			text = t[1] + rest
			break
		}
	}
	text = agentErrorReasons.Replace(text)
	if !blocked && strings.ContainsFunc(text, func(r rune) bool { return unicode.Is(unicode.Han, r) }) {
		text = untranslatedErrorLabel + text
	}
	return text
}

func redactHeaders(pairs [][2]string, r *AgentRedactor) []AgentHeader {
	if len(pairs) == 0 {
		return nil
	}
	out := make([]AgentHeader, len(pairs))
	for i, p := range pairs {
		out[i] = AgentHeader{Name: p[0], Value: escapeInvalidUTF8(r.Header(p[0], p[1]))}
	}
	return out
}

// snapshotHeaders 还原快照里的头部：值含非 UTF-8 字节时以 headersB64 里的原始字节为准。
func snapshotHeaders(headers, headersB64 map[string]string) [][2]string {
	pairs := make([][2]string, 0, len(headers))
	for name, value := range headers {
		if raw, err := base64.StdEncoding.DecodeString(headersB64[name]); err == nil && len(raw) > 0 {
			value = string(raw)
		}
		pairs = append(pairs, [2]string{name, value})
	}
	sort.Slice(pairs, func(i, j int) bool { return pairs[i][0] < pairs[j][0] })
	return pairs
}

// sortedHeaderPairs 按名字排序展开多值头，用于没有线上顺序的尾部。
func sortedHeaderPairs(h map[string][]string) [][2]string {
	names := make([]string, 0, len(h))
	for name := range h {
		names = append(names, name)
	}
	sort.Strings(names)
	var out [][2]string
	for _, name := range names {
		for _, v := range h[name] {
			out = append(out, [2]string{name, v})
		}
	}
	return out
}

// escapeInvalidUTF8 把不是 UTF-8 的字节写成 \xNN，避免序列化成 U+FFFD 后丢失原值。
func escapeInvalidUTF8(s string) string {
	if utf8.ValidString(s) {
		return s
	}
	var b bytes.Buffer
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			fmt.Fprintf(&b, `\x%02x`, s[i])
		} else {
			b.WriteString(s[i : i+size])
		}
		i += size
	}
	return b.String()
}

// previewAgentBody 返回正文开头至多 limit 字节的文本。读取失败的原因写进 Withheld，详情的其余部分照常返回。
func previewAgentBody(b *agentBody, r *AgentRedactor, limit int) *AgentBody {
	if b.size == 0 {
		return nil
	}
	info, err := classifyBody(b)
	if err != nil {
		return &AgentBody{Size: b.size, Partial: b.truncated, Withheld: err.Error()}
	}
	out := &AgentBody{MIME: info.mime, Size: b.size, Partial: b.truncated}
	if info.enc != nil {
		out.Charset = info.charset
	}
	if info.class == bodyBinary {
		out.Binary = true
		return out
	}
	src, err := b.openText(info, r)
	if err != nil {
		out.Withheld = err.Error()
		return out
	}
	defer src.close()
	if info.json && src.size <= int64(limit) && fillPrettyJSON(out, src, limit) {
		return out
	}
	text, _, next, err := src.readChunk(0, limit)
	if err != nil {
		out.Withheld = err.Error()
		return out
	}
	out.Text = text
	if next < src.size {
		out.More, out.NextOffset = true, next
	}
	return out
}

// fillPrettyJSON 在格式化后的完整 JSON 不超过 limit 时写入 out。
func fillPrettyJSON(out *AgentBody, src *textSource, limit int) bool {
	raw := make([]byte, src.size)
	if _, err := src.r.ReadAt(raw, 0); err != nil && !errors.Is(err, io.EOF) {
		return false
	}
	var pretty bytes.Buffer
	if json.Indent(&pretty, bytes.TrimPrefix(raw, []byte(byteOrderMark)), "", "  ") != nil || pretty.Len() > limit {
		return false
	}
	out.Text, out.Pretty = pretty.String(), true
	return true
}
