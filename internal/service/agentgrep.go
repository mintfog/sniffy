// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package service

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// grepDefaultMatches 与 grepMaxMatches 是一次检索给出的结果条数：短行一行一条，长行一个匹配一条。
	grepDefaultMatches = 20
	grepMaxMatches     = 200
	// grepMaxContext 是匹配行前后最多附带的行数。
	grepMaxContext = 5
	// grepLineBytes 是按行检索时一行的最大长度，更长的行（压缩过的 JS、单行 JSON）按此切段，
	// 跨段的匹配会漏掉。
	grepLineBytes = 64 << 10
	// grepSnippetBytes 是匹配两侧各保留的字节数，grepMatchBytes 是匹配本身最多显示的长度，
	// grepContextBytes 是上下文行保留的长度。
	grepSnippetBytes = 80
	grepMatchBytes   = 160
	grepContextBytes = 160
	// grepShortLine 以内的行整行输出一次，行里的多个匹配只列出偏移。
	grepShortLine = 2*grepSnippetBytes + grepMatchBytes
	// grepListedHits 是短行后面最多列出的匹配偏移数。
	grepListedHits = 8
	// grepOutputBytes 是一次检索输出的大致上限，与匹配数一样用完即停，给出续扫的偏移。
	grepOutputBytes = 24 << 10
)

// grepBudget 是一次检索的扫描预算，与会话查询的预算一致；用完时给出续扫的偏移。
var grepBudget = struct {
	bytes int64
	time  time.Duration
}{DefaultScanBudget.TotalBodyBytes, DefaultScanBudget.Time}

func readGrep(res *BodyReadResult, b *agentBody, info bodyInfo, r *AgentRedactor, req BodyReadRequest) error {
	if req.Pattern == "" {
		return agentErrorf("grep mode needs a pattern (RE2 syntax; prefix (?i) to ignore case)")
	}
	re, insts, err := compilePattern(req.Pattern)
	if err != nil {
		return agentErrorf("invalid pattern: %v", err)
	}
	if insts > maxRegexInsts {
		return agentErrorf("the pattern compiles to more than %d instructions; use smaller repetition counts or fewer alternatives", maxRegexInsts)
	}
	src, err := b.openText(info, r)
	if err != nil {
		return err
	}
	defer src.close()
	if req.Offset < 0 || req.Offset > src.size {
		return agentErrorf("offset %d is outside the text, which is %d bytes", req.Offset, src.size)
	}
	// 续扫点可能落在行中间：从行首开始匹配，^ 与零宽匹配才不会出错，再丢掉续扫点之前的匹配。
	start, err := lineStart(src.r, req.Offset)
	if err != nil {
		return err
	}
	g := &grepper{
		re:      re,
		context: min(max(req.Context, 0), grepMaxContext),
		left:    limitOr(req.MaxMatches, grepDefaultMatches, grepMaxMatches),
		from:    req.Offset,
	}
	next := g.scan(io.NewSectionReader(src.r, start, src.size-start), start)
	if g.err != nil {
		return g.err
	}
	res.Text, res.Matches = g.out.String(), g.matches
	res.Offset, res.Total, res.Transformed = req.Offset, src.size, src.transformed
	if next < src.size {
		res.More, res.NextOffset = true, next
	}
	return nil
}

// grepper 逐行检索，记下匹配与上下文。
type grepper struct {
	re      *regexp.Regexp
	context int
	left    int
	matches int
	out     strings.Builder
	err     error
	// from 是本次的起始偏移，早于它的匹配上一次已经给出。
	from int64

	// before 是最近的上下文行，after 是匹配之后还要输出的上下文行数。
	before []grepLine
	after  int
	// printedEnd 是已输出的最后一行的终点，与下一组之间有间隔时加分隔线。
	printedEnd int64
	// resume 是匹配数或输出预算用完时下一次的起点：同一行里可能还有没输出的匹配。
	resume int64
}

type grepLine struct {
	offset int64
	end    int64 // 含换行符的行尾
	text   []byte
}

// lineStart 返回 off 所在行的行首，最多往回找 grepLineBytes 字节。
func lineStart(r io.ReaderAt, off int64) (int64, error) {
	window := min(off, grepLineBytes)
	if window == 0 {
		return off, nil
	}
	buf := make([]byte, window)
	if _, err := r.ReadAt(buf, off-window); err != nil && !errors.Is(err, io.EOF) {
		return 0, agentErrorf("can't read the body: %v", err)
	}
	return off - window + int64(bytes.LastIndexByte(buf, '\n')+1), nil
}

// scan 从 base 偏移开始逐行检索，返回下一次应当开始的偏移：读完时是文本末尾，
// 匹配数或输出预算用完时是 resume，扫描预算用完时是下一行的起点。
func (g *grepper) scan(r io.Reader, base int64) int64 {
	br := bufio.NewReaderSize(r, grepLineBytes)
	deadline := time.Now().Add(grepBudget.time)
	offset, scanned := base, int64(0)
	g.printedEnd = -1
	for {
		exhausted := scanned >= grepBudget.bytes || time.Now().After(deadline)
		if g.left == 0 && (g.after == 0 || exhausted) {
			return g.resume
		}
		if exhausted {
			return offset
		}
		line, err := br.ReadSlice('\n')
		if len(line) > 0 {
			end := offset + int64(len(line))
			g.line(grepLine{offset: offset, end: end, text: trimLineEnd(line)})
			offset, scanned = end, scanned+int64(len(line))
		}
		if errors.Is(err, io.EOF) {
			if g.left == 0 {
				return g.resume
			}
			return offset
		}
		if err != nil && !errors.Is(err, bufio.ErrBufferFull) {
			g.err = agentErrorf("can't read the body: %v", err)
			return offset
		}
	}
}

