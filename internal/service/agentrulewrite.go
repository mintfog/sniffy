// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package service

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mintfog/sniffy/internal/flow"
)

// AgentSourcePrefix 是 MCP 创建的对象的来源前缀，createdBy 形如 mcp:Claude Code。
const AgentSourcePrefix = "mcp:"

// MaxRuleTTL 是规则到期时长的上限。
const MaxRuleTTL = 7 * 24 * time.Hour

// ErrRuleNotOwned 表示规则不是 MCP 创建的，MCP 只能读取。
var ErrRuleNotOwned = errors.New("this rule was not created through MCP, so MCP can only read it; " +
	"the user can allow MCP to manage all rules and plugins in Sniffy's settings")

// IsAgentSource 判断来源是否是 MCP。
func IsAgentSource(createdBy string) bool { return strings.HasPrefix(createdBy, AgentSourcePrefix) }

// AgentRuleWrite 是 MCP 写规则时的选项。
type AgentRuleWrite struct {
	// CreatedBy 是新建规则的来源，更新时不改动。
	CreatedBy string
	// TTL 大于 0 时规则在这之后到期，小于 0 时取消到期；更新时为 0 保持原来的到期时刻。
	TTL time.Duration
	// First 让新建的规则排在所有规则之前，否则按规则自带的优先级。
	First bool
	// ManageAll 允许改动、删除不是 MCP 创建的规则。
	ManageAll bool
}

func (w AgentRuleWrite) check(existing *InterceptRule) error {
	if !w.ManageAll && !IsAgentSource(existing.CreatedBy) {
		return ErrRuleNotOwned
	}
	return nil
}

func (w AgentRuleWrite) expiresAt(current string) (string, error) {
	switch {
	case w.TTL > MaxRuleTTL:
		return "", fmt.Errorf("ttl is longer than %d minutes", int(MaxRuleTTL.Minutes()))
	case w.TTL > 0:
		return time.Now().Add(w.TTL).UTC().Format(time.RFC3339), nil
	case w.TTL < 0:
		return "", nil
	}
	return current, nil
}

// CreateAgentRule 校验并新建 MCP 的规则，规则随界面创建的一样落盘。
func (s *Service) CreateAgentRule(r *InterceptRule, w AgentRuleWrite) (*InterceptRule, error) {
	if err := validateAgentRule(r); err != nil {
		return nil, err
	}
	expires, err := w.expiresAt("")
	if err != nil {
		return nil, err
	}
	r.CreatedBy, r.ExpiresAt = w.CreatedBy, expires
	if w.First {
		return s.rules.createFirst(r), nil
	}
	return s.rules.create(r), nil
}

// UpdateAgentRule 在规则的副本上执行 edit，校验通过后替换原规则。来源不随更新改变。
func (s *Service) UpdateAgentRule(id string, edit func(*InterceptRule), w AgentRuleWrite) (*InterceptRule, error) {
	return s.rules.modify(id, func(existing *InterceptRule) (*InterceptRule, error) {
		if err := w.check(existing); err != nil {
			return nil, err
		}
		// 比较的基准也经 copyRule 的 JSON 往返：existing 里进程内建的参数可能是 int，复制后成了 float64，
		// 直接拿 existing 比会把没改的部分当成改过。
		orig, c := copyRule(existing), copyRule(existing)
		edit(&c)
		if err := validateAgentUpdate(&orig, &c); err != nil {
			return nil, err
		}
		expires, err := w.expiresAt(existing.ExpiresAt)
		if err != nil {
			return nil, err
		}
		c.CreatedBy, c.ExpiresAt = existing.CreatedBy, expires
		return &c, nil
	})
}

// DeleteAgentRule 删除规则并返回删掉的规则。
func (s *Service) DeleteAgentRule(id string, manageAll bool) (*InterceptRule, error) {
	return s.rules.remove(id, AgentRuleWrite{ManageAll: manageAll}.check)
}

// AgentRule 返回一条规则，供 MCP 在改动前确认它存在、看它的归属。
func (s *Service) AgentRule(id string) (*InterceptRule, error) {
	r, ok := s.rules.get(id)
	if !ok {
		return nil, ErrRuleNotFound
	}
	return r, nil
}

