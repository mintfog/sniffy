// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package service

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"os"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/htmlindex"
	"golang.org/x/text/encoding/unicode"
	"golang.org/x/text/transform"

	"github.com/mintfog/sniffy/internal/flow"
)

// AgentError 是面向 Agent 的读取失败原因，文案写明改法。
type AgentError struct{ msg string }

func (e *AgentError) Error() string { return e.msg }

func agentErrorf(format string, args ...any) error {
	return &AgentError{msg: fmt.Sprintf(format, args...)}
}

// errSessionGone 对应会话已被淘汰、清空或删除。
var errSessionGone = agentErrorf("session not found; it may have been evicted or cleared, search again for a current id")

// errWebSocketSession 对应把 WebSocket 连接的 ID 当成 HTTP 会话：流式会话与它的 HTTP 会话同 ID，WebSocket 连接另有 ID。
var errWebSocketSession = agentErrorf("this id is a WebSocket connection, not an HTTP session; only HTTP sessions have a request, response and bodies to read")

// missingSession 说明 id 为什么不是一个 HTTP 会话。
func (s *Service) missingSession(id string) error {
	if _, ok := s.ws.get(id); ok {
		return errWebSocketSession
	}
	return errSessionGone
}

var errBodyNotKept = agentErrorf("this body was forwarded without keeping a copy (a request body over the buffering limit, compressed passthrough, a body cache failure or an imported size-only entry); only its size is known")

// agentBody 是一侧正文的只读来源：内存里的 identity 字节，或透传旁路的落盘副本。
type agentBody struct {
	data      []byte
	path      string
	size      int64
	header    map[string][]string
	truncated bool
	// notKept 为真时正文只知道大小，没有可读的字节。
	notKept bool
	// texts 与 key 让转码、脱敏后的整段文本在多次读取之间复用。
	texts *agentTextCache
	key   agentTextKey
}

func requestBody(f *flow.Flow) *agentBody {
	r := f.Request
	b := &agentBody{data: r.Body, size: r.BodyLen(), header: r.Header}
	// 只带大小导入的请求没有正文字节，大小记在元数据里（线上字节数）。
	if size, ok := f.Metadata[harRequestBodySizeKey].(int64); ok && len(r.Body) == 0 && size > 0 {
		b.size = size
	}
	b.notKept = r.BodyStreamed() || int64(len(b.data)) < b.size
	return b
}

func responseBody(r *flow.Response) *agentBody {
	b := &agentBody{data: r.Body, size: r.BodyLen(), header: r.Header, truncated: r.Truncated()}
	if path, _ := r.BodyFile(); path != "" {
		b.data, b.path = nil, path
	}
	b.notKept = b.path == "" && int64(len(b.data)) < b.size
	return b
}

// open 返回可按区间读取的来源。落盘副本只打开文件，不读进内存。
func (b *agentBody) open() (io.ReaderAt, func(), error) {
	if b.notKept {
		return nil, nil, errBodyNotKept
	}
	if b.path == "" {
		return bytes.NewReader(b.data), func() {}, nil
	}
	f, err := os.Open(b.path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, agentErrorf("the saved copy of this body was evicted from the body cache")
	}
	if err != nil {
		return nil, nil, agentErrorf("can't open the saved copy of this body: %v", err)
	}
	return f, func() { f.Close() }, nil
}

// readRange 读取 [off, off+n) 内实际存在的字节。
func (b *agentBody) readRange(off int64, n int) ([]byte, error) {
	if off >= b.size || n <= 0 {
		return nil, nil
	}
	n = int(min(int64(n), b.size-off))
	if b.path == "" && !b.notKept {
		return b.data[off : off+int64(n)], nil
	}
	r, done, err := b.open()
	if err != nil {
		return nil, err
	}
	defer done()
	buf := make([]byte, n)
	read, err := r.ReadAt(buf, off)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, agentErrorf("can't read the saved copy of this body: %v", err)
	}
	return buf[:read], nil
}

// readAll 读取整段正文，调用方须先确认大小在可接受范围内。
func (b *agentBody) readAll() ([]byte, error) {
	return b.readRange(0, int(b.size))
}

// bodyClass 决定正文的读法。
type bodyClass int

