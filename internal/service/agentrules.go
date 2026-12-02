// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package service

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// AgentRules 返回脱敏后的拦截规则副本，按规则的存储顺序。头值按头名、URL 按查询参数替换成带指纹的占位文本，
// 与抓到的流量一致；mock 与替换用的正文只给摘要。
func (s *Service) AgentRules(fields []string, reveal bool) []InterceptRule {
	r := NewAgentRedactor(fields, reveal)
	rules := s.rules.list()
	out := make([]InterceptRule, 0, len(rules))
	for _, rule := range rules {
		out = append(out, r.Rule(rule))
	}
	return out
}

// Rule 返回脱敏后的规则副本，脱敏方式同 AgentRules。
func (r *AgentRedactor) Rule(rule *InterceptRule) InterceptRule {
	c := copyRule(rule)
	for i := range c.Conditions {
		redactCondition(&c.Conditions[i], r)
	}
	for i := range c.Actions {
		redactAction(&c.Actions[i], r)
	}
	return c
}

// copyRule 经 JSON 深拷贝规则，与规则落盘的形态一致，脱敏时不会改到存储里的规则。
func copyRule(rule *InterceptRule) InterceptRule {
	b, _ := json.Marshal(rule)
	var c InterceptRule
	json.Unmarshal(b, &c)
	return c
}

func redactCondition(c *InterceptCondition, r *AgentRedactor) {
	var redact func(string) string
	switch c.Type {
	case "request_header", "response_header":
		if c.HeaderName == "" {
			return
		}
		redact = func(v string) string { return r.Header(c.HeaderName, v) }
	case "url":
		redact = func(v string) string { return redactURLValue(v, r) }
	case "url_query":
		redact = func(v string) string { return redactQuery(v, r) }
	default:
		return
	}
	c.Value, c.Value2 = mapStrings(c.Value, redact), mapStrings(c.Value2, redact)
}

// redactURLValue 脱敏 url 条件的值。值常是 URL 的一段，例如 access_token=abc 或 /cb/token=abc：
// URL 的规则只认 ? 之后的参数与 # 之后的片段，? 或 # 之前的每段路径再按查询串处理。
func redactURLValue(v string, r *AgentRedactor) string {
	i := strings.IndexAny(v, "?#")
	if i < 0 {
		return redactSegments(r.URL(v), r)
	}
	// 参数与片段放到一个固定的地址后面脱敏，前面的部分单独处理，两边互不影响。
	const base = "http://h/"
	tail, ok := strings.CutPrefix(r.URL(base+v[i:]), base)
	if !ok {
		return r.URL(v)
	}
	return redactSegments(r.URL(v[:i]), r) + tail
}

func redactSegments(v string, r *AgentRedactor) string {
	segs := strings.Split(v, "/")
	for i, seg := range segs {
		segs[i] = redactQuery(seg, r)
	}
	return strings.Join(segs, "/")
}

// redactQuery 按查询参数脱敏一段查询串（可带前导 ?）。
func redactQuery(q string, r *AgentRedactor) string {
	const base = "http://h/?"
	prefix, rest := "", q
	if strings.HasPrefix(q, "?") {
		prefix, rest = "?", q[1:]
	}
	out := r.URL(base + rest)
	if tail, ok := strings.CutPrefix(out, base); ok {
		return prefix + tail
	}
	return prefix + rest
}

func redactAction(a *InterceptAction, r *AgentRedactor) {
	p := a.Parameters
	if p == nil {
		return
	}
	body := func(v string) string { return ruleBodySummary(v, r) }
	switch a.Type {
	case "modify_headers", "modify_response_headers":
		if name, _ := p["name"].(string); name != "" {
			mapParam(p, "value", func(v string) string { return r.Header(name, v) })
		}
		key := "headers"
		if a.Type == "modify_response_headers" {
			key = "responseHeaders"
		}
		if ops, ok := p[key].(map[string]any); ok {
			for _, op := range []string{"add", "modify"} {
				redactHeaderMap(ops[op], r)
			}
		}
	case "auto_respond":
		if resp, ok := p["response"].(map[string]any); ok {
			redactHeaderMap(resp["headers"], r)
			mapParam(resp, "body", body)
		}
	case "redirect":
		mapParam(p, "url", r.URL)
	case "modify_url":
		mapParam(p, "replacement", r.URL)
	case "replace_body":
		mapParam(p, "body", body)
	case "modify_body":
		mapParam(p, "bodyReplacement", body)
	case "modify_response_body":
		mapParam(p, "responseBodyReplacement", body)
	}
}

// mapParam 对 m[key] 套用 mapStrings，没有这个键时不添加。
func mapParam(m map[string]any, key string, f func(string) string) {
	if v, ok := m[key]; ok {
		m[key] = mapStrings(v, f)
	}
}

// redactHeaderMap 按头名脱敏「头名 → 值或值列表」的参数。
func redactHeaderMap(v any, r *AgentRedactor) {
	m, ok := v.(map[string]any)
	if !ok {
		return
	}
	for name, val := range m {
		m[name] = mapStrings(val, func(s string) string { return r.Header(name, s) })
	}
}

// mapStrings 对字符串或字符串列表逐个套用 f，其余类型原样返回；nil 仍是 nil。
func mapStrings(v any, f func(string) string) any {
	switch x := v.(type) {
	case string:
		return f(x)
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = mapStrings(item, f)
		}
		return out
	}
	return v
}

// ruleBodyPreview 是规则正文摘要保留的字符数。
const ruleBodyPreview = 200

// ruleBodySummary 把规则里用户写的正文缩成摘要：看起来是 JSON 或表单的先按字段脱敏，脱敏不了的只给长度；
// 其余文本里出现敏感字段名（如 token=、password:）时也只给长度，否则留前 ruleBodyPreview 个字符并注明原长。
func ruleBodySummary(text string, r *AgentRedactor) string {
	out := text
	if r.z != nil {
		trimmed := strings.TrimSpace(text)
		kind := guessBodyKind(trimmed)
		switch {
		case kind != "":
			redacted, ok := r.z.redactText(kind, trimmed)
			if !ok {
				return fmt.Sprintf("[withheld: %d bytes of %s that could not be redacted]", len(text), kind)
			}
			out = redacted
		case namesSensitiveField(trimmed, r.z):
			return fmt.Sprintf("[withheld: %d bytes of text that names a credential field]", len(text))
		}
	}
	if utf8.RuneCountInString(out) <= ruleBodyPreview {
		return out
	}
	return fmt.Sprintf("%s [%d bytes in all]", truncateRunes(out, ruleBodyPreview), len(text))
}

// guessBodyKind 按内容猜正文是 JSON 还是表单：规则里的正文没有可靠的 Content-Type。
// 表单指有 = 而没有空白的文本，如 user=a&password=b。
func guessBodyKind(text string) string {
	switch {
	case looksLikeJSON(text):
		return "json"
	case strings.Contains(text, "=") && !strings.ContainsAny(text, " \t\r\n"):
		return "form"
	}
	return ""
}

// namesSensitiveField 报告文本里是否有「敏感字段名=值」或「敏感字段名: 值」的片段，片段按空白与 & 切分。
func namesSensitiveField(text string, z *sanitizer) bool {
	pieces := strings.FieldsFunc(text, func(c rune) bool { return c == '&' || unicode.IsSpace(c) })
	for _, piece := range pieces {
		name, _, found := strings.Cut(piece, "=")
		if !found {
			name, _, found = strings.Cut(piece, ":")
		}
		if found && z.sensitive(name) {
			return true
		}
	}
	return false
}
