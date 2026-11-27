// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package service

import (
	"errors"
	"fmt"
	"regexp"
	"regexp/syntax"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/net/http/httpguts"
)

// 规则引擎（internal/rules）认识的条件类型、运算符与动作，MCP 的输入 schema 按这些列出枚举。
var (
	RuleConditionTypes = []string{
		"url", "url_host", "url_path", "url_query", "method", "scheme",
		"request_header", "user_agent", "content_type", "response_status", "response_header",
	}
	RuleOperators = []string{
		"equals", "not_equals", "contains", "not_contains", "starts_with", "ends_with", "regex", "not_regex",
		"is_empty", "not_empty", "exists", "not_exists", "greater_than", "less_than", "between", "in_list", "not_in_list",
	}
	RuleRequestActions  = []string{"block", "auto_respond", "redirect", "modify_url", "modify_method", "modify_headers", "modify_body", "replace_body", "delay"}
	RuleResponseActions = []string{"modify_status", "modify_response_headers", "modify_response_body"}
)

// maxRuleDelayMs 是 delay 动作的上限，与引擎一致。
const maxRuleDelayMs = 60_000

// ErrRuleNotFound 表示规则不存在或已经到期。
var ErrRuleNotFound = errors.New("rule not found")

// ValidateRule 检查规则里一写错就静默失效或危害流量的部分：正则能编译、头名合法、头值与 Content-Type
// 不含 CR/LF、状态码与延迟在范围内、mock 正文不超过上限。界面与 REST 写入的规则只做这些检查。
func ValidateRule(r *InterceptRule) error {
	switch strings.ToUpper(r.LogicOperator) {
	case "", "AND", "OR":
	default:
		return fmt.Errorf("logic must be AND or OR, not %q", r.LogicOperator)
	}
	for i, c := range r.Conditions {
		if err := validateCondition(c); err != nil {
			return fmt.Errorf("conditions[%d] (%s): %w", i, c.Type, err)
		}
	}
	for i, a := range r.Actions {
		if err := validateAction(a); err != nil {
			return fmt.Errorf("actions[%d] (%s): %w", i, a.Type, err)
		}
	}
	return nil
}

// validateAgentRule 在 ValidateRule 之外要求类型与运算符都是引擎认识的、动作参数齐全。
// 模型写错键名或漏写参数时，规则不会静默失效，而是返回能据以改正的错误。
func validateAgentRule(r *InterceptRule) error {
	if strings.TrimSpace(r.Name) == "" {
		return errors.New("name is required")
	}
	if len(r.Conditions) == 0 {
		return errors.New("at least one condition is required; a rule without conditions would match every request")
	}
	if len(r.Actions) == 0 {
		return errors.New("at least one action is required")
	}
	for i, c := range r.Conditions {
		if err := requireCondition(c); err != nil {
			return fmt.Errorf("conditions[%d] (%s): %w", i, c.Type, err)
		}
	}
	for i, a := range r.Actions {
		if err := requireActionParams(a); err != nil {
			return fmt.Errorf("actions[%d] (%s): %w", i, a.Type, err)
		}
	}
	return ValidateRule(r)
}

func validateCondition(c InterceptCondition) error {
	if c.HeaderName != "" && !httpguts.ValidHeaderFieldName(c.HeaderName) {
		return fmt.Errorf("invalid header name %q", c.HeaderName)
	}
	if c.Operator == "regex" || c.Operator == "not_regex" {
		if _, err := regexp.Compile(paramString(c.Value)); err != nil {
			return regexError(err)
		}
	}
	return nil
}

// regexError 只给出正则错在哪一类，不带表达式原文：条件里的正则可能含凭据，错误会写进审计与日志。
func regexError(err error) error {
	var syn *syntax.Error
	if errors.As(err, &syn) {
		return fmt.Errorf("invalid regex: %s", syn.Code)
	}
	return errors.New("invalid regex")
}

func requireCondition(c InterceptCondition) error {
	if !slices.Contains(RuleConditionTypes, c.Type) {
		return fmt.Errorf("unknown condition type; use one of %s", strings.Join(RuleConditionTypes, ", "))
	}
	if !slices.Contains(RuleOperators, c.Operator) {
		return fmt.Errorf("unknown operator %q; use one of %s", c.Operator, strings.Join(RuleOperators, ", "))
	}
	if (c.Type == "request_header" || c.Type == "response_header") && c.HeaderName == "" {
		return errors.New("headerName is required")
	}
	switch c.Operator {
	case "greater_than", "less_than":
		if !isNumber(c.Value) {
			return fmt.Errorf("%s needs a numeric value", c.Operator)
		}
	case "between":
		if !isNumber(c.Value) || !isNumber(c.Value2) {
			return errors.New("between needs numeric value and value2")
		}
	case "contains", "not_contains", "starts_with", "ends_with", "in_list", "not_in_list", "regex", "not_regex":
		// 空值让 contains 这类运算符命中每个请求，not_contains 这类一个也不命中。
		if paramString(c.Value) == "" {
			return fmt.Errorf("%s needs a value; is_empty and not_empty test for an empty field", c.Operator)
		}
	}
	return nil
}

