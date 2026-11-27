// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package service

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
)

// fingerprintKey 是进程内的随机密钥：同一进程里相同的值指纹相同，换一个进程就对不上，
// 拿到指纹也无法离线比对猜测的候选值。
var fingerprintKey = sync.OnceValue(func() []byte {
	key := make([]byte, 32)
	rand.Read(key)
	return key
})

// fingerprint 取 HMAC-SHA256 的前 3 字节，足够区分同一会话里出现的几个令牌。
func fingerprint(v string) string {
	m := hmac.New(sha256.New, fingerprintKey())
	m.Write([]byte(v))
	return hex.EncodeToString(m.Sum(nil)[:3])
}

// fingerprintMask 返回形如 [REDACTED len=171 #3fa2c1] 的占位文本，len 是原值的字节数。
func fingerprintMask(v string) string {
	return "[REDACTED len=" + strconv.Itoa(len(v)) + " #" + fingerprint(v) + "]"
}

// AgentRedactor 是面向 Agent 的出口（MCP 工具输出）共用的脱敏器。规则与 HAR 导出一致，
// 替换值带长度与指纹。reveal 为真时各方法原样返回。不可并发使用。
type AgentRedactor struct {
	z *sanitizer
	// fields 是追加的字段名拼成的串，区分按不同字段集脱敏的缓存文本。
	fields string
}

// NewAgentRedactor 返回按 fields 追加敏感字段名的脱敏器。
func NewAgentRedactor(fields []string, reveal bool) *AgentRedactor {
	if reveal {
		return &AgentRedactor{}
	}
	z := newSanitizer(SanitizeOptions{Redact: true, Fields: fields})
	z.fingerprint = true
	return &AgentRedactor{z: z, fields: strings.Join(fields, "\x00")}
}

// URL 替换内嵌凭据与查询串、片段中敏感参数的值。
func (r *AgentRedactor) URL(raw string) string {
	if r.z == nil {
		return raw
	}
	out, _ := r.z.url(raw)
	return out
}

// wireURL 与 URL 相同，但占位文本经查询转义，结果仍是能照常解析的 URL：
// 占位文本里的空格与 # 会让解析器把后面的参数当成片段。给插件试跑的副本用。
func (r *AgentRedactor) wireURL(raw string) string {
	return maskPattern.ReplaceAllStringFunc(r.URL(raw), url.QueryEscape)
}

// maskPattern 匹配 fingerprintMask 生成的占位文本。
var maskPattern = regexp.MustCompile(`\[REDACTED len=\d+ #[0-9a-f]+\]`)

// HasRedactedValue 判断文本里有没有脱敏占位：Agent 把读到的占位写回请求，发出去的就是占位文本。
func HasRedactedValue(s string) bool { return maskPattern.MatchString(s) }

// shownOnlyPattern 匹配只为展示而改写过的值：脱敏占位，以及规则正文的扣下与截断标记。
var shownOnlyPattern = regexp.MustCompile(`\[REDACTED len=\d+ #[0-9a-f]+\]|\[withheld: \d+ bytes of [^\]]*\]|\[\d+ bytes in all\]`)

// HasShownOnlyValue 判断文本里有没有只为展示而改写过的值：Agent 把它写回规则或插件设置，存下的就是这段文字。
func HasShownOnlyValue(s string) bool { return shownOnlyPattern.MatchString(s) }

// Header 按头名替换值：认证头保留方案，Cookie 逐个替换值，URL 类的头按 URL 处理。
func (r *AgentRedactor) Header(name, value string) string {
	if r.z == nil {
		return value
	}
	return r.z.header(name, value)
}

// queryValue 按参数名替换一个解码后的查询参数值，指纹与 URL 里同一个值的一致。
func (r *AgentRedactor) queryValue(name, value string) string {
	if r.z == nil || value == "" || !r.z.sensitive(name) {
		return value
	}
	return r.z.mask(value)
}

// ErrorText 替换错误信息里内嵌的 URL；requestURL 是会话的原始请求 URL。
func (r *AgentRedactor) ErrorText(text, requestURL string) string {
	if r.z == nil || text == "" {
		return text
	}
	return r.z.errorText(text, requestURL, r.URL(requestURL))
}

// WSText 替换看起来是 JSON 的文本消息中敏感字段的值；无法解析时 ok=false，调用方不能输出原文。
func (r *AgentRedactor) WSText(data string) (string, bool) {
	if r.z == nil || !looksLikeJSON(data) {
		return data, true
	}
	return r.z.redactText("json", data)
}

// body 替换结构化正文（JSON、表单）中敏感字段的值。kind 为空表示按内容识别出的 JSON，
// 解析失败时与 HAR 导出一样当作普通文本原样返回。ok=false 表示声明的格式无法解析，调用方不能输出原文。
// 调用方须先确认正文不超过 maxSanitizeBodyBytes。
func (r *AgentRedactor) body(kind, text string) (string, bool) {
	if r.z == nil {
		return text, true
	}
	if kind == "" {
		if !looksLikeJSON(text) {
			return text, true
		}
		if out, ok := r.z.redactText("json", text); ok {
			return out, true
		}
		return text, true
	}
	return r.z.redactText(kind, text)
}
