// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package service

import (
	"bytes"
	"encoding/json"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/mintfog/sniffy/internal/flow"
)

// SessionRow 是 HTTP 会话的一行查询结果。URL 未脱敏，由出口统一处理。
type SessionRow struct {
	ID         string    `json:"id"`
	Time       time.Time `json:"time"`
	Method     string    `json:"method"`
	URL        string    `json:"url"`
	Status     int       `json:"status,omitempty"`
	DurationMs int64     `json:"durationMs,omitempty"`
	Size       int64     `json:"size,omitempty"`
	MIME       string    `json:"mime,omitempty"`
	Process    string    `json:"process,omitempty"`
	// Flags 取 modified / blocked / mocked / pending / error / bizFailed。
	Flags []string `json:"flags,omitempty"`
	// Executions 是命中的规则与插件名。
	Executions []string `json:"executions,omitempty"`
}

// httpView 是一条 HTTP 会话参与匹配的字段。已完成的会话取自 Flow；进行中的会话只取
// 已发布的快照，不读正文（stableView 的约定）。条件匹配的是 Agent 读到的样子：URL、头部、
// 错误与结构化正文先脱敏，凭据不能经搜索逐字试出来。
type httpView struct {
	id, method, rawURL, host, reqPath, protocol string
	clientIP, errText, process                  string
	reqProto, resProto                          string
	hasResponse                                 bool
	status                                      int
	reqHeader, resHeader                        map[string][]string
	reqBody, resBody                            []byte
	executions                                  []flow.Execution
	biz                                         *flow.BizStatus
	state                                       string // pending | completed | error
	blocked, mocked, modified, pending          bool
	at                                          time.Time
	durationMs, size                            int64

	f     *flow.Flow // 只有取自 Flow 的会话有，读正文时用
	red   *AgentRedactor
	texts *agentTextCache

	// 以下按需计算，同一条会话被多个条件引用时只算一次。
	path, shownURL     lazy[string]
	reqLines, resLines lazy[[]string]
	reqView, resView   bodyView
}

// lazy 缓存一次计算的结果。
type lazy[V any] struct {
	v    V
	done bool
}

func (l *lazy[V]) get(compute func() V) V {
	if !l.done {
		l.v, l.done = compute(), true
	}
	return l.v
}

func (v *httpView) itemID() string       { return v.id }
func (v *httpView) requestAt() time.Time { return v.at }
func (v *httpView) inProgress() bool     { return v.pending }
func (v *httpView) sortKey(sort string) int64 {
	if sort == SortLargest {
		return v.size
	}
	return v.durationMs
}

func newHTTPViewFromFlow(f *flow.Flow) *httpView {
	v := &httpView{
		id:       f.ID,
		protocol: f.Protocol,
		errText:  f.Error,
		state:    stateToStatus(f.State),
		// 重发与构造器的会话经 Import* 入库，没有发布快照，仍按状态算进行中。
		pending:  stateToStatus(f.State) == "pending",
		blocked:  f.State == flow.StateBlocked,
		mocked:   f.State == flow.StateMocked,
		modified: f.Modified,
		at:       f.Timing.RequestAt,

		durationMs: f.Timing.DurationMs,
		executions: f.Executions,
		biz:        f.Biz,
		f:          f,
		red:        NewAgentRedactor(nil, false),
	}
	if r := f.Request; r != nil {
		v.method, v.rawURL, v.host, v.reqPath = r.Method, r.URL, r.Host, r.Path
		v.clientIP, v.reqProto, v.reqHeader, v.reqBody = r.ClientIP, r.Proto, r.Header, r.Body
	}
	if r := f.Response; r != nil {
		v.hasResponse = true
		v.status, v.resProto, v.resHeader, v.resBody = r.Status, r.Proto, r.Header, r.Body
		v.size = r.BodyLen()
	}
	if p := f.Process(); p != nil {
		v.process = p.Name
	}
	return v
}

