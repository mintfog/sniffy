// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package service

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/mintfog/sniffy/internal/flow"
)

// 对比条目的变化类型。
const (
	ChangeAdded   = "added"
	ChangeRemoved = "removed"
	ChangeChanged = "changed"
)

// 正文对比的方式。
const (
	BodyCompareJSON     = "json"
	BodyCompareText     = "text"
	BodyCompareBinary   = "binary"
	BodyCompareWithheld = "withheld"
)

const (
	// maxCompareBodyBytes 是逐项对比的正文上限，更大的正文只比较是否相同。
	maxCompareBodyBytes = 256 << 10
	// maxCompareChanges 是每部分列出的变化条数上限，maxCompareLineChars 是每条差异行的长度上限。
	maxCompareChanges   = 200
	maxCompareLineChars = 300
	// maxLineDiffCells 限制行 diff 的计算量：去掉首尾相同的行后，两侧行数之积超过它时只说明哪一段不同。
	maxLineDiffCells = 1 << 20
)

// FieldChange 是一项不同之处。A、B 是两条会话各自的值，已脱敏：脱敏的值是带指纹的占位文本，
// 指纹相同即原值相同。
type FieldChange struct {
	Name   string `json:"name"`
	Change string `json:"change"`
	A      string `json:"a,omitempty"`
	B      string `json:"b,omitempty"`
}

// BodyComparison 是两侧正文的对比。Same 为真时正文相同，其余字段为空。
type BodyComparison struct {
	Same  bool   `json:"same"`
	Mode  string `json:"mode,omitempty"`
	SizeA int64  `json:"sizeA"`
	SizeB int64  `json:"sizeB"`
	// Note 说明为什么只比较了是否相同，或哪一侧的正文没有给出。
	Note string `json:"note,omitempty"`
	// Changes 是 JSON 正文按 JSON Pointer 列出的变化。
	Changes []FieldChange `json:"changes,omitempty"`
	// Lines 是文本正文的行 diff：-12| 是 A 的第 12 行，+12| 是 B 的第 12 行。
	Lines []string `json:"lines,omitempty"`
	// More 是超出上限没有列出的变化条数或差异行数。
	More int `json:"more,omitempty"`
}

// PartComparison 是请求或响应一侧的对比，相同的部分为空。
type PartComparison struct {
	// Line 是请求行（method、scheme、host、path）或响应状态。
	Line    []FieldChange   `json:"line,omitempty"`
	Query   []FieldChange   `json:"query,omitempty"`
	Headers []FieldChange   `json:"headers,omitempty"`
	Body    *BodyComparison `json:"body,omitempty"`
	// QueryMore 与 HeadersMore 是两者合计超出上限后没有列出的条数。
	QueryMore   int `json:"queryMore,omitempty"`
	HeadersMore int `json:"headersMore,omitempty"`
}

// SessionComparison 是两条 HTTP 会话的逐项对比。
type SessionComparison struct {
	A        string          `json:"a"`
	B        string          `json:"b"`
	Request  PartComparison  `json:"request"`
	Response *PartComparison `json:"response,omitempty"`
	// ResponseNote 说明一侧没有响应。
	ResponseNote string `json:"responseNote,omitempty"`
}

// CompareSessions 逐项对比两条已结束的 HTTP 会话。两侧共用一个脱敏器，脱敏值的指纹可以互相比较。
func (s *Service) CompareSessions(a, b string, opts AgentDetailOptions) (*SessionComparison, error) {
	fa, err := s.finishedFlow(a)
	if err != nil {
		return nil, err
	}
	fb, err := s.finishedFlow(b)
	if err != nil {
		return nil, err
	}
	return compareFlows(fa, fb, s.agentTexts, NewAgentRedactor(opts.Fields, opts.Reveal)), nil
}