const (
	bodyEmpty bodyClass = iota
	// bodyStructured 需要整段解析后脱敏：声明为 JSON、表单、multipart，或内容看起来是 JSON。
	bodyStructured
	bodyText
	bodyBinary
)

// sniffBytes 是判断文本与二进制时取样的字节数，与 flow.IsBinary 的取样范围一致。
const sniffBytes = 512

// blankPrefixBytes 是样本全是空白时往后多读的范围，见 sniff。
const blankPrefixBytes = 64 << 10

// bodyInfo 是正文的类型判断结果。
type bodyInfo struct {
	mime string
	// kind 是声明的结构化格式（json / form / multipart），按内容识别出的 JSON 为空。
	kind    string
	json    bool
	charset string
	// enc 是需要转码的字符集，UTF-8、未声明与无法识别时为 nil。
	enc   encoding.Encoding
	class bodyClass
}

func classifyBody(b *agentBody) (bodyInfo, error) {
	if b.size == 0 {
		return bodyInfo{class: bodyEmpty}, nil
	}
	charset, enc := bodyCharset(firstHeaderValue(b.header, "Content-Type"))
	sn, err := b.sniff(enc)
	if err != nil {
		return bodyInfo{}, err
	}
	sample, text := sn.sample, sn.text
	mediaType := detectMIME(b.header, sample)
	info := bodyInfo{mime: cleanMediaType(mediaType), kind: structuredBodyKind(mediaType), charset: charset, enc: enc}
	info.json = info.kind == "json"
	// 内容像 JSON 的正文先于声明的类型与 UTF-8 校验判断，按字段脱敏：若归为二进制，
	// 十六进制模式会原样给出其中的凭据（声明为二进制类型的 JSON、夹着 Latin-1 字节的 JSON）。
	// NUL 看转码后的文本，UTF-16 的正文才不会因此归为二进制。
	switch {
	case info.kind != "":
		info.class = bodyStructured
	case strings.IndexByte(text, 0) >= 0 || info.enc == nil && flow.IsBinary(sample):
		info.class = bodyBinary
	case looksLikeJSON(text) || sn.undetermined:
		// 读到 blankPrefixBytes 仍全是空白时看不出类型，按可能是 JSON 处理，由整段内容决定是否脱敏。
		info.class, info.json = bodyStructured, true
	case info.enc == nil && !utf8.Valid(trimIncompleteRune(sample)):
		info.class = bodyBinary
	case binaryMediaType(mediaType):
		info.class = bodyBinary
	default:
		info.class = bodyText
	}
	return info, nil
}

// bodySample 是判断正文类型用的样本。
type bodySample struct {
	sample []byte
	text   string // 转码后的样本
	// undetermined 表示读到的部分全是空白，后面还有没读到的内容。
	undetermined bool
}

// sniff 取正文开头的样本。模板输出的正文开头常有成段的空行：样本全是空白时往后多读到
// blankPrefixBytes，按其后第一段内容判断类型，与 HAR 导出看整段内容的结论一致。
func (b *agentBody) sniff(enc encoding.Encoding) (bodySample, error) {
	sample, err := b.readRange(0, sniffBytes)
	if err != nil {
		return bodySample{}, err
	}
	text := decodeText(enc, sample)
	if !isBlank(text) || b.size <= int64(len(sample)) {
		return bodySample{sample: sample, text: text}, nil
	}
	if sample, err = b.readRange(0, blankPrefixBytes); err != nil {
		return bodySample{}, err
	}
	undetermined := isBlank(decodeText(enc, sample)) && b.size > int64(len(sample))
	// 类型嗅探与 flow.IsBinary 都只看样本的前 512 字节，交给它们的是空白之后的内容；全是空白时
	// 照原样判断。需要转码的正文里空白不是单字节，原样留着。
	if enc == nil {
		if content := bytes.TrimLeft(bytes.TrimPrefix(sample, []byte(byteOrderMark)), " \t\r\n\f\v"); len(content) > 0 {
			sample = content
		}
	}
	return bodySample{sample: sample, text: decodeText(enc, sample), undetermined: undetermined}, nil
}

// isBlank 报告 text 是否只有空白与开头的 BOM。
func isBlank(text string) bool {
	return strings.TrimSpace(strings.TrimPrefix(text, byteOrderMark)) == ""
}