func newHTTPViewFromSnapshot(f *flow.Flow, d HTTPSessionDTO) *httpView {
	v := &httpView{
		id:       d.ID,
		method:   d.Request.Method,
		rawURL:   d.Request.URL,
		host:     d.Request.Host,
		reqPath:  d.Request.Path,
		protocol: d.Request.Protocol,
		clientIP: d.Request.ClientIP,
		errText:  d.Error,
		reqProto: d.Request.HTTPVersion,
		state:    d.Status,
		blocked:  d.Blocked,
		modified: d.Modified,
		pending:  true,

		reqHeader:  unflattenHeaders(d.Request.Headers),
		executions: d.Executions,
		biz:        d.Biz,
		durationMs: d.Duration,
		process:    d.ProcessName,
		red:        NewAgentRedactor(nil, false),
	}
	v.at, _ = time.Parse(time.RFC3339Nano, d.Request.Timestamp)
	if r := d.Response; r != nil {
		v.hasResponse = true
		v.status, v.resProto, v.size = r.Status, r.HTTPVersion, r.Size
		v.resHeader = unflattenHeaders(r.Headers)
	}
	if p := f.Process(); p != nil && v.process == "" {
		v.process = p.Name
	}
	return v
}

func unflattenHeaders(h map[string]string) map[string][]string {
	if len(h) == 0 {
		return nil
	}
	out := make(map[string][]string, len(h))
	for k, v := range h {
		out[k] = []string{v}
	}
	return out
}

// headerLines 把每个头渲染成「名: 值」一行，值经 r 脱敏。与界面一致只取首值：界面的会话 DTO 每个头只带首值。
func headerLines(h map[string][]string, r *AgentRedactor) []string {
	out := make([]string, 0, len(h))
	for k, vs := range h {
		if len(vs) > 0 {
			out = append(out, k+": "+r.Header(k, latin1(vs[0])))
		}
	}
	return out
}

func (v *httpView) requestLines() []string {
	return v.reqLines.get(func() []string { return headerLines(v.reqHeader, v.red) })
}

func (v *httpView) responseLines() []string {
	return v.resLines.get(func() []string { return headerLines(v.resHeader, v.red) })
}

// bodyView 是一侧正文参与匹配所需的状态，同一条会话被多个条件引用时只准备一次。
type bodyView struct {
	prepared bool
	// text 是 searchableBody 取的前段；nil 表示正文不参与匹配。
	text []byte
	// full 表示 text 就是完整的原始正文。
	full bool
	// body 与 info 只有结构化正文有，匹配时换成 Agent 读到的脱敏文本。
	body  *agentBody
	info  bodyInfo
	shown lazy[[]byte]
}

func (v *httpView) bodySide(side string, st *scanState) *bodyView {
	bv, raw := &v.resView, v.resBody
	if side == BodySideRequest {
		bv, raw = &v.reqView, v.reqBody
	}
	if !bv.prepared {
		bv.prepared = true
		v.prepareBody(bv, raw, side, st)
	}
	return bv
}

func (v *httpView) prepareBody(bv *bodyView, raw []byte, side string, st *scanState) {
	text := searchableBody(raw, st)
	if text == nil || v.f == nil {
		return
	}
	var b *agentBody
	switch {
	case side == BodySideRequest:
		b = requestBody(v.f)
	case v.f.Response != nil:
		b = responseBody(v.f.Response)
	default:
		return
	}
	b.cacheTexts(v.texts, v.f, side)
	info, err := classifyBody(b)
	if err != nil {
		return
	}
	bv.text = text
	bv.full = len(text) == len(raw) && int64(len(raw)) == b.size
	if info.class == bodyStructured {
		bv.body, bv.info = b, info
	}
}

// bodyHit 判断一侧正文是否命中。结构化正文要整段解析才能脱敏，原文不命中且能断定脱敏后也不命中时省去解析。
func (v *httpView) bodyHit(side string, m *textMatcher, st *scanState) bool {
	bv := v.bodySide(side, st)
	if bv.text == nil {
		return false
	}
	if bv.body != nil && !bv.shown.done && bv.rawMissDecides(m) && !m.matchBytes(bv.text) {
		return false
	}
	return hitBody(v.shownText(bv, st), m)
}

// rawMissDecides 报告原始正文不命中时能否断定脱敏后的文本也不命中。
// 脱敏只把敏感值整段换成占位值（JSON 里是 "[REDACTED len=N #hex]"，表单里不带引号），其余字节原样保留；
// 不含引号与方括号、又含占位值以外字符的字面量，既跨不进占位值，也不会整个落在占位值里，只能出现在原样保留的部分。
// 匹配的是截取后的前段，截断处可能造出等于与结尾于的命中，所以只用于包含与开头于；
// 只取了前段、要转码或带 BOM 的正文与原文不再逐段对应，也不用。
func (bv *bodyView) rawMissDecides(m *textMatcher) bool {
	if m.op != "contains" && m.op != "startsWith" {
		return false
	}
	if !bv.full || bv.info.enc != nil || bytes.HasPrefix(bv.text, []byte(byteOrderMark)) {
		return false
	}
	if bytes.ContainsAny(m.lower, `"[]`) {
		return false
	}
	return bytes.IndexFunc(m.lower, func(r rune) bool { return !strings.ContainsRune(placeholderChars, r) }) >= 0
}

