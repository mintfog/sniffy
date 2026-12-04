// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package mcp

import (
	"context"
	"fmt"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mintfog/sniffy/internal/service"
)

// maxRuleValueChars 是规则里单个字符串参数的展示上限，模拟响应的正文常常很长。
const maxRuleValueChars = 2_000

type rulesInput struct {
	Reveal bool `json:"reveal,omitempty" jsonschema:"show credentials in rule values unredacted; works only when the user has allowed it in Sniffy"`
}

type rulesOutput struct {
	Rules []service.InterceptRule `json:"rules"`
	Total int                     `json:"total"`
	Note  string                  `json:"note,omitempty"`
}

var listRulesTool = &sdk.Tool{
	Name:  "list_rules",
	Title: "List intercept rules",
	Description: "List Sniffy's intercept rules in the order they are evaluated: id, name, enabled, conditions (type, operator, value), logic and actions with their parameters. " +
		"Header values are redacted by header name and URLs by query parameter, with fingerprints; mock and replacement bodies show their first 200 characters and size, JSON fields redacted. Other long values are cut at 2000 characters. " +
		"createdBy is mcp:<client> for rules created through MCP, import:<bundle name> for rules imported from a shared bundle, and empty for rules the user made; expiresAt is when a temporary rule is deleted. " +
		"Use it to check whether a rule is changing the traffic you are looking at.",
	InputSchema: mustSchema[rulesInput](),
	Annotations: readOnly(),
}

func (s *Server) listRules(_ context.Context, req *sdk.CallToolRequest, in rulesInput) (*sdk.CallToolResult, rulesOutput, error) {
	if ask, err := s.checkReveal(req, "list_rules", in.Reveal); ask != nil || err != nil {
		return ask, rulesOutput{}, err
	}
	rules := s.svc.AgentRules(nil, in.Reveal)
	for i := range rules {
		clipRule(&rules[i])
	}
	out := rulesOutput{Total: len(rules)}
	keep := rowsWithin(rules, maxOutputChars-pageOverhead)
	out.Rules = rules[:keep]
	if keep < len(rules) {
		out.Note = fmt.Sprintf("showing the first %d of %d rules to stay within the output limit", keep, len(rules))
	}
	return nil, out, nil
}

func clipRule(rule *service.InterceptRule) {
	rule.Name = truncate(rule.Name, maxFieldChars)
	rule.Description = truncate(rule.Description, maxRuleValueChars)
	for i := range rule.Conditions {
		c := &rule.Conditions[i]
		c.Value, c.Value2 = clipValue(c.Value), clipValue(c.Value2)
	}
	for i := range rule.Actions {
		for k, v := range rule.Actions[i].Parameters {
			rule.Actions[i].Parameters[k] = clipValue(v)
		}
	}
}

// clipValue 截短参数里的字符串，嵌套的列表与对象逐层处理。
func clipValue(v any) any {
	switch x := v.(type) {
	case string:
		return truncate(x, maxRuleValueChars)
	case []any:
		for i := range x {
			x[i] = clipValue(x[i])
		}
	case map[string]any:
		for k := range x {
			x[k] = clipValue(x[k])
		}
	}
	return v
}