// cleanMediaType 只保留形如 type/subtype 的类型名。类型取自抓到的头，会出现在给 Agent 的错误文本里，
// 不合语法的值换成 unknown，免得夹带任意文本。
func cleanMediaType(mediaType string) string {
	mediaType, _, _ = strings.Cut(mediaType, ";")
	mediaType = strings.ToLower(strings.TrimSpace(mediaType))
	typ, sub, ok := strings.Cut(mediaType, "/")
	if !ok || len(mediaType) > 100 || !isMediaToken(typ) || !isMediaToken(sub) {
		return "unknown"
	}
	return mediaType
}

func isMediaToken(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range []byte(s) {
		ok := 'a' <= c && c <= 'z' || '0' <= c && c <= '9' || strings.IndexByte("!#$&^_.+-", c) >= 0
		if !ok {
			return false
		}
	}
	return true
}

// binaryMediaType 报告声明的类型是否必然是二进制，这类正文即使开头像文本也不按文本输出。
func binaryMediaType(mediaType string) bool {
	mediaType = strings.ToLower(mediaType)
	switch {
	case strings.HasSuffix(mediaType, "+xml"), strings.HasSuffix(mediaType, "+json"):
		return false
	case strings.HasPrefix(mediaType, "image/"), strings.HasPrefix(mediaType, "audio/"),
		strings.HasPrefix(mediaType, "video/"), strings.HasPrefix(mediaType, "font/"):
		return true
	}
	switch mediaType {
	case "application/octet-stream", "application/zip", "application/gzip", "application/pdf",
		"application/x-protobuf", "application/protobuf", "application/grpc", "application/wasm":
		return true
	}
	return false
}

// bodyCharset 返回 Content-Type 声明的字符集，以及转成 UTF-8 所需的解码器。
func bodyCharset(contentType string) (string, encoding.Encoding) {
	_, params, err := mime.ParseMediaType(contentType)
	if err != nil || params["charset"] == "" {
		return "", nil
	}
	name := strings.ToLower(params["charset"])
	enc, err := htmlindex.Get(name)
	if err != nil {
		return name, nil
	}
	if canonical, _ := htmlindex.Name(enc); canonical == "utf-8" {
		return name, nil
	}
	return name, enc
}

// decodeText 把 raw 转成 UTF-8；无法解码的字节变为 U+FFFD。开头有 BOM 时按 BOM 定字符集与字节序并去掉它：
// 声明为 utf-16 的正文可能是大端的。
func decodeText(enc encoding.Encoding, raw []byte) string {
	if enc == nil {
		return string(raw)
	}
	out, _, err := transform.Bytes(unicode.BOMOverride(enc.NewDecoder()), raw)
	if err != nil {
		return strings.ToValidUTF8(string(raw), "\uFFFD")
	}
	return string(out)
}

// textSource 是可按 UTF-8 字节偏移读取的正文文本。结构化正文与需要转码的正文
// 先整段转成文本，偏移落在转码、脱敏后的文本上；其余 UTF-8 正文直接按区间读原始字节。
type textSource struct {
	r     io.ReaderAt
	size  int64
	close func()
	// transformed 为真时文本经过转码或脱敏，偏移与原始字节不对应。
	transformed bool
}

// openText 打开正文的文本视图。r 允许读原文时结构化正文不脱敏。
func (b *agentBody) openText(info bodyInfo, r *AgentRedactor) (*textSource, error) {
	if info.class == bodyBinary {
		return nil, agentErrorf("body is binary (%s, %d bytes); use hex or image mode", info.mime, b.size)
	}
	redact := info.class == bodyStructured && r.z != nil
	if redact || info.enc != nil {
		key := b.key
		if redact {
			key.redact, key.fields = true, r.fields
		}
		if text, ok := b.texts.get(key); ok {
			return stringSource(text, true), nil
		}
		text, err := b.transformedText(info, r, redact)
		if err != nil {
			return nil, err
		}
		b.texts.put(key, text)
		return stringSource(text, true), nil
	}
	ra, done, err := b.open()
	if err != nil {
		return nil, err
	}
	return &textSource{r: ra, size: b.size, close: done}, nil
}

