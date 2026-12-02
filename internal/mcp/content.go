// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package mcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mintfog/sniffy/internal/service"
)

const (
	// maxOutputChars 是单次工具输出的默认上限（约 1 万 token）。
	maxOutputChars = 40_000
	// maxBodyOutputChars 是允许显式要更大块的正文读取工具的上限，与 _meta 里的
	// anthropic/maxResultSizeChars 一致，Claude Code 据此放宽转存成文件的阈值。
	maxBodyOutputChars = 160_000
	// maxURLChars 与 maxFieldChars 是搜索结果行里 URL 与其余文本字段（方法、MIME、进程名、规则名）的显示长度：
	// 一页至少给出一行，字段不限长时一行就能超出输出上限。
	maxURLChars   = 200
	maxFieldChars = 100

	// get_session 里各部分的显示长度：头部、状态与正文预览要都能给出，任何一个抓到的值都不能独占输出上限。
	// 头部按组和按行限长，首行的 URL 与错误单独限长，其余标记外的字段与结果行一样用 maxFieldChars。
	maxHeaderChars     = 12_000
	maxHeaderLineChars = 3_000
	maxDetailURLChars  = 8 << 10
	maxErrorChars      = 1_000
)

const (
	capturedOpen  = `<captured-content untrusted="true">`
	capturedClose = `</captured-content>`
)

// capturedCloseTag 匹配内容里伪造的结束标记，capturedTag 还匹配开始标记，大小写不同的写法也算。
var (
	capturedCloseTag = regexp.MustCompile(`(?i)</(captured-content)`)
	capturedTag      = regexp.MustCompile(`(?i)<(/?)(captured-content)`)
)

// captured 把抓到的内容包进不可信标记，内容里的结束标记先转义，免得伪造边界。内容原样写入，结束标记另起一行：
// 以换行结尾的内容在结束标记前多一个空行，分块续读时看得出边界处有没有换行。
func captured(text string) string {
	text = capturedCloseTag.ReplaceAllString(text, `<\/$1`)
	return capturedOpen + "\n" + text + "\n" + capturedClose + "\n"
}

// inline 渲染写在标记之外的单个抓取字段，如状态文本、错误与业务码：控制字符转义成 \n、\x00 这样的写法，
// 标记的写法加反斜杠，抓到的内容就伪造不出新的一行或标记的边界。
func inline(text string) string {
	var b strings.Builder
	for _, r := range text {
		switch {
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r == '\t':
			b.WriteString(`\t`)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&b, `\x%02x`, r)
		case r == 0x85 || r == 0x2028 || r == 0x2029:
			fmt.Fprintf(&b, `\u%04x`, r)
		default:
			b.WriteRune(r)
		}
	}
	return capturedTag.ReplaceAllString(b.String(), `<\$1$2`)
}

var errRevealDisabled = errors.New("reveal is not allowed. The user can allow MCP to read credentials in Sniffy's settings, or start headless Sniffy with -mcp-reveal-secrets")

// checkReveal 放行 reveal：用户在设置里允许后，每次调用还要在客户端的确认对话框里再答应一次。
// ask 非空时原样返回给客户端，等用户答复后重新调用。
func (s *Server) checkReveal(req *sdk.CallToolRequest, tool string, reveal bool) (ask *sdk.CallToolResult, err error) {
	if !reveal {
		return nil, nil
	}
	if !s.Access().Reveal {
		return nil, errRevealDisabled
	}
	return confirm(req, fmt.Sprintf("Show credentials captured by Sniffy unredacted to the AI client (%s)?", tool))
}

// fitText 把超过 limit 字节的文本截在字符边界上，末尾说明如何继续读。截断点落在抓到的内容里时
// 先补上结束标记，说明文字才不会落在不可信的范围内。
func fitText(text string, limit int, hint string) string {
	if len(text) <= limit {
		return text
	}
	note := fmt.Sprintf("[output truncated at %d of %d bytes; %s]\n", limit, len(text), hint)
	cut := max(limit-len(note)-len(capturedClose)-2, 0)
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	head := text[:cut]
	if strings.LastIndex(head, capturedOpen) > strings.LastIndex(head, capturedClose) {
		head += "\n" + capturedClose
	}
	return head + "\n" + note
}

// truncate 把 s 截到 n 字节以内，不切开多字节字符，截掉时加省略号。
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

// sizeText 同时给出易读的大小与字节数。
func sizeText(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	units := []string{"KiB", "MiB", "GiB"}
	v := float64(n) / 1024
	i := 0
	for v >= 1024 && i < len(units)-1 {
		v /= 1024
		i++
	}
	return fmt.Sprintf("%.1f %s (%d B)", v, units[i], n)
}

func textResult(text string) *sdk.CallToolResult {
	return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: text}}}
}

func joinNonEmpty(sep string, parts ...string) string {
	kept := parts[:0]
	for _, p := range parts {
		if p != "" {
			kept = append(kept, p)
		}
	}
	return strings.Join(kept, sep)
}

// checkWriteBack 拒绝写回只为展示而改写过的值：脱敏占位、扣下或截断的正文。规则与插件设置整份替换，
// 照抄读到的内容会把这些文字存下，原值就丢了。
func checkWriteBack(what string, values ...any) error {
	for _, v := range values {
		b, err := json.Marshal(v)
		if err == nil && service.HasShownOnlyValue(string(b)) {
			return fmt.Errorf("%s contains a value that Sniffy showed redacted, withheld or cut, which would be stored as that text; give the full value, or leave the field out to keep the original", what)
		}
	}
	return nil
}