// compareFlows 对比两个 Flow。cache 为 nil 时不缓存转码、脱敏后的正文：试运行插件时的副本用完即弃。
func compareFlows(fa, fb *flow.Flow, cache *agentTextCache, r *AgentRedactor) *SessionComparison {
	out := &SessionComparison{A: fa.ID, B: fb.ID}
	out.Request = PartComparison{Line: requestLineChanges(fa, fb, r)}
	out.Request.Query, out.Request.QueryMore, out.Request.Headers, out.Request.HeadersMore = queryAndHeaderChanges(
		fa.Request.URL, fb.Request.URL, flow.OrderedRequestHeaders(fa.Request), flow.OrderedRequestHeaders(fb.Request), r)
	out.Request.Body = compareBodies(
		requestBody(fa).cacheTexts(cache, fa, BodySideRequest),
		requestBody(fb).cacheTexts(cache, fb, BodySideRequest), r)

	switch ra, rb := fa.Response, fb.Response; {
	case ra == nil && rb == nil:
		out.ResponseNote = "neither side has a response"
	case ra == nil || rb == nil:
		out.ResponseNote = "only " + pick(ra != nil, "A", "B") + " has a response"
	default:
		p := &PartComparison{}
		if ra.Status != rb.Status {
			p.Line = []FieldChange{{Name: "status", Change: ChangeChanged, A: strconv.Itoa(ra.Status), B: strconv.Itoa(rb.Status)}}
		}
		_, _, p.Headers, p.HeadersMore = queryAndHeaderChanges("", "", flow.OrderedResponseHeaders(ra), flow.OrderedResponseHeaders(rb), r)
		p.Body = compareBodies(
			responseBody(ra).cacheTexts(cache, fa, BodySideResponse),
			responseBody(rb).cacheTexts(cache, fb, BodySideResponse), r)
		out.Response = p
	}
	return out
}

func pick(first bool, a, b string) string {
	if first {
		return a
	}
	return b
}

// finishedFlow 取已结束的会话：进行中的会话正文还在写入，没法对比。
func (s *Service) finishedFlow(id string) (*flow.Flow, error) {
	f, _, pending, ok := s.sessions.stableView(id)
	switch {
	case !ok:
		return nil, s.missingSession(id)
	case pending:
		return nil, agentErrorf("session %s is still in progress; compare it after it finishes", id)
	case f.Request == nil:
		return nil, agentErrorf("session %s has no request", id)
	}
	return f, nil
}

func requestLineChanges(a, b *flow.Flow, r *AgentRedactor) []FieldChange {
	ua, ub := parseURLOrEmpty(a.Request.URL), parseURLOrEmpty(b.Request.URL)
	var out []FieldChange
	for _, item := range []struct{ name, a, b string }{
		{"method", a.Request.Method, b.Request.Method},
		{"scheme", ua.Scheme, ub.Scheme},
		{"host", ua.Host, ub.Host},
		{"path", ua.EscapedPath(), ub.EscapedPath()},
		{"error", r.ErrorText(agentErrorText(a.Error, a.State == flow.StateBlocked), a.Request.URL),
			r.ErrorText(agentErrorText(b.Error, b.State == flow.StateBlocked), b.Request.URL)},
	} {
		if c, ok := change(item.name, item.a, item.b); ok {
			out = append(out, c)
		}
	}
	return out
}

func parseURLOrEmpty(raw string) *url.URL {
	u, err := url.Parse(raw)
	if err != nil {
		return &url.URL{}
	}
	return u
}

// change 比较一项单值，值为空的一侧算没有这一项。
func change(name, a, b string) (FieldChange, bool) {
	switch {
	case a == b:
		return FieldChange{}, false
	case a == "":
		return FieldChange{Name: name, Change: ChangeAdded, B: b}, true
	case b == "":
		return FieldChange{Name: name, Change: ChangeRemoved, A: a}, true
	}
	return FieldChange{Name: name, Change: ChangeChanged, A: a, B: b}, true
}

// queryAndHeaderChanges 对比查询参数与头部，两者合计最多列 maxCompareChanges 条，各自返回没列出的条数。
// 头名不区分大小写，多值逐个比较。
func queryAndHeaderChanges(urlA, urlB string, ha, hb [][2]string, r *AgentRedactor) (query []FieldChange, queryMore int, headers []FieldChange, headersMore int) {
	if urlA != "" || urlB != "" {
		query, queryMore = clipChanges(multiValueChanges(queryPairs(urlA, r), queryPairs(urlB, r), false), maxCompareChanges)
	}
	headers, headersMore = clipChanges(multiValueChanges(redactPairs(ha, r), redactPairs(hb, r), true), maxCompareChanges-len(query))
	return query, queryMore, headers, headersMore
}

func clipChanges(c []FieldChange, limit int) ([]FieldChange, int) {
	if len(c) <= limit {
		return c, 0
	}
	return c[:limit], len(c) - limit
}