// unchangedByRedaction 报告整段 JSON 正文脱敏后是否与原文相同：合法、不含转义、没有一个键需要脱敏。
// 这时不必按记号逐个解析，正则等任何条件都可以直接看原文。没有反斜杠时引号只出现在字符串两端，
// 后面跟冒号的字符串就是键，字面就是解码后的键名。多段 JSON、带 BOM 的（json.Valid 不认）、要转码或只取了前段的正文仍走完整脱敏。
func (bv *bodyView) unchangedByRedaction(r *AgentRedactor) bool {
	if r.z == nil || !bv.info.json || !bv.full || bv.info.enc != nil {
		return false
	}
	text := bv.text
	if bytes.IndexByte(text, '\\') >= 0 || !json.Valid(text) {
		return false
	}
	// 同一个键名在数组里反复出现，判过的不再判。
	checked := map[string]struct{}{}
	for i := 0; i < len(text); i++ {
		if text[i] != '"' {
			continue
		}
		end := i + 1 + bytes.IndexByte(text[i+1:], '"')
		key := text[i+1 : end]
		i = end
		if !followedByColon(text[end+1:]) {
			continue
		}
		if _, ok := checked[string(key)]; ok {
			continue
		}
		if r.z.classify(string(key)) != notSensitive {
			return false
		}
		checked[string(key)] = struct{}{}
	}
	return true
}

func followedByColon(rest []byte) bool {
	for _, c := range rest {
		switch c {
		case ' ', '\t', '\r', '\n':
		default:
			return c == ':'
		}
	}
	return false
}

// placeholderChars 是小写后的占位值 [REDACTED len=N #hex] 里可能出现的字符。
const placeholderChars = "[]redactln= #0123456789abcdef"

// shownText 是参与匹配的正文：结构化正文换成 Agent 读到的脱敏文本，其余是 searchableBody 取的前段。
// 结构化正文要整段解析，未计入的部分也记进扫描预算；无法脱敏而扣下的正文不参与匹配。
func (v *httpView) shownText(bv *bodyView, st *scanState) []byte {
	if bv.body == nil {
		return bv.text
	}
	return bv.shown.get(func() []byte {
		if bv.unchangedByRedaction(v.red) {
			return bv.text
		}
		src, err := bv.body.openText(bv.info, v.red)
		if err != nil {
			return nil
		}
		defer src.close()
		st.bodyBytes += max(src.size-int64(len(bv.text)), 0)
		shown, _, _, err := src.readChunk(0, st.budget.BodyBytesPerBody)
		if err != nil {
			return nil
		}
		return []byte(shown)
	})
}

func (v *httpView) rowPath() string { return v.path.get(v.computePath) }

func (v *httpView) agentURL() string {
	return v.shownURL.get(func() string { return v.red.URL(v.rawURL) })
}

func (v *httpView) computePath() string {
	u, err := url.Parse(v.rawURL)
	switch {
	case v.rawURL == "":
		return v.reqPath
	case err == nil && u.Host != "":
		path := u.EscapedPath()
		if path == "" {
			path = "/"
		}
		if u.RawQuery != "" {
			path += "?" + u.RawQuery
		}
		return path
	}
	if sep := strings.Index(v.rawURL, "://"); sep >= 0 {
		if i := strings.IndexByte(v.rawURL[sep+3:], '/'); i >= 0 {
			return v.rawURL[sep+3+i:]
		}
	}
	return "/"
}

func (v *httpView) statusText() string {
	if !v.hasResponse {
		return ""
	}
	return strconv.Itoa(v.status)
}

func (v *httpView) resContentType() string { return firstHeaderValue(v.resHeader, "Content-Type") }

