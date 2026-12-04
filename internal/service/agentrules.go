// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package service

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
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
	eachRuleValue(&c, func(v ruleValue) {
		v.set(mapStrings(v.get(), r.valueFunc(v)))
	})
	return c
}

// valueFunc 返回脱敏规则里一处值的函数，正文只给摘要。
func (r *AgentRedactor) valueFunc(v ruleValue) func(string) string {
	switch v.kind {
	case ruleHeaderValue:
		return func(s string) string { return r.Header(v.header, s) }
	case ruleURLPart:
		return func(s string) string { return redactURLValue(s, r) }
	case ruleQuery:
		return func(s string) string { return redactQuery(s, r) }
	case ruleURL:
		return r.URL
	}
	return func(s string) string { return ruleBodySummary(s, r) }
}

// copyRule 经 JSON 深拷贝规则，与规则落盘的形态一致，脱敏时不会改到存储里的规则。
func copyRule(rule *InterceptRule) InterceptRule {
	b, _ := json.Marshal(rule)
	var c InterceptRule
	json.Unmarshal(b, &c)
	return c
}

// ruleValueKind 决定规则里一处值按什么脱敏。
type ruleValueKind int

const (
	// ruleHeaderValue 是头值，按 ruleValue.header 判定。
	ruleHeaderValue ruleValueKind = iota
	// ruleURLPart 是 url 条件的值，常是 URL 的一段，见 redactURLValue。
	ruleURLPart
	// ruleQuery 是 url_query 条件的值。
	ruleQuery
	// ruleURL 是完整的 URL：redirect 的目标、modify_url 的替换值。
	ruleURL
	// ruleBody 是用户写的正文：mock 响应体与各类正文替换值。
	ruleBody
)

// ruleValue 是规则里一处可能含凭据的值。值可能是字符串，也可能是字符串列表（in_list 的值）。
type ruleValue struct {
	// section 是 conditions 或 actions，index 是在其中的序号。
	section string
	index   int
	// path 在一条规则内唯一，形如 actions[1].headers.add.Authorization。
	path   string
	kind   ruleValueKind
	header string
	get    func() any
	set    func(any)
}

// eachRuleValue 按固定顺序访问规则里可能含凭据的值，头名按字典序；visit 可以经 set 改写。
func eachRuleValue(rule *InterceptRule, visit func(ruleValue)) {
	for i := range rule.Conditions {
		c := &rule.Conditions[i]
		var kind ruleValueKind
		switch c.Type {
		case "request_header", "response_header":
			if c.HeaderName == "" {
				continue
			}
			kind = ruleHeaderValue
		case "url":
			kind = ruleURLPart
		case "url_query":
			kind = ruleQuery
		default:
			continue
		}
		base := fmt.Sprintf("conditions[%d]", i)
		visit(ruleValue{section: "conditions", index: i, path: base + ".value", kind: kind, header: c.HeaderName,
			get: func() any { return c.Value }, set: func(v any) { c.Value = v }})
		if c.Value2 != nil {
			visit(ruleValue{section: "conditions", index: i, path: base + ".value2", kind: kind, header: c.HeaderName,
				get: func() any { return c.Value2 }, set: func(v any) { c.Value2 = v }})
		}
	}
	for i := range rule.Actions {
		eachActionValue(i, &rule.Actions[i], visit)
	}
}

func eachActionValue(i int, a *InterceptAction, visit func(ruleValue)) {
	p := a.Parameters
	if p == nil {
		return
	}
	base := fmt.Sprintf("actions[%d]", i)
	param := func(m map[string]any, key, path string, kind ruleValueKind, header string) {
		if _, ok := m[key]; ok {
			visit(ruleValue{section: "actions", index: i, path: base + path, kind: kind, header: header,
				get: func() any { return m[key] }, set: func(v any) { m[key] = v }})
		}
	}
	headerMap := func(v any, path string) {
		m, _ := v.(map[string]any)
		for _, name := range slices.Sorted(maps.Keys(m)) {
			param(m, name, path+"."+name, ruleHeaderValue, name)
		}
	}
	switch a.Type {
	case "modify_headers", "modify_response_headers":
		if name, _ := p["name"].(string); name != "" {
			param(p, "value", ".value", ruleHeaderValue, name)
		}
		key := "headers"
		if a.Type == "modify_response_headers" {
			key = "responseHeaders"
		}
		if ops, ok := p[key].(map[string]any); ok {
			for _, op := range []string{"add", "modify"} {
				headerMap(ops[op], "."+key+"."+op)
			}
		}
	case "auto_respond":
		if resp, ok := p["response"].(map[string]any); ok {
			headerMap(resp["headers"], ".response.headers")
			param(resp, "body", ".response.body", ruleBody, "")
		}
	case "redirect":
		param(p, "url", ".url", ruleURL, "")
	case "modify_url":
		param(p, "replacement", ".replacement", ruleURL, "")
	case "replace_body":
		param(p, "body", ".body", ruleBody, "")
	case "modify_body":
		param(p, "bodyReplacement", ".bodyReplacement", ruleBody, "")
	case "modify_response_body":
		param(p, "responseBodyReplacement", ".responseBodyReplacement", ruleBody, "")
	}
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
// 字段名去掉首尾的引号括号等符号：解析失败的 JSON 会切出 {"token" 这样的片段，它也会作为字段名报给 z.seen。
func namesSensitiveField(text string, z *sanitizer) bool {
	pieces := strings.FieldsFunc(text, func(c rune) bool { return c == '&' || unicode.IsSpace(c) })
	for _, piece := range pieces {
		name, _, found := strings.Cut(piece, "=")
		if !found {
			name, _, found = strings.Cut(piece, ":")
		}
		name = strings.TrimFunc(name, func(c rune) bool { return !unicode.IsLetter(c) && !unicode.IsDigit(c) })
		if found && z.sensitive(name) {
			return true
		}
	}
	return false
}