func validateAction(a InterceptAction) error {
	p := a.Parameters
	for _, key := range []string{"urlPattern", "bodyPattern", "responseBodyPattern"} {
		if _, err := regexp.Compile(paramString(p[key])); err != nil {
			return fmt.Errorf("%s: %w", key, regexError(err))
		}
	}
	if err := checkHeaderField(paramString(p["name"]), paramString(p["value"])); err != nil {
		return err
	}
	for _, key := range []string{"headers", "responseHeaders"} {
		if err := checkHeaderOps(p[key]); err != nil {
			return fmt.Errorf("%s: %w", key, err)
		}
	}
	if strings.ContainsAny(paramString(p["contentType"]), "\r\n") {
		return errors.New("contentType must not contain CR or LF")
	}
	if code, ok := paramInt(p["statusCode"]); ok && (code < 100 || code > 999) {
		return fmt.Errorf("statusCode %d is out of range 100-999", code)
	}
	if ms, ok := paramInt(p["milliseconds"]); ok && (ms < 0 || ms > maxRuleDelayMs) {
		return fmt.Errorf("milliseconds %d is out of range 0-%d", ms, maxRuleDelayMs)
	}
	if resp, ok := p["response"].(map[string]any); ok {
		return checkMockResponse(resp)
	}
	return nil
}

func checkMockResponse(resp map[string]any) error {
	if code, ok := paramInt(resp["status"]); ok && (code < 100 || code > 999) {
		return fmt.Errorf("response status %d is out of range 100-999", code)
	}
	if len(paramString(resp["body"])) > maxMockBody {
		return fmt.Errorf("response body is larger than %d bytes", maxMockBody)
	}
	if strings.ContainsAny(paramString(resp["contentType"]), "\r\n") {
		return errors.New("response contentType must not contain CR or LF")
	}
	headers, _ := resp["headers"].(map[string]any)
	for name, v := range headers {
		for _, value := range paramStrings(v) {
			if err := checkHeaderField(name, value); err != nil {
				return fmt.Errorf("response headers: %w", err)
			}
		}
	}
	return nil
}

// checkHeaderOps 检查 {add, modify: {名: 值}, remove: [名]} 形式的头操作。
func checkHeaderOps(v any) error {
	ops, _ := v.(map[string]any)
	for _, key := range []string{"add", "modify"} {
		set, _ := ops[key].(map[string]any)
		for name, value := range set {
			if err := checkHeaderField(name, paramString(value)); err != nil {
				return err
			}
		}
	}
	for _, name := range paramStrings(ops["remove"]) {
		if err := checkHeaderField(name, ""); err != nil {
			return err
		}
	}
	return nil
}

func checkHeaderField(name, value string) error {
	if name != "" && !httpguts.ValidHeaderFieldName(name) {
		return fmt.Errorf("invalid header name %q", name)
	}
	if strings.ContainsAny(value, "\r\n") {
		return fmt.Errorf("value of header %q must not contain CR or LF", name)
	}
	return nil
}

func requireActionParams(a InterceptAction) error {
	if !slices.Contains(RuleRequestActions, a.Type) && !slices.Contains(RuleResponseActions, a.Type) {
		return fmt.Errorf("unknown action type; use one of %s, %s", strings.Join(RuleRequestActions, ", "), strings.Join(RuleResponseActions, ", "))
	}
	p := a.Parameters
	need := map[string]string{
		"redirect":             "url",
		"modify_url":           "urlPattern",
		"modify_method":        "newMethod",
		"modify_body":          "bodyPattern",
		"modify_response_body": "responseBodyPattern",
	}[a.Type]
	if need != "" && paramString(p[need]) == "" {
		return fmt.Errorf("%s is required", need)
	}
	switch a.Type {
	case "modify_method":
		if !httpguts.ValidHeaderFieldName(paramString(p["newMethod"])) {
			return fmt.Errorf("invalid method %q", paramString(p["newMethod"]))
		}
	case "delay":
		if ms, _ := paramInt(p["milliseconds"]); ms <= 0 {
			return errors.New("milliseconds must be positive")
		}
	case "modify_status":
		if _, ok := paramInt(p["statusCode"]); !ok {
			return errors.New("statusCode is required")
		}
	case "modify_headers", "modify_response_headers":
		key := map[string]string{"modify_headers": "headers", "modify_response_headers": "responseHeaders"}[a.Type]
		if paramString(p["name"]) == "" && !hasHeaderOps(p[key]) {
			return errors.New("set or remove at least one header")
		}
	}
	return nil
}

func hasHeaderOps(v any) bool {
	ops, _ := v.(map[string]any)
	for _, key := range []string{"add", "modify"} {
		if set, _ := ops[key].(map[string]any); len(set) > 0 {
			return true
		}
	}
	return len(paramStrings(ops["remove"])) > 0
}

// paramString 按引擎的方式把参数转成字符串：字符串原样，数字去掉多余的小数，其余当作空。
func paramString(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case int:
		return strconv.Itoa(x)
	case bool:
		return strconv.FormatBool(x)
	}
	return ""
}

func paramInt(v any) (int, bool) {
	switch x := v.(type) {
	case int:
		return x, true
	case float64:
		return int(x), x == float64(int(x))
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(x))
		return n, err == nil
	}
	return 0, false
}

func paramStrings(v any) []string {
	switch x := v.(type) {
	case []string:
		return x
	case []any:
		out := make([]string, 0, len(x))
		for _, item := range x {
			out = append(out, paramString(item))
		}
		return out
	case nil:
		return nil
	}
	return []string{paramString(v)}
}

func isNumber(v any) bool {
	_, err := strconv.ParseFloat(strings.TrimSpace(paramString(v)), 64)
	return err == nil
}