// queryPairs 拆出查询参数并按参数名脱敏。不从脱敏后的 URL 解析：占位文本里的 # 会被当成片段的开始。
func queryPairs(rawURL string, r *AgentRedactor) [][2]string {
	rest, _, _ := strings.Cut(rawURL, "#")
	_, query, _ := strings.Cut(rest, "?")
	var out [][2]string
	for part := range strings.SplitSeq(query, "&") {
		if part == "" {
			continue
		}
		name, value, _ := strings.Cut(part, "=")
		name, _ = lenientQueryUnescape(name)
		value, _ = lenientQueryUnescape(value)
		out = append(out, [2]string{escapeInvalidUTF8(name), escapeInvalidUTF8(r.queryValue(name, value))})
	}
	return out
}

func redactPairs(pairs [][2]string, r *AgentRedactor) [][2]string {
	out := make([][2]string, len(pairs))
	for i, p := range pairs {
		out[i] = [2]string{p[0], escapeInvalidUTF8(r.Header(p[0], p[1]))}
	}
	return out
}

// multiValueChanges 按名对比多值的键值对：两侧都有的值相互抵消，剩下各一个时算改动，其余算增删。
// foldNames 为真时名字不区分大小写，报告里用 A 侧（没有时 B 侧）的写法。
func multiValueChanges(a, b [][2]string, foldNames bool) []FieldChange {
	key := func(name string) string {
		if foldNames {
			return strings.ToLower(name)
		}
		return name
	}
	type values struct {
		name string
		a, b []string
	}
	byKey := map[string]*values{}
	var order []string
	add := func(pairs [][2]string, side func(*values) *[]string) {
		for _, p := range pairs {
			k := key(p[0])
			v, ok := byKey[k]
			if !ok {
				v = &values{name: p[0]}
				byKey[k] = v
				order = append(order, k)
			}
			*side(v) = append(*side(v), p[1])
		}
	}
	add(a, func(v *values) *[]string { return &v.a })
	add(b, func(v *values) *[]string { return &v.b })
	slices.Sort(order)
	var out []FieldChange
	for _, k := range order {
		v := byKey[k]
		onlyA, onlyB := multisetMinus(v.a, v.b), multisetMinus(v.b, v.a)
		if len(onlyA) == 1 && len(onlyB) == 1 {
			out = append(out, FieldChange{Name: v.name, Change: ChangeChanged, A: onlyA[0], B: onlyB[0]})
			continue
		}
		for _, x := range onlyA {
			out = append(out, FieldChange{Name: v.name, Change: ChangeRemoved, A: x})
		}
		for _, x := range onlyB {
			out = append(out, FieldChange{Name: v.name, Change: ChangeAdded, B: x})
		}
	}
	return out
}

// multisetMinus 返回 a 里去掉 b 中同样个数的值后剩下的值，保持 a 的顺序。
func multisetMinus(a, b []string) []string {
	left := map[string]int{}
	for _, x := range b {
		left[x]++
	}
	var out []string
	for _, x := range a {
		if left[x] > 0 {
			left[x]--
			continue
		}
		out = append(out, x)
	}
	return out
}

// bodySide 是一侧正文参与对比的形态。
type bodySide struct {
	size int64
	// withheld 是没给出正文的原因。
	withheld string
	binary   bool
	json     bool
	// text 是不超过 maxCompareBodyBytes 的整段文本（已脱敏）；更大的正文与二进制只有 digest。
	text   string
	whole  bool
	digest [sha256.Size]byte
}

// readBodySide 读出一侧正文。二进制正文只在与另一侧等长时算摘要，长度不同已足以判定不同。
func readBodySide(b *agentBody, otherSize int64, r *AgentRedactor) bodySide {
	side := bodySide{size: b.size}
	if b.size == 0 {
		return side
	}
	info, err := classifyBody(b)
	if err != nil {
		side.withheld = err.Error()
		return side
	}
	if info.class == bodyBinary {
		side.binary = true
		if b.size != otherSize {
			return side
		}
		if err := digestBody(b, &side.digest); err != nil {
			side.withheld = err.Error()
		}
		return side
	}
	src, err := b.openText(info, r)
	if err != nil {
		side.withheld = err.Error()
		return side
	}
	defer src.close()
	raw := make([]byte, min(src.size, maxCompareBodyBytes+1))
	n, err := src.r.ReadAt(raw, 0)
	if err != nil && !errors.Is(err, io.EOF) {
		side.withheld = "can't read the body: " + err.Error()
		return side
	}
	if int64(n) <= maxCompareBodyBytes && int64(n) == src.size {
		side.text, side.whole, side.json = strings.TrimPrefix(string(raw[:n]), byteOrderMark), true, info.json
		return side
	}
	h := sha256.New()
	if _, err := io.Copy(h, io.NewSectionReader(src.r, 0, src.size)); err != nil {
		side.withheld = "can't read the body: " + err.Error()
		return side
	}
	h.Sum(side.digest[:0])
	return side
}