// FlowRuleOverrides 是从会话生成规则时覆盖的参数，每项只适用于一种规则。
type FlowRuleOverrides struct {
	// Status、Body、JSONSet 用于 mock：替换状态码、替换整个正文、按 JSON Pointer 改正文里的值。
	Status  int
	Body    *string
	JSONSet map[string]any
	// DelayMs 用于 delay。
	DelayMs int
	// URL 用于 redirect。
	URL string
	// HeaderName、HeaderValue 用于 setReqHeader。
	HeaderName, HeaderValue string
}

// AgentRuleFromFlow 按会话生成规则并套上覆盖项，不写入存储。
func (s *Service) AgentRuleFromFlow(id, kind, name string, o FlowRuleOverrides) (*InterceptRule, error) {
	if kind == FlowRuleCustom {
		return nil, errors.New(`kind "custom" is not available here; give conditions and actions instead`)
	}
	if err := o.checkKind(kind); err != nil {
		return nil, err
	}
	rule, err := s.ruleFromFlow(id, kind, name)
	switch {
	case errors.Is(err, ErrFlowNotFound):
		return nil, fmt.Errorf("session %q not found", id)
	case err != nil:
		return nil, flowRuleError(err)
	}
	if err := o.apply(&rule.Actions[0]); err != nil {
		return nil, err
	}
	return rule, nil
}

// flowRuleError 把给界面本地化的错误代码换成面向模型的说明。
func flowRuleError(err error) error {
	msg := map[error]string{
		ErrUnknownFlowRule:     "unknown kind; use mock, block, delay, redirect or setReqHeader",
		ErrMockBodyTooLarge:    "the response body is larger than 1 MiB and cannot be used as a mock",
		ErrMockBodyBinary:      "the response body is not UTF-8 text and cannot be used as a mock",
		ErrMockBodyUnavailable: "the response body was not kept in full (streamed, passed through or truncated) and cannot be used as a mock",
		ErrMockFlowPending:     "the session has not finished yet; wait for its response before making a mock",
		ErrMockHasTrailers:     "the response has trailers, which a mock cannot replay",
		ErrFlowTargetBinary:    "the request method, host or path is not UTF-8 text",
	}
	for code, text := range msg {
		if errors.Is(err, code) {
			return errors.New(text)
		}
	}
	return err
}

func (o FlowRuleOverrides) checkKind(kind string) error {
	given := map[string]bool{
		"status": o.Status != 0, "body": o.Body != nil, "jsonSet": len(o.JSONSet) > 0,
		"delayMs": o.DelayMs != 0, "url": o.URL != "", "headerName": o.HeaderName != "", "headerValue": o.HeaderValue != "",
	}
	allowed := map[string][]string{
		FlowRuleMock:         {"status", "body", "jsonSet"},
		FlowRuleDelay:        {"delayMs"},
		FlowRuleRedirect:     {"url"},
		FlowRuleSetReqHeader: {"headerName", "headerValue"},
	}[kind]
	for _, field := range []string{"status", "body", "jsonSet", "delayMs", "url", "headerName", "headerValue"} {
		if given[field] && !slices.Contains(allowed, field) {
			return fmt.Errorf("%s does not apply to kind %q", field, kind)
		}
	}
	if o.Body != nil && len(o.JSONSet) > 0 {
		return errors.New("give either body or jsonSet, not both")
	}
	return nil
}

func (o FlowRuleOverrides) apply(a *InterceptAction) error {
	switch a.Type {
	case "auto_respond":
		resp, _ := a.Parameters["response"].(map[string]any)
		// 改过的 mock 不再是原样回放的响应，响应阶段的规则与插件照常处理，与界面编辑 mock 时一致。
		if o.Status != 0 || o.Body != nil || len(o.JSONSet) > 0 {
			delete(a.Parameters, "final")
		}
		if o.Status != 0 {
			resp["status"] = o.Status
		}
		if o.Body != nil {
			resp["body"] = *o.Body
		}
		if len(o.JSONSet) > 0 {
			body, err := setJSONPointers(paramString(resp["body"]), o.JSONSet)
			if err != nil {
				return err
			}
			resp["body"] = body
		}
	case "delay":
		if o.DelayMs != 0 {
			a.Parameters["milliseconds"] = o.DelayMs
		}
	case "redirect":
		a.Parameters["url"] = o.URL
	case "modify_headers":
		a.Parameters["name"], a.Parameters["value"] = o.HeaderName, o.HeaderValue
	}
	return nil
}