func (g *grepper) line(l grepLine) {
	hits := g.find(l)
	switch {
	case len(hits) > 0:
		g.flushBefore(l)
		g.writeHits(l, hits)
		g.printedEnd = l.end
		g.after = g.context
	case g.after > 0:
		g.writeContext(l)
		g.after--
	default:
		g.remember(l)
	}
}

// find 返回本行起点不早于 g.from 的匹配：短行整行算一条结果，返回全部匹配；长行每个匹配算一条，至多 g.left 个。
func (g *grepper) find(l grepLine) [][]int {
	if g.left == 0 {
		return nil
	}
	limit := g.left
	if len(l.text) <= grepShortLine {
		limit = -1
	}
	if l.offset >= g.from {
		return g.re.FindAllIndex(l.text, limit)
	}
	hits := g.re.FindAllIndex(l.text, -1)
	skip := int(g.from - l.offset)
	for len(hits) > 0 && hits[0][0] < skip {
		hits = hits[1:]
	}
	if limit >= 0 {
		hits = hits[:min(len(hits), limit)]
	}
	return hits
}

// writeHits 输出一行的匹配，记下续扫点；输出预算用完时与匹配数用完一样停下。
func (g *grepper) writeHits(l grepLine, hits [][]int) {
	if len(l.text) <= grepShortLine {
		g.writeLine(l, hits)
		g.matches += len(hits)
		g.left--
		g.resume = l.offset + int64(resumeAfter(l.text, hits[len(hits)-1]))
	} else {
		for _, h := range hits {
			g.writeMatch(l, h)
			g.matches++
			g.left--
			g.resume = l.offset + int64(resumeAfter(l.text, h))
			if g.out.Len() >= grepOutputBytes {
				break
			}
		}
	}
	if g.out.Len() >= grepOutputBytes {
		g.left = 0
	}
}

// writeLine 整行输出一个短行，偏移是第一个匹配的起点，其余匹配的偏移列在行后。
func (g *grepper) writeLine(l grepLine, hits [][]int) {
	fmt.Fprintf(&g.out, "@%d: %s", l.offset+int64(hits[0][0]), cleanSnippet(l.text))
	if len(hits) > 1 {
		g.out.WriteString("  [matches at")
		for _, h := range hits[:min(len(hits), grepListedHits)] {
			fmt.Fprintf(&g.out, " @%d", l.offset+int64(h[0]))
		}
		if extra := len(hits) - grepListedHits; extra > 0 {
			fmt.Fprintf(&g.out, " and %d more", extra)
		}
		g.out.WriteString("]")
	}
	g.out.WriteString("\n")
}

// resumeAfter 返回匹配之后下一次开始的行内位置。零宽匹配往前进一个字符，免得下一次在原地重复同一个匹配。
func resumeAfter(text []byte, hit []int) int {
	if hit[1] > hit[0] {
		return hit[1]
	}
	if hit[0] >= len(text) {
		return hit[0] + 1
	}
	_, size := utf8.DecodeRune(text[hit[0]:])
	return hit[0] + size
}

// remember 保留最近 context 行，供下一个匹配输出前文。ReadSlice 的切片会被覆盖，须复制。
func (g *grepper) remember(l grepLine) {
	if g.context == 0 {
		return
	}
	l.text = append([]byte(nil), l.text[:min(len(l.text), grepContextBytes)]...)
	if len(g.before) == g.context {
		g.before = append(g.before[:0], g.before[1:]...)
	}
	g.before = append(g.before, l)
}

// flushBefore 输出匹配行 l 之前保留的上下文；与上一组输出不相邻时先加分隔线。
func (g *grepper) flushBefore(l grepLine) {
	first := l.offset
	if len(g.before) > 0 {
		first = g.before[0].offset
	}
	if g.context > 0 && g.printedEnd >= 0 && first > g.printedEnd {
		g.out.WriteString("--\n")
	}
	for _, l := range g.before {
		g.writeContext(l)
	}
	g.before = g.before[:0]
}

func (g *grepper) writeContext(l grepLine) {
	text := l.text[:min(len(l.text), grepContextBytes)]
	fmt.Fprintf(&g.out, "@%d- %s\n", l.offset, cleanSnippet(text))
	g.printedEnd = l.end
}

// writeMatch 输出长行里的一个匹配及两侧各 grepSnippetBytes 字节，过长的匹配只显示开头 grepMatchBytes 字节；
// 偏移是匹配本身的起点。
func (g *grepper) writeMatch(l grepLine, hit []int) {
	end := min(hit[1], hit[0]+grepMatchBytes)
	from, to := max(hit[0]-grepSnippetBytes, 0), min(end+grepSnippetBytes, len(l.text))
	if end < hit[1] {
		to = end
	}
	prefix, suffix := "", ""
	if from > 0 {
		from, prefix = from+leadingContinuationBytes(l.text[from:]), "…"
	}
	if to < len(l.text) {
		to, suffix = from+len(trimIncompleteRune(l.text[from:to])), "…"
	}
	fmt.Fprintf(&g.out, "@%d: %s%s%s\n", l.offset+int64(hit[0]), prefix, cleanSnippet(l.text[from:to]), suffix)
}

// trimLineEnd 去掉行尾的 \n 或 \r\n，$ 因此能匹配行尾。
func trimLineEnd(line []byte) []byte {
	line = bytes.TrimSuffix(line, []byte("\n"))
	return bytes.TrimSuffix(line, []byte("\r"))
}

func cleanSnippet(b []byte) string {
	return strings.ToValidUTF8(string(b), "\uFFFD")
}