// digestBody 算原始字节的摘要，用来判断两侧是否相同。
func digestBody(b *agentBody, out *[sha256.Size]byte) error {
	ra, done, err := b.open()
	if err != nil {
		return err
	}
	defer done()
	h := sha256.New()
	if _, err := io.Copy(h, io.NewSectionReader(ra, 0, b.size)); err != nil {
		return agentErrorf("can't read the body: %v", err)
	}
	h.Sum(out[:0])
	return nil
}

func (s bodySide) sum() [sha256.Size]byte {
	if s.whole {
		return sha256.Sum256([]byte(s.text))
	}
	return s.digest
}

// compareBodies 对比两侧正文，两侧都没有正文时返回 nil。
func compareBodies(a, b *agentBody, r *AgentRedactor) *BodyComparison {
	if a.size == 0 && b.size == 0 {
		return nil
	}
	sa, sb := readBodySide(a, b.size, r), readBodySide(b, a.size, r)
	out := &BodyComparison{SizeA: sa.size, SizeB: sb.size}
	switch {
	case sa.size == 0 || sb.size == 0:
		out.Note = "only " + pick(sa.size > 0, "A", "B") + " has a body"
	case sa.withheld != "" || sb.withheld != "":
		out.Mode = BodyCompareWithheld
		out.Note = withheldNote(sa.withheld, sb.withheld)
	case sa.binary || sb.binary:
		out.Mode = BodyCompareBinary
		out.Same = sa.binary && sb.binary && sa.size == sb.size && sa.digest == sb.digest
	case sa.sum() == sb.sum():
		out.Same = true
	case !sa.whole || !sb.whole:
		out.Mode = BodyCompareText
		out.Note = "a body is over " + strconv.Itoa(maxCompareBodyBytes) + " bytes, so only whether they differ is compared"
	case sa.json && sb.json:
		if changes, more, ok := jsonChanges(sa.text, sb.text); ok {
			out.Mode, out.Changes, out.More = BodyCompareJSON, changes, more
			if len(changes) == 0 {
				out.Note = "the JSON values are equal; only formatting or key order differs"
			}
			break
		}
		fallthrough
	default:
		out.Mode = BodyCompareText
		out.Lines, out.More, out.Note = lineDiff(sa.text, sb.text)
	}
	if out.Same {
		out.Mode = ""
	}
	return out
}

func withheldNote(a, b string) string {
	var parts []string
	if a != "" {
		parts = append(parts, "A: "+a)
	}
	if b != "" {
		parts = append(parts, "B: "+b)
	}
	return strings.Join(parts, "; ")
}

// jsonChanges 按 JSON Pointer 列出两段 JSON 的不同之处，数组按下标对比。任一侧解析失败时 ok=false。
func jsonChanges(a, b string) (changes []FieldChange, more int, ok bool) {
	va, errA := decodeJSONValue(a)
	vb, errB := decodeJSONValue(b)
	if errA != nil || errB != nil {
		return nil, 0, false
	}
	c := &jsonDiffer{}
	c.walk("", va, vb)
	return c.out, c.more, true
}

func decodeJSONValue(text string) (any, error) {
	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	return v, nil
}

type jsonDiffer struct {
	out  []FieldChange
	more int
}

func (d *jsonDiffer) emit(c FieldChange) {
	if len(d.out) == maxCompareChanges {
		d.more++
		return
	}
	d.out = append(d.out, c)
}

func (d *jsonDiffer) walk(ptr string, a, b any) {
	switch x := a.(type) {
	case map[string]any:
		if y, ok := b.(map[string]any); ok {
			d.walkObject(ptr, x, y)
			return
		}
	case []any:
		if y, ok := b.([]any); ok {
			d.walkArray(ptr, x, y)
			return
		}
	}
	if ja, jb := compactJSON(a), compactJSON(b); ja != jb {
		d.emit(FieldChange{Name: pointerOrRoot(ptr), Change: ChangeChanged, A: ja, B: jb})
	}
}