// setJSONPointers 按 JSON Pointer 改写 JSON 正文里的值。指针的最后一段可以是新的键，
// 或数组的 -（追加）；其余各段必须已经存在。
func setJSONPointers(body string, set map[string]any) (string, error) {
	dec := json.NewDecoder(strings.NewReader(body))
	dec.UseNumber()
	var doc any
	if err := dec.Decode(&doc); err != nil {
		return "", fmt.Errorf("jsonSet needs a JSON response body: %v", err)
	}
	for pointer, v := range set {
		if pointer == "" || pointer[0] != '/' {
			return "", fmt.Errorf("pointer %q must start with /", pointer)
		}
		var tokens []string
		for _, t := range strings.Split(pointer[1:], "/") {
			tokens = append(tokens, strings.ReplaceAll(strings.ReplaceAll(t, "~1", "/"), "~0", "~"))
		}
		updated, err := setPointer(doc, tokens, v)
		if err != nil {
			return "", fmt.Errorf("jsonSet %q: %w", pointer, err)
		}
		doc = updated
	}
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(doc); err != nil {
		return "", err
	}
	return strings.TrimSuffix(out.String(), "\n"), nil
}

func setPointer(node any, tokens []string, v any) (any, error) {
	if len(tokens) == 0 {
		return v, nil
	}
	token, rest := tokens[0], tokens[1:]
	switch x := node.(type) {
	case map[string]any:
		child, ok := x[token]
		if !ok && len(rest) > 0 {
			return nil, fmt.Errorf("no key %q", token)
		}
		updated, err := setPointer(child, rest, v)
		if err != nil {
			return nil, err
		}
		x[token] = updated
		return x, nil
	case []any:
		if token == "-" && len(rest) == 0 {
			return append(x, v), nil
		}
		i, err := strconv.Atoi(token)
		if err != nil || i < 0 || i >= len(x) {
			return nil, fmt.Errorf("%q is not an index of an array of %d elements", token, len(x))
		}
		updated, err := setPointer(x[i], rest, v)
		if err != nil {
			return nil, err
		}
		x[i] = updated
		return x, nil
	}
	return nil, fmt.Errorf("%q is below a value that is not an object or array", token)
}

// RulePreview 是规则在存储里会命中的会话。
type RulePreview struct {
	// Matched 是请求或响应阶段会命中的会话数，OnRequest、OnResponse 分别计数。
	Matched    int      `json:"matched"`
	OnRequest  int      `json:"onRequest"`
	OnResponse int      `json:"onResponse"`
	Samples    []string `json:"samples,omitempty"`
	Scanned    int      `json:"scanned"`
	// Pending 是跳过的进行中的会话数。
	Pending int `json:"pending,omitempty"`
}

// previewSamples 是预览结果里的样本会话数。
const previewSamples = 5

// RuleMatcher 判断规则在请求、响应阶段是否命中一条会话，由规则引擎提供。
type RuleMatcher func(r *InterceptRule, f *flow.Flow) (onRequest, onResponse bool)

// PreviewAgentRule 校验规则，再统计它在存储里已完成的 HTTP 会话上会命中哪些，最新的优先。
func (s *Service) PreviewAgentRule(r *InterceptRule, match RuleMatcher) (RulePreview, error) {
	if err := validateAgentRule(r); err != nil {
		return RulePreview{}, err
	}
	var p RulePreview
	for _, id := range s.sessions.ids() {
		f, _, pending, ok := s.sessions.stableView(id)
		switch {
		case !ok:
			continue
		case pending:
			p.Pending++
			continue
		}
		p.Scanned++
		req, resp := match(r, f)
		if req {
			p.OnRequest++
		}
		if resp {
			p.OnResponse++
		}
		if req || resp {
			p.Matched++
			if len(p.Samples) < previewSamples {
				p.Samples = append(p.Samples, id)
			}
		}
	}
	return p, nil
}