func stringSource(text string, transformed bool) *textSource {
	return &textSource{r: strings.NewReader(text), size: int64(len(text)), close: func() {}, transformed: transformed}
}

func (b *agentBody) transformedText(info bodyInfo, r *AgentRedactor, redact bool) (string, error) {
	if redact {
		return b.redactedText(info, r)
	}
	return b.decodedText(info)
}

// decodedText 读出整段正文并转成 UTF-8。
func (b *agentBody) decodedText(info bodyInfo) (string, error) {
	if b.size > maxSanitizeBodyBytes {
		return "", agentErrorf("body is %d bytes in charset %s; bodies over %d bytes are not transcoded, use hex mode", b.size, info.charset, maxSanitizeBodyBytes)
	}
	raw, err := b.readAll()
	if err != nil {
		return "", err
	}
	return decodeText(info.enc, raw), nil
}

// redactedText 读出整段结构化正文，转码后按字段脱敏。无法解析的正文不输出原文。
func (b *agentBody) redactedText(info bodyInfo, r *AgentRedactor) (string, error) {
	if b.size > maxSanitizeBodyBytes {
		return "", agentErrorf("body is %d bytes; bodies over %d bytes can't be redacted and are withheld", b.size, maxSanitizeBodyBytes)
	}
	text, err := b.decodedText(info)
	if err != nil {
		return "", err
	}
	// 转码会让文本变长；超过脱敏上限的文本无法解析，未声明格式的 JSON 这时会被当作普通文本原样返回。
	if len(text) > maxSanitizeBodyBytes {
		return "", agentErrorf("body is %d bytes after transcoding from %s; bodies over %d bytes can't be redacted and are withheld", len(text), info.charset, maxSanitizeBodyBytes)
	}
	// BOM 不属于 JSON 与表单，解析器会拒绝它；脱敏后的文本本来就不对应原始偏移，去掉无妨。
	out, ok := r.body(info.kind, strings.TrimPrefix(text, byteOrderMark))
	switch {
	case !ok && info.kind == "multipart":
		return "", agentErrorf("multipart bodies can't be redacted part by part, so they are withheld")
	case !ok:
		return "", agentErrorf("body is declared as %s but can't be parsed for redaction, so it is withheld", info.mime)
	}
	return out, nil
}

// readChunk 读取从 off 起至多 limit 字节的文本，切在字符边界上：开头跳过不完整字符的后续字节，
// 结尾退回到完整字符。返回实际起点与下一块的起点。
func (t *textSource) readChunk(off int64, limit int) (text string, start, next int64, err error) {
	if off >= t.size {
		return "", t.size, t.size, nil
	}
	// 多读 utf8.UTFMax 字节，起点落在字符中间时跳过后续字节后仍能凑满 limit。
	buf := make([]byte, min(int64(limit+utf8.UTFMax), t.size-off))
	n, err := t.r.ReadAt(buf, off)
	if err != nil && !errors.Is(err, io.EOF) {
		return "", 0, 0, agentErrorf("can't read the body: %v", err)
	}
	skip := leadingContinuationBytes(buf[:n])
	start = off + int64(skip)
	chunk := cutAtRune(buf[skip:n], limit, start+int64(limit) >= t.size)
	return strings.ToValidUTF8(string(chunk), "\uFFFD"), start, start + int64(len(chunk)), nil
}

// cutAtRune 取 b 的前至多 limit 字节并退回到完整字符；limit 小于第一个字符时取整个字符，保证偏移前进。
// atEnd 为真时这一块已到文本末尾，末尾不完整的字节原样保留。
func cutAtRune(b []byte, limit int, atEnd bool) []byte {
	if len(b) <= limit && atEnd {
		return b
	}
	if trimmed := trimIncompleteRune(b[:min(limit, len(b))]); len(trimmed) > 0 {
		return trimmed
	}
	_, size := utf8.DecodeRune(b)
	return b[:size]
}

// leadingContinuationBytes 返回开头属于上一个字符的字节数，至多 utf8.UTFMax-1 个。
func leadingContinuationBytes(b []byte) int {
	n := 0
	for n < len(b) && n < utf8.UTFMax-1 && !utf8.RuneStart(b[n]) {
		n++
	}
	return n
}