var httpFields = map[string]fieldMatcher[*httpView]{
	"all": func(v *httpView, m *textMatcher, _ *scanState) bool {
		// 与界面一致，「全部」不含正文。
		return hitText(v.agentURL(), m) || hitText(v.host, m) || hitText(v.method, m) ||
			hitText(v.statusText(), m) || v.biz != nil && (hitText(v.biz.Code, m) || hitText(v.biz.Message, m)) ||
			hitText(v.process, m) || hitText(v.resContentType(), m) ||
			hitAnyText(v.requestLines(), m) || hitAnyText(v.responseLines(), m)
	},
	"url":    func(v *httpView, m *textMatcher, _ *scanState) bool { return hitText(v.agentURL(), m) },
	"host":   func(v *httpView, m *textMatcher, _ *scanState) bool { return hitText(v.host, m) },
	"path":   func(v *httpView, m *textMatcher, _ *scanState) bool { return hitText(v.red.URL(v.rowPath()), m) },
	"method": func(v *httpView, m *textMatcher, _ *scanState) bool { return hitText(v.method, m) },
	"status": func(v *httpView, m *textMatcher, _ *scanState) bool { return hitText(v.statusText(), m) },
	"bizCode": func(v *httpView, m *textMatcher, _ *scanState) bool {
		return v.biz != nil && hitText(v.biz.Code, m)
	},
	"bizMessage": func(v *httpView, m *textMatcher, _ *scanState) bool {
		return v.biz != nil && hitText(v.biz.Message, m)
	},
	"reqType": func(v *httpView, m *textMatcher, _ *scanState) bool {
		return hitText(firstHeaderValue(v.reqHeader, "Content-Type"), m)
	},
	"resType":   func(v *httpView, m *textMatcher, _ *scanState) bool { return hitText(v.resContentType(), m) },
	"reqHeader": func(v *httpView, m *textMatcher, _ *scanState) bool { return hitAnyText(v.requestLines(), m) },
	"resHeader": func(v *httpView, m *textMatcher, _ *scanState) bool { return hitAnyText(v.responseLines(), m) },
	"reqBody":   func(v *httpView, m *textMatcher, st *scanState) bool { return v.bodyHit(BodySideRequest, m, st) },
	"resBody":   func(v *httpView, m *textMatcher, st *scanState) bool { return v.bodyHit(BodySideResponse, m, st) },
	"process":   func(v *httpView, m *textMatcher, _ *scanState) bool { return hitText(v.process, m) },
	"clientIP":  func(v *httpView, m *textMatcher, _ *scanState) bool { return hitText(v.clientIP, m) },
	"execution": func(v *httpView, m *textMatcher, _ *scanState) bool {
		for _, e := range v.executions {
			if m.matchString(e.Name) {
				return true
			}
		}
		return false
	},
	"error": func(v *httpView, m *textMatcher, _ *scanState) bool {
		return hitText(v.red.ErrorText(v.errText, v.rawURL), m)
	},
}

// 快捷筛选的取值。
var (
	ProtocolFilters = []string{"http", "https", "ws"}
	VersionFilters  = []string{"h1", "h2"}
	ContentFilters  = []string{"json", "xml", "text", "html", "js", "css", "image", "media", "binary"}
	StatusFilters   = []string{"1xx", "2xx", "3xx", "4xx", "5xx", "error"}
)

func checkChoice(name, v string, allowed []string) error {
	if v == "" {
		return nil
	}
	for _, a := range allowed {
		if v == a {
			return nil
		}
	}
	return queryErrorf("unknown %s %q; use one of %s", name, v, strings.Join(allowed, ", "))
}

func validateHTTPFilters(q QuickFilters) error {
	for _, c := range []struct {
		name, v string
		allowed []string
	}{
		{"protocol", q.Protocol, ProtocolFilters},
		{"httpVersion", q.HTTPVersion, VersionFilters},
		{"content", q.Content, ContentFilters},
		{"status", q.Status, StatusFilters},
	} {
		if err := checkChoice(c.name, c.v, c.allowed); err != nil {
			return err
		}
	}
	return nil
}

// scheme 与界面的 schemeFromUrl 一致：先看 URL 前缀，再看协议字段，都不认识时按 https。
func (v *httpView) scheme() string {
	for _, s := range []string{"https", "http", "wss", "ws"} {
		if strings.HasPrefix(v.rawURL, s) {
			return s
		}
	}
	switch p := strings.ToLower(v.protocol); p {
	case "https", "http", "ws", "wss":
		return p
	}
	return "https"
}

