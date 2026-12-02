// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package service

import (
	"bytes"
	"regexp"
	"regexp/syntax"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// SearchFields 与 SearchOps 是条件可用的字段与匹配方式；标记色只存在于前端，不在其中。
var (
	SearchFields = []string{
		"all", "url", "host", "path", "method", "status", "bizCode", "bizMessage", "reqType", "resType",
		"reqHeader", "resHeader", "reqBody", "resBody", "process", "clientIP", "execution", "error",
	}
	SearchOps = []string{
		"contains", "notContains", "equals", "notEquals", "startsWith", "endsWith",
		"wildcard", "notWildcard", "regex", "notRegex",
	}
)

// 单条会话的匹配耗时靠这几个上限约束：字面量与只含 * 的通配符对文本线性；
// 正则的最坏耗时与编译后的指令数成正比（256 KiB 正文上每条指令约 2ms），按整次查询合计；
// 带 ? 的通配段要逐位置比较，限制段长。
const (
	maxConditions     = 32
	maxConditionValue = 1 << 10
	// maxRegexInsts 是一次查询里所有正则条件合计的指令数。
	maxRegexInsts = 512
	// maxGlobWildSegment 是含 ? 的通配段最多的字符数。
	maxGlobWildSegment = 64
)

// textMatcher 对一段文本做不区分大小写的匹配，取反由调用方处理。
// 一次查询只在一个 goroutine 上使用，buf 是复用的小写化缓冲。
type textMatcher struct {
	op string
	// lower 是字面量取值的小写形态。ASCII 取值逐字节折叠；含非 ASCII 时 unicode 为真，
	// 文本先按 Unicode 小写化再比较。
	lower   []byte
	unicode bool
	re      *regexp.Regexp
	insts   int
	// glob 是通配符按 * 切开的各段，已小写。
	glob [][]byte
	buf  []byte
}

func positiveOp(op string) string {
	switch op {
	case "notContains":
		return "contains"
	case "notEquals":
		return "equals"
	case "notWildcard":
		return "wildcard"
	case "notRegex":
		return "regex"
	}
	return op
}

func newTextMatcher(op, v string) (*textMatcher, error) {
	m := &textMatcher{op: positiveOp(op)}
	switch m.op {
	case "regex":
		re, insts, err := compileRegex(v)
		if err != nil {
			return nil, queryErrorf("invalid regex %q: %v (RE2 syntax)", v, err)
		}
		m.re, m.insts = re, insts
	case "wildcard":
		m.glob = bytes.Split(bytes.ToLower([]byte(v)), []byte("*"))
		for _, seg := range m.glob {
			if n := utf8.RuneCount(seg); n > maxGlobWildSegment && bytes.ContainsRune(seg, '?') {
				return nil, queryErrorf("wildcard part %q has %d characters and a ?; parts with ? are limited to %d characters", seg, n, maxGlobWildSegment)
			}
		}
	default:
		m.lower = bytes.ToLower([]byte(v))
		m.unicode = !isASCII(v)
	}
	return m, nil
}

// compileRegex 按查询语义（不区分大小写）编译正则，并返回编译后的指令数。
func compileRegex(v string) (*regexp.Regexp, int, error) {
	return compilePattern("(?i)" + v)
}

// compilePattern 编译 RE2 正则，并返回编译后的指令数，供调用方限制匹配的计算量。
func compilePattern(src string) (*regexp.Regexp, int, error) {
	re, err := regexp.Compile(src)
	if err != nil {
		return nil, 0, err
	}
	tree, err := syntax.Parse(src, syntax.Perl)
	if err != nil {
		return nil, 0, err
	}
	prog, err := syntax.Compile(tree.Simplify())
	if err != nil {
		return nil, 0, err
	}
	return re, len(prog.Inst), nil
}

func (m *textMatcher) matchString(s string) bool {
	if m.re != nil {
		return m.re.MatchString(s)
	}
	return matchText(m, s)
}

func (m *textMatcher) matchBytes(b []byte) bool {
	if m.re != nil {
		return m.re.Match(b)
	}
	return matchText(m, b)
}

// matchText 是字面量与通配符的匹配，字符串与正文共用，正文不必复制成字符串。
// 需要小写化的文本先写进 buf，再交给 bytes 包的线性查找。
func matchText[S ~string | ~[]byte](m *textMatcher, s S) bool {
	switch {
	case m.op == "wildcard":
		return globMatch(m.glob, lowerUnicode(m, s))
	case m.unicode:
		return matchLiteral(m.op, lowerUnicode(m, s), m.lower)
	}
	n := len(m.lower)
	switch m.op {
	case "equals":
		return len(s) == n && foldEqualASCII(s, m.lower)
	case "startsWith":
		return len(s) >= n && foldEqualASCII(s[:n], m.lower)
	case "endsWith":
		return len(s) >= n && foldEqualASCII(s[len(s)-n:], m.lower)
	}
	return len(s) >= n && bytes.Contains(lowerInto(m, s), m.lower)
}

func matchLiteral(op string, text, lower []byte) bool {
	switch op {
	case "equals":
		return bytes.Equal(text, lower)
	case "startsWith":
		return bytes.HasPrefix(text, lower)
	case "endsWith":
		return bytes.HasSuffix(text, lower)
	}
	return bytes.Contains(text, lower)
}

// lowerInto 只折叠 ASCII 字母，与 foldEqualASCII 的规则一致。返回值引用 buf。
func lowerInto[S ~string | ~[]byte](m *textMatcher, s S) []byte {
	m.buf = m.buf[:0]
	for i := 0; i < len(s); i++ {
		m.buf = append(m.buf, lowerASCII(s[i]))
	}
	return m.buf
}

// lowerUnicode 按 Unicode 逐字符小写化，与界面的 toLowerCase 一致。返回值引用 buf。
func lowerUnicode[S ~string | ~[]byte](m *textMatcher, s S) []byte {
	m.buf = m.buf[:0]
	for i := 0; i < len(s); {
		if c := s[i]; c < utf8.RuneSelf {
			m.buf = append(m.buf, lowerASCII(c))
			i++
			continue
		}
		r, size := utf8.DecodeRune([]byte(s[i:min(i+utf8.UTFMax, len(s))]))
		m.buf = utf8.AppendRune(m.buf, unicode.ToLower(r))
		i += size
	}
	return m.buf
}

func isASCII[S ~string | ~[]byte](s S) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

func lowerASCII(c byte) byte {
	if 'A' <= c && c <= 'Z' {
		return c + 'a' - 'A'
	}
	return c
}

// foldEqualASCII 只折叠 ASCII 字母：与前端正则的 i 标志一致，K 这类会被 Unicode 折叠成
// ASCII 的字符不算相等。lower 须已是小写。
func foldEqualASCII[S ~string | ~[]byte](s S, lower []byte) bool {
	for i := 0; i < len(lower); i++ {
		if lowerASCII(s[i]) != lower[i] {
			return false
		}
	}
	return true
}

// globMatch 整串匹配：* 匹配任意串，? 匹配任意单个字符。首段贴住开头、末段贴住结尾，
// 中间各段取最左的出现位置，这对只含 * 的模式就是最优解，不需要回溯。
func globMatch(segs [][]byte, text []byte) bool {
	if len(segs) == 1 {
		end, ok := matchSegment(segs[0], text)
		return ok && end == len(text)
	}
	first, last := segs[0], segs[len(segs)-1]
	pos, ok := matchSegment(first, text)
	if !ok {
		return false
	}
	for _, seg := range segs[1 : len(segs)-1] {
		at, end := findSegment(seg, text[pos:])
		if at < 0 {
			return false
		}
		pos += end
	}
	tail := len(text) - runeOffsetFromEnd(text[pos:], utf8.RuneCount(last))
	if tail < pos {
		return false
	}
	end, ok := matchSegment(last, text[tail:])
	return ok && tail+end == len(text)
}

// matchSegment 判断 text 是否以 seg 开头（? 匹配一个字符），返回匹配段之后的偏移。
func matchSegment(seg, text []byte) (int, bool) {
	i := 0
	for _, r := range string(seg) {
		if i >= len(text) {
			return 0, false
		}
		got, size := utf8.DecodeRune(text[i:])
		if r != '?' && r != got {
			return 0, false
		}
		i += size
	}
	return i, true
}

// findSegment 返回 seg 在 text 中最左出现的起点与终点；不含 ? 时走 bytes.Index。
func findSegment(seg, text []byte) (at, end int) {
	if !bytes.Contains(seg, []byte("?")) {
		at = bytes.Index(text, seg)
		return at, at + len(seg)
	}
	for at = 0; at < len(text); {
		if n, ok := matchSegment(seg, text[at:]); ok {
			return at, at + n
		}
		_, size := utf8.DecodeRune(text[at:])
		at += size
	}
	return -1, 0
}

// runeOffsetFromEnd 返回 text 末尾 n 个字符占的字节数，不足 n 个时返回全长加一，表示放不下。
func runeOffsetFromEnd(text []byte, n int) int {
	off := 0
	for range n {
		if off >= len(text) {
			return len(text) + 1
		}
		_, size := utf8.DecodeLastRune(text[:len(text)-off])
		off += size
	}
	return off
}

// fieldMatcher 判断一条会话视图在某字段上是否有任一段文本命中。
type fieldMatcher[V any] func(v V, m *textMatcher, st *scanState) bool

// compileConditions 把条件编成一个谓词；没有生效条件时返回 nil。
// fields 是该会话类别支持的字段，取值为空白的条件与界面一样不参与过滤。
func compileConditions[V any](conds []QueryCondition, or bool, fields map[string]fieldMatcher[V]) (func(V, *scanState) bool, error) {
	type compiled struct {
		hit    fieldMatcher[V]
		m      *textMatcher
		negate bool
	}
	if len(conds) > maxConditions {
		return nil, queryErrorf("%d conditions given; the limit is %d", len(conds), maxConditions)
	}
	var list []compiled
	insts := 0
	for _, c := range conds {
		hit, ok := fields[c.Field]
		if !ok {
			return nil, queryErrorf("unknown or unsupported field %q; supported: %s", c.Field, strings.Join(supportedFields(fields), ", "))
		}
		if !slices.Contains(SearchOps, c.Op) {
			return nil, queryErrorf("unknown op %q; use one of %s", c.Op, strings.Join(SearchOps, ", "))
		}
		v := strings.TrimSpace(c.Value)
		if v == "" {
			continue
		}
		if len(v) > maxConditionValue {
			return nil, queryErrorf("condition value for %q is %d bytes; the limit is %d", c.Field, len(v), maxConditionValue)
		}
		m, err := newTextMatcher(c.Op, v)
		if err != nil {
			return nil, err
		}
		if insts += m.insts; insts > maxRegexInsts {
			return nil, queryErrorf("the regex conditions compile to more than %d instructions together; use smaller repetition counts or fewer alternatives", maxRegexInsts)
		}
		list = append(list, compiled{hit: hit, m: m, negate: positiveOp(c.Op) != c.Op})
	}
	if len(list) == 0 {
		return nil, nil
	}
	return func(v V, st *scanState) bool {
		for _, c := range list {
			// 超时放弃时这条会话不计入结果，返回值不再使用。
			if st.interrupt() {
				return false
			}
			if (c.hit(v, c.m, st) != c.negate) == or {
				return or
			}
		}
		return !or
	}, nil
}

func supportedFields[V any](fields map[string]fieldMatcher[V]) []string {
	out := make([]string, 0, len(fields))
	for _, f := range SearchFields {
		if _, ok := fields[f]; ok {
			out = append(out, f)
		}
	}
	return out
}

func hitText(s string, m *textMatcher) bool { return s != "" && m.matchString(s) }

func hitAnyText(list []string, m *textMatcher) bool {
	for _, s := range list {
		if m.matchString(s) {
			return true
		}
	}
	return false
}

func hitBody(text []byte, m *textMatcher) bool { return len(text) > 0 && m.matchBytes(text) }

// searchableBody 与界面一致只搜可作文本预览的正文：整条是二进制或非法 UTF-8 时不参与（返回 nil），
// 落盘的透传正文不在内存里，同样不参与。超过每条上限的正文只取前段，并记入扫描预算。
func searchableBody(b []byte, st *scanState) []byte {
	if previewBody(b) == nil {
		return nil
	}
	return trimIncompleteRune(st.takeBody(b))
}

// trimIncompleteRune 去掉截断处残留的半个 UTF-8 字符。
func trimIncompleteRune(b []byte) []byte {
	for i := 1; i < utf8.UTFMax && i <= len(b); i++ {
		if utf8.RuneStart(b[len(b)-i]) {
			if !utf8.FullRune(b[len(b)-i:]) {
				return b[:len(b)-i]
			}
			break
		}
	}
	return b
}

// latin1 与详情页一致：非 UTF-8 的头值按 Latin-1 还原后参与匹配。
func latin1(s string) string {
	if utf8.ValidString(s) {
		return s
	}
	var buf bytes.Buffer
	buf.Grow(len(s) * 2)
	for i := 0; i < len(s); i++ {
		buf.WriteRune(rune(s[i]))
	}
	return buf.String()
}