func (d *jsonDiffer) walkObject(ptr string, a, b map[string]any) {
	keys := make([]string, 0, len(a)+len(b))
	for k := range a {
		keys = append(keys, k)
	}
	for k := range b {
		if _, ok := a[k]; !ok {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	for _, k := range keys {
		child := ptr + "/" + escapePointerToken(k)
		va, inA := a[k]
		vb, inB := b[k]
		switch {
		case !inB:
			d.emit(FieldChange{Name: child, Change: ChangeRemoved, A: compactJSON(va)})
		case !inA:
			d.emit(FieldChange{Name: child, Change: ChangeAdded, B: compactJSON(vb)})
		default:
			d.walk(child, va, vb)
		}
	}
}

func (d *jsonDiffer) walkArray(ptr string, a, b []any) {
	for i := range max(len(a), len(b)) {
		child := ptr + "/" + strconv.Itoa(i)
		switch {
		case i >= len(b):
			d.emit(FieldChange{Name: child, Change: ChangeRemoved, A: compactJSON(a[i])})
		case i >= len(a):
			d.emit(FieldChange{Name: child, Change: ChangeAdded, B: compactJSON(b[i])})
		default:
			d.walk(child, a[i], b[i])
		}
	}
}

// compactJSON 把一个值写回紧凑的 JSON，截到 maxCompareLineChars。
func compactJSON(v any) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.Encode(v)
	return truncateText(strings.TrimSuffix(buf.String(), "\n"), maxCompareLineChars)
}

// truncateText 截到 n 字节以内，不切开多字节字符，截掉时加省略号。
func truncateText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return string(trimIncompleteRune([]byte(s[:n]))) + "…"
}

// lineDiff 给出两段文本的行 diff，只列不同的行。去掉首尾相同的行后按最长公共子序列对齐中间部分；
// 中间部分太大时只说明不同的行范围。
func lineDiff(a, b string) (lines []string, more int, note string) {
	la, lb := strings.Split(a, "\n"), strings.Split(b, "\n")
	pre := 0
	for pre < len(la) && pre < len(lb) && la[pre] == lb[pre] {
		pre++
	}
	suf := 0
	for suf < len(la)-pre && suf < len(lb)-pre && la[len(la)-1-suf] == lb[len(lb)-1-suf] {
		suf++
	}
	ma, mb := la[pre:len(la)-suf], lb[pre:len(lb)-suf]
	if len(ma)*len(mb) > maxLineDiffCells {
		return nil, 0, "lines " + strconv.Itoa(pre+1) + "–" + strconv.Itoa(pre+len(ma)) + " of A and " +
			strconv.Itoa(pre+1) + "–" + strconv.Itoa(pre+len(mb)) + " of B differ; too many lines to align"
	}
	for _, op := range alignLines(ma, mb) {
		if len(lines) == maxCompareChanges {
			more++
			continue
		}
		lines = append(lines, op.format(pre))
	}
	return lines, more, ""
}

// lineOp 是行 diff 里的一行：del 为真时是 A 独有的第 i 行，否则是 B 独有的第 i 行（从 0 数）。
type lineOp struct {
	del  bool
	i    int
	text string
}

func (op lineOp) format(offset int) string {
	sign := "+"
	if op.del {
		sign = "-"
	}
	return sign + strconv.Itoa(offset+op.i+1) + "| " + truncateText(op.text, maxCompareLineChars)
}

// alignLines 按最长公共子序列给出两侧独有的行，同一处的删除排在新增之前。
func alignLines(a, b []string) []lineOp {
	n, m := len(a), len(b)
	// lcs[i*(m+1)+j] 是 a[i:] 与 b[j:] 的最长公共子序列长度。
	lcs := make([]int32, (n+1)*(m+1))
	at := func(i, j int) int32 { return lcs[i*(m+1)+j] }
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if a[i] == b[j] {
				lcs[i*(m+1)+j] = at(i+1, j+1) + 1
			} else {
				lcs[i*(m+1)+j] = max(at(i+1, j), at(i, j+1))
			}
		}
	}
	var ops []lineOp
	i, j := 0, 0
	for i < n || j < m {
		switch {
		case i < n && j < m && a[i] == b[j]:
			i, j = i+1, j+1
		case j == m || i < n && at(i+1, j) >= at(i, j+1):
			ops = append(ops, lineOp{del: true, i: i, text: a[i]})
			i++
		default:
			ops = append(ops, lineOp{i: j, text: b[j]})
			j++
		}
	}
	return ops
}