func (v *httpView) versionClass() string {
	ver := v.resProto
	if ver == "" {
		ver = v.reqProto
	}
	switch {
	case strings.HasPrefix(ver, "HTTP/1"):
		return "h1"
	case strings.HasPrefix(ver, "HTTP/2"):
		return "h2"
	}
	return ""
}

var xmlPath = regexp.MustCompile(`(?i)\.xml(?:$|\?)`)

// contentClass 与界面 trafficFilter.contentKeys 一致，基于 detectContentKind 的归类。
func (v *httpView) contentClass() string {
	ct := v.resContentType()
	p := v.reqPath
	if p == "" {
		p = v.rawURL
	}
	kind := classifyContentType(ct, p)
	if (kind == "html" || kind == "text") && sniffJSONBody(previewBody(v.resBody)) {
		kind = "json"
	}
	switch kind {
	case "json", "html", "js", "css", "image":
		return kind
	case "text":
		if strings.Contains(strings.ToLower(ct), "xml") || xmlPath.MatchString(v.rowPath()) {
			return "xml"
		}
		return "text"
	case "video", "audio":
		return "media"
	case "binary", "font", "doc":
		return "binary"
	}
	return ""
}

// previewBody 与会话 DTO 的正文预览一致：二进制与非法 UTF-8 视为没有文本。
func previewBody(b []byte) []byte {
	if len(b) == 0 || flow.IsBinary(b) || !utf8.Valid(b) {
		return nil
	}
	return b
}

// utf16Longer 判断 UTF-8 文本按 UTF-16 码元计是否超过 n。
func utf16Longer(b []byte, n int) bool {
	units := 0
	for _, r := range string(b) {
		units += utf16.RuneLen(r)
		if units > n {
			return true
		}
	}
	return false
}

func classifyContentType(contentType, path string) string {
	ct := strings.ToLower(contentType)
	base, _, _ := strings.Cut(path, "?")
	ext := ""
	if i := strings.LastIndexByte(base, '.'); i >= 0 {
		ext = strings.ToLower(base[i+1:])
	} else {
		ext = strings.ToLower(base)
	}
	in := func(list ...string) bool {
		for _, s := range list {
			if ext == s {
				return true
			}
		}
		return false
	}
	has := func(sub string) bool { return strings.Contains(ct, sub) }
	switch {
	case has("application/json") || has("+json") || ext == "json":
		return "json"
	case has("text/html") || in("html", "htm"):
		return "html"
	case has("javascript") || has("ecmascript") || in("js", "mjs", "ts", "tsx", "jsx"):
		return "js"
	case has("text/css") || in("css", "scss"):
		return "css"
	case has("image/") || in("png", "jpg", "jpeg", "gif", "webp", "svg", "ico", "avif"):
		return "image"
	case has("font") || in("woff", "woff2", "ttf", "otf", "eot"):
		return "font"
	case has("video/") || in("mp4", "webm", "mov", "m3u8", "ts"):
		return "video"
	case has("audio/") || in("mp3", "wav", "ogg", "flac"):
		return "audio"
	case has("event-stream"):
		return "stream"
	case has("x-www-form-urlencoded") || has("multipart/form-data"):
		return "form"
	case has("xml") || has("text/") || in("txt", "xml", "md", "csv"):
		return "text"
	case has("pdf") || in("pdf", "doc", "docx", "xls", "xlsx", "zip", "gz"):
		return "doc"
	case has("application/octet-stream") || has("protobuf") || has("grpc"):
		return "binary"
	}
	return "other"
}

// jsonSniffMax 是界面 looksLikeJson 的上限，按 UTF-16 码元计：更长的正文不嗅探，沿用 Content-Type 的归类。
const jsonSniffMax = 256 << 10

func sniffJSONBody(b []byte) bool {
	if len(b) == 0 || len(b) > jsonSniffMax && utf16Longer(b, jsonSniffMax) {
		return false
	}
	i, j := 0, len(b)-1
	for i <= j && b[i] <= 0x20 {
		i++
	}
	for j > i && b[j] <= 0x20 {
		j--
	}
	if j <= i {
		return false
	}
	if !(b[i] == '{' && b[j] == '}' || b[i] == '[' && b[j] == ']') {
		return false
	}
	return json.Valid(b)
}

// statusClasses 与界面一致：错误与 4xx/5xx 可同时成立。
func (v *httpView) statusClasses() (class string, isErr bool) {
	if v.hasResponse && v.status >= 100 && v.status < 600 {
		class = string(rune('0'+v.status/100)) + "xx"
	}
	isErr = v.blocked || v.state == "error" || v.hasResponse && v.status >= 400
	return class, isErr
}

func (v *httpView) flags() []string {
	var out []string
	add := func(on bool, name string) {
		if on {
			out = append(out, name)
		}
	}
	add(v.modified, "modified")
	add(v.blocked, "blocked")
	add(v.mocked, "mocked")
	add(v.pending, "pending")
	add(v.state == "error" && !v.blocked, "error")
	add(v.biz != nil && v.biz.Failed, "bizFailed")
	return out
}

// processMatches 按名称比较进程，不区分大小写，Windows 名称的 .exe 后缀可省略。
func processMatches(name, want string) bool {
	if want == "" {
		return true
	}
	return strings.EqualFold(name, want) || strings.EqualFold(strings.TrimSuffix(strings.ToLower(name), ".exe"), want)
}

func inTimeRange(at time.Time, q QuickFilters) bool {
	return (q.Since.IsZero() || !at.Before(q.Since)) && (q.Until.IsZero() || !at.After(q.Until))
}

func (v *httpView) passFilters(q QuickFilters) bool {
	if q.Protocol != "" {
		if s := v.scheme(); q.Protocol == "ws" || s != q.Protocol {
			return false
		}
	}
	if q.HTTPVersion != "" && v.versionClass() != q.HTTPVersion {
		return false
	}
	if q.Content != "" && v.contentClass() != q.Content {
		return false
	}
	if q.Status != "" {
		class, isErr := v.statusClasses()
		if q.Status == "error" && !isErr || q.Status != "error" && class != q.Status {
			return false
		}
	}
	if q.BizFailed && (v.biz == nil || !v.biz.Failed) {
		return false
	}
	return inTimeRange(v.at, q) && processMatches(v.process, q.Process) &&
		(!q.Modified || v.modified) && (!q.Blocked || v.blocked) && (!q.Mocked || v.mocked) && (!q.Pending || v.pending)
}

func (v *httpView) row() SessionRow {
	r := SessionRow{
		ID:         v.id,
		Time:       v.at,
		Method:     v.method,
		URL:        v.rawURL,
		DurationMs: v.durationMs,
		Size:       v.size,
		Process:    v.process,
		Flags:      v.flags(),
	}
	if v.hasResponse {
		r.Status = v.status
		ct, _, _ := strings.Cut(v.resContentType(), ";")
		r.MIME = strings.TrimSpace(ct)
	}
	for _, e := range v.executions {
		r.Executions = append(r.Executions, e.Name)
	}
	return r
}

// QuerySessions 按条件、快捷筛选与排序查询 HTTP 会话，游标翻页。
func (s *Service) QuerySessions(q SessionQuery) (QueryResult[SessionRow], error) {
	src, q, err := s.httpQuery(q)
	if err != nil {
		return QueryResult[SessionRow]{}, err
	}
	return runQuery(src, q)
}

// httpQuery 校验查询并给出 HTTP 会话的查询入口，q 里的相对时间已换算。
func (s *Service) httpQuery(q SessionQuery) (querySource[*httpView, SessionRow], SessionQuery, error) {
	q, err := q.resolveTimes()
	if err != nil {
		return querySource[*httpView, SessionRow]{}, q, err
	}
	if err := validateHTTPFilters(q.Filters); err != nil {
		return querySource[*httpView, SessionRow]{}, q, err
	}
	pred, err := compileConditions(q.Conditions, q.Or, httpFields)
	if err != nil {
		return querySource[*httpView, SessionRow]{}, q, err
	}
	load := func(id string) (*httpView, bool) {
		f, snap, pending, ok := s.sessions.stableView(id)
		if !ok {
			return nil, false
		}
		var v *httpView
		if pending {
			v = newHTTPViewFromSnapshot(f, snap)
		} else {
			v = newHTTPViewFromFlow(f)
		}
		v.texts = s.agentTexts
		return v, true
	}
	match := func(v *httpView, st *scanState) bool {
		return v.passFilters(q.Filters) && (pred == nil || pred(v, st))
	}
	return querySource[*httpView, SessionRow]{kind: QueryKindHTTP, ids: s.sessions.ids(), load: load, match: match, toRow: (*httpView).row}, q, nil
}
