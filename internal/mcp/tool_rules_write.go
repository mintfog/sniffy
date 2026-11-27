// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mintfog/sniffy/internal/rules"
	"github.com/mintfog/sniffy/internal/service"
)

// maxRuleTTLMinutes 是 ttlMinutes 的上限。
var maxRuleTTLMinutes = int(service.MaxRuleTTL.Minutes())

type conditionInput struct {
	Type          string `json:"type" jsonschema:"what to test; response_status and response_header only match in the response phase"`
	Operator      string `json:"operator"`
	Value         string `json:"value,omitempty" jsonschema:"value to compare with; in_list takes a comma-separated list, regex a Go regular expression"`
	Value2        string `json:"value2,omitempty" jsonschema:"upper bound for between"`
	HeaderName    string `json:"headerName,omitempty" jsonschema:"header to test, required for request_header and response_header"`
	CaseSensitive bool   `json:"caseSensitive,omitempty" jsonschema:"compare case-sensitively; by default case is ignored, except by in_list and not_in_list, which compare exactly"`
	Negate        bool   `json:"negate,omitempty" jsonschema:"invert the result"`
}

type actionInput struct {
	Type         string            `json:"type"`
	StatusCode   int               `json:"statusCode,omitempty" jsonschema:"block: status to answer with, default 403; auto_respond: status, default 200; modify_status: the new status"`
	Message      string            `json:"message,omitempty" jsonschema:"block: response text"`
	Headers      map[string]string `json:"headers,omitempty" jsonschema:"auto_respond: response headers"`
	Body         string            `json:"body,omitempty" jsonschema:"auto_respond: response body; replace_body: the new request body"`
	ContentType  string            `json:"contentType,omitempty" jsonschema:"auto_respond: Content-Type, default application/json; replace_body: Content-Type to set"`
	URL          string            `json:"url,omitempty" jsonschema:"redirect: target; only the parts it gives replace the original's, so scheme://host keeps the path and query"`
	Pattern      string            `json:"pattern,omitempty" jsonschema:"modify_url, modify_body, modify_response_body: Go regular expression to replace"`
	Replacement  string            `json:"replacement,omitempty" jsonschema:"modify_url, modify_body, modify_response_body: replacement, $1 refers to a group"`
	Method       string            `json:"method,omitempty" jsonschema:"modify_method: the new method"`
	Set          map[string]string `json:"set,omitempty" jsonschema:"modify_headers, modify_response_headers: headers to set, replacing existing values"`
	Remove       []string          `json:"remove,omitempty" jsonschema:"modify_headers, modify_response_headers: headers to remove"`
	Milliseconds int               `json:"milliseconds,omitempty" jsonschema:"delay: how long to hold the request, 1-60000"`
}

// actionFields 是每种动作用到的参数，给了别的参数说明模型写错了，报错而不是静默忽略。
var actionFields = map[string][]string{
	"block":                   {"statusCode", "message"},
	"auto_respond":            {"statusCode", "headers", "body", "contentType"},
	"redirect":                {"url"},
	"modify_url":              {"pattern", "replacement"},
	"modify_method":           {"method"},
	"modify_headers":          {"set", "remove"},
	"modify_body":             {"pattern", "replacement"},
	"replace_body":            {"body", "contentType"},
	"delay":                   {"milliseconds"},
	"modify_status":           {"statusCode"},
	"modify_response_headers": {"set", "remove"},
	"modify_response_body":    {"pattern", "replacement"},
}

func (a actionInput) givenFields() []string {
	given := map[string]bool{
		"statusCode": a.StatusCode != 0, "message": a.Message != "", "headers": len(a.Headers) > 0, "body": a.Body != "",
		"contentType": a.ContentType != "", "url": a.URL != "", "pattern": a.Pattern != "", "replacement": a.Replacement != "",
		"method": a.Method != "", "set": len(a.Set) > 0, "remove": len(a.Remove) > 0, "milliseconds": a.Milliseconds != 0,
	}
	var out []string
	for _, f := range []string{"statusCode", "message", "headers", "body", "contentType", "url", "pattern", "replacement", "method", "set", "remove", "milliseconds"} {
		if given[f] {
			out = append(out, f)
		}
	}
	return out
}

// toAction 把按动作分好的参数换成引擎的参数键，见 internal/rules/engine.go。
func (a actionInput) toAction() (service.InterceptAction, error) {
	allowed, ok := actionFields[a.Type]
	if !ok {
		return service.InterceptAction{}, fmt.Errorf("unknown action type %q", a.Type)
	}
	for _, f := range a.givenFields() {
		if !slices.Contains(allowed, f) {
			return service.InterceptAction{}, fmt.Errorf("%s does not apply to action %s, which takes %s", f, a.Type, strings.Join(allowed, ", "))
		}
	}
	p := map[string]any{}
	switch a.Type {
	case "block":
		setNonZero(p, "statusCode", a.StatusCode)
		setNonZero(p, "message", a.Message)
	case "auto_respond":
		resp := map[string]any{"body": a.Body}
		setNonZero(resp, "status", a.StatusCode)
		setNonZero(resp, "contentType", a.ContentType)
		if len(a.Headers) > 0 {
			headers := map[string]any{}
			for k, v := range a.Headers {
				headers[k] = v
			}
			resp["headers"] = headers
		}
		p["response"] = resp
	case "redirect":
		p["url"] = a.URL
	case "modify_url":
		p["urlPattern"], p["replacement"] = a.Pattern, a.Replacement
	case "modify_method":
		p["newMethod"] = a.Method
	case "modify_headers":
		p["headers"] = headerOps(a.Set, a.Remove)
	case "modify_response_headers":
		p["responseHeaders"] = headerOps(a.Set, a.Remove)
	case "modify_body":
		p["bodyPattern"], p["bodyReplacement"] = a.Pattern, a.Replacement
	case "modify_response_body":
		p["responseBodyPattern"], p["responseBodyReplacement"] = a.Pattern, a.Replacement
	case "replace_body":
		p["body"] = a.Body
		setNonZero(p, "contentType", a.ContentType)
	case "delay":
		p["milliseconds"] = a.Milliseconds
	case "modify_status":
		p["statusCode"] = a.StatusCode
	}
	return service.InterceptAction{Type: a.Type, Parameters: p, Enabled: true}, nil
}

func setNonZero[T comparable](m map[string]any, key string, v T) {
	var zero T
	if v != zero {
		m[key] = v
	}
}

func headerOps(set map[string]string, remove []string) map[string]any {
	ops := map[string]any{}
	if len(set) > 0 {
		modify := map[string]any{}
		for k, v := range set {
			modify[k] = v
		}
		ops["modify"] = modify
	}
	if len(remove) > 0 {
		list := make([]any, len(remove))
		for i, name := range remove {
			list[i] = name
		}
		ops["remove"] = list
	}
	return ops
}

func toConditions(in []conditionInput) []service.InterceptCondition {
	out := make([]service.InterceptCondition, len(in))
	for i, c := range in {
		out[i] = service.InterceptCondition{
			Type: c.Type, Operator: c.Operator, Value: c.Value, HeaderName: c.HeaderName,
			CaseSensitive: c.CaseSensitive, Negate: c.Negate,
		}
		if c.Value2 != "" {
			out[i].Value2 = c.Value2
		}
	}
	return out
}

func toActions(in []actionInput) ([]service.InterceptAction, error) {
	out := make([]service.InterceptAction, len(in))
	for i, a := range in {
		action, err := a.toAction()
		if err != nil {
			return nil, fmt.Errorf("actions[%d]: %w", i, err)
		}
		out[i] = action
	}
	return out, nil
}

type fromSessionInput struct {
	ID          string         `json:"id" jsonschema:"HTTP session to build the rule from; the rule matches its method, host and path exactly"`
	Kind        string         `json:"kind"`
	Status      int            `json:"status,omitempty" jsonschema:"mock: status to answer with instead of the recorded one"`
	Body        *string        `json:"body,omitempty" jsonschema:"mock: body to answer with instead of the recorded one"`
	JSONSet     map[string]any `json:"jsonSet,omitempty" jsonschema:"mock: values to change in the recorded JSON body, keyed by JSON Pointer such as /data/0/name; the last segment may be a new key or - to append"`
	DelayMs     int            `json:"delayMs,omitempty" jsonschema:"delay: milliseconds, default 1000"`
	URL         string         `json:"url,omitempty" jsonschema:"redirect: target, required"`
	HeaderName  string         `json:"headerName,omitempty" jsonschema:"setReqHeader: header to set, required"`
	HeaderValue string         `json:"headerValue,omitempty" jsonschema:"setReqHeader: its value"`
}

type createRuleInput struct {
	Name        string            `json:"name,omitempty" jsonschema:"required unless fromSession is given"`
	Description string            `json:"description,omitempty"`
	Enabled     *bool             `json:"enabled,omitempty" jsonschema:"default true"`
	Logic       string            `json:"logic,omitempty" jsonschema:"how conditions combine, default and"`
	Conditions  []conditionInput  `json:"conditions,omitempty"`
	Actions     []actionInput     `json:"actions,omitempty"`
	Priority    *int              `json:"priority,omitempty" jsonschema:"evaluation order, lower first; by default the rule goes before every existing rule"`
	TTLMinutes  int               `json:"ttlMinutes,omitempty" jsonschema:"delete the rule automatically after this many minutes, at most 10080; the deadline survives a Sniffy restart"`
	DryRun      bool              `json:"dryRun,omitempty" jsonschema:"only report which stored sessions the rule would match; nothing is created"`
	FromSession *fromSessionInput `json:"fromSession,omitempty" jsonschema:"build the rule from a captured session instead of conditions and actions"`
}

type updateRuleInput struct {
	ID          string           `json:"id"`
	Name        *string          `json:"name,omitempty"`
	Description *string          `json:"description,omitempty"`
	Enabled     *bool            `json:"enabled,omitempty"`
	Logic       string           `json:"logic,omitempty"`
	Conditions  []conditionInput `json:"conditions,omitempty" jsonschema:"replace all conditions"`
	Actions     []actionInput    `json:"actions,omitempty" jsonschema:"replace all actions"`
	Priority    *int             `json:"priority,omitempty"`
	TTLMinutes  *int             `json:"ttlMinutes,omitempty" jsonschema:"set a new expiry this many minutes from now, at most 10080; 0 removes the expiry"`
}

type deleteRuleInput struct {
	ID string `json:"id"`
}

type ruleWriteOutput struct {
	// Rule 是写入后的规则，按 list_rules 的方式脱敏；dryRun 时是将要创建的规则。
	Rule    *service.InterceptRule `json:"rule,omitempty"`
	DryRun  bool                   `json:"dryRun,omitempty"`
	Preview *service.RulePreview   `json:"preview,omitempty"`
	Deleted bool                   `json:"deleted,omitempty"`
}

const ruleSyntax = "Conditions: type (url, url_host, url_path, url_query, method, scheme, request_header, user_agent, content_type, response_status, response_header), " +
	"operator, value; request_header and response_header need headerName; numeric operators need numbers. " +
	"Actions and their fields: block (statusCode, message), auto_respond (statusCode, headers, body, contentType), redirect (url), modify_url (pattern, replacement), " +
	"modify_method (method), modify_headers (set, remove), modify_body (pattern, replacement), replace_body (body, contentType), delay (milliseconds), " +
	"and for responses modify_status (statusCode), modify_response_headers (set, remove), modify_response_body (pattern, replacement). " +
	"block and auto_respond answer without contacting the server."

var createRuleTool = &sdk.Tool{
	Name:  "create_rule",
	Title: "Create an intercept rule",
	Description: "Create a Sniffy rule that rewrites matching traffic: mock or block requests, redirect them, add delay, or change headers, bodies, methods and statuses. " +
		ruleSyntax + " Alternatively fromSession builds the rule from a captured session (kind mock, block, delay, redirect or setReqHeader), with overrides such as jsonSet to change a field of the mocked body. " +
		"dryRun shows which stored sessions it would match without creating it. Rules are saved like rules made in Sniffy, marked as created through MCP, and take effect at once; " +
		"ttlMinutes makes a temporary rule, useful for fault injection. The result includes how many stored sessions the rule matches.",
	InputSchema: createRuleSchema(),
	Annotations: &sdk.ToolAnnotations{DestructiveHint: new(false), OpenWorldHint: new(false)},
}

var updateRuleTool = &sdk.Tool{
	Name:  "update_rule",
	Title: "Update an intercept rule",
	Description: "Change a rule that was created through MCP: rename it, enable or disable it, replace its conditions or actions, change its priority or expiry. " +
		"Fields left out keep their values. Conditions and actions are replaced as a whole, and values that list_rules shows redacted, withheld or cut can't be written back, so give them in full. " +
		ruleSyntax + " Rules the user made in Sniffy are read-only unless the user allowed MCP to manage all rules and plugins.",
	InputSchema: updateRuleSchema(),
	Annotations: &sdk.ToolAnnotations{DestructiveHint: new(true), IdempotentHint: true, OpenWorldHint: new(false)},
}

var deleteRuleTool = &sdk.Tool{
	Name:  "delete_rule",
	Title: "Delete an intercept rule",
	Description: "Delete a rule that was created through MCP. The user is asked to confirm when the client supports it. " +
		"Rules the user made in Sniffy are read-only unless the user allowed MCP to manage all rules and plugins.",
	InputSchema: mustSchema[deleteRuleInput](),
	Annotations: &sdk.ToolAnnotations{DestructiveHint: new(true), IdempotentHint: true, OpenWorldHint: new(false)},
}

func setRuleSchema(sch *jsonschema.Schema) {
	setEnum(sch, "logic", "and", "or")
	cond := sch.Properties["conditions"].Items
	setEnum(cond, "type", service.RuleConditionTypes...)
	setEnum(cond, "operator", service.RuleOperators...)
	action := sch.Properties["actions"].Items
	setEnum(action, "type", append(slices.Clone(service.RuleRequestActions), service.RuleResponseActions...)...)
	action.Properties["milliseconds"].Minimum = new(0.0)
	action.Properties["milliseconds"].Maximum = new(60000.0)
}

func createRuleSchema() *jsonschema.Schema {
	sch := mustSchema[createRuleInput]()
	setRuleSchema(sch)
	from := sch.Properties["fromSession"]
	setEnum(from, "kind", service.FlowRuleMock, service.FlowRuleBlock, service.FlowRuleDelay, service.FlowRuleRedirect, service.FlowRuleSetReqHeader)
	sch.Properties["ttlMinutes"].Minimum = new(0.0)
	sch.Properties["ttlMinutes"].Maximum = new(float64(maxRuleTTLMinutes))
	return sch
}

func updateRuleSchema() *jsonschema.Schema {
	sch := mustSchema[updateRuleInput]()
	setRuleSchema(sch)
	sch.Properties["ttlMinutes"].Minimum = new(0.0)
	sch.Properties["ttlMinutes"].Maximum = new(float64(maxRuleTTLMinutes))
	return sch
}

// logicOperator 把 and / or 换成规则里的写法，空串表示取默认的 AND。
func logicOperator(logic string) string { return strings.ToUpper(logic) }

func (in createRuleInput) rule() (*service.InterceptRule, error) {
	actions, err := toActions(in.Actions)
	if err != nil {
		return nil, err
	}
	r := &service.InterceptRule{
		Name: in.Name, Description: in.Description, Enabled: in.Enabled == nil || *in.Enabled,
		LogicOperator: logicOperator(in.Logic), Conditions: toConditions(in.Conditions), Actions: actions,
	}
	if in.Priority != nil {
		r.Priority = *in.Priority
	}
	return r, nil
}

func (in createRuleInput) auditSummary(r *service.AgentRedactor) string {
	if in.FromSession != nil {
		b, _ := json.Marshal(map[string]any{"fromSession": in.FromSession.ID, "kind": in.FromSession.Kind, "dryRun": in.DryRun, "ttlMinutes": in.TTLMinutes})
		return string(b)
	}
	extra := map[string]any{}
	actions, err := toActions(in.Actions)
	if err != nil {
		extra["actions"] = "invalid"
	}
	rule := &service.InterceptRule{Name: in.Name, Conditions: toConditions(in.Conditions), Actions: actions}
	if in.DryRun {
		extra["dryRun"] = true
	}
	if in.TTLMinutes != 0 {
		extra["ttlMinutes"] = in.TTLMinutes
	}
	return ruleSummary(rule, r, extra)
}

func (in updateRuleInput) auditSummary(r *service.AgentRedactor) string {
	extra := map[string]any{}
	actions, err := toActions(in.Actions)
	if err != nil {
		extra["actions"] = "invalid"
	}
	rule := &service.InterceptRule{ID: in.ID, Conditions: toConditions(in.Conditions), Actions: actions}
	if in.Name != nil {
		rule.Name = *in.Name
	}
	if in.Enabled != nil {
		extra["enabled"] = *in.Enabled
	}
	if in.TTLMinutes != nil {
		extra["ttlMinutes"] = *in.TTLMinutes
	}
	return ruleSummary(rule, r, extra)
}

// ruleSummary 是审计里的规则：头值、URL 与正文按 list_rules 的方式脱敏。
func ruleSummary(rule *service.InterceptRule, r *service.AgentRedactor, extra map[string]any) string {
	c := r.Rule(rule)
	clipRule(&c)
	b, _ := json.Marshal(struct {
		ID         string                       `json:"id,omitempty"`
		Name       string                       `json:"name,omitempty"`
		Conditions []service.InterceptCondition `json:"conditions,omitempty"`
		Actions    []service.InterceptAction    `json:"actions,omitempty"`
		Extra      map[string]any               `json:"options,omitempty"`
	}{c.ID, c.Name, c.Conditions, c.Actions, extra})
	return string(b)
}

func (s *Server) createRule(ctx context.Context, req *sdk.CallToolRequest, in createRuleInput) (*sdk.CallToolResult, ruleWriteOutput, error) {
	if err := checkWriteBack("the rule", in.Conditions, in.Actions, in.FromSession); err != nil {
		return nil, ruleWriteOutput{}, err
	}
	rule, err := s.buildRule(in)
	if err != nil {
		return nil, ruleWriteOutput{}, err
	}
	preview, err := s.svc.PreviewAgentRule(rule, rules.WouldApply)
	if err != nil {
		return nil, ruleWriteOutput{}, err
	}
	if in.DryRun {
		return nil, ruleWriteOutput{Rule: s.shownRule(rule), DryRun: true, Preview: &preview}, nil
	}
	w := service.AgentRuleWrite{CreatedBy: createdBy(req), TTL: time.Duration(in.TTLMinutes) * time.Minute, First: in.Priority == nil}
	created, err := s.svc.CreateAgentRule(rule, w)
	if err != nil {
		return nil, ruleWriteOutput{}, err
	}
	noteObject(ctx, created.ID)
	return nil, ruleWriteOutput{Rule: s.shownRule(created), Preview: &preview}, nil
}

// buildRule 按参数或会话生成待写入的规则。
func (s *Server) buildRule(in createRuleInput) (*service.InterceptRule, error) {
	if in.FromSession == nil {
		return in.rule()
	}
	if len(in.Conditions) > 0 || len(in.Actions) > 0 || in.Logic != "" {
		return nil, errors.New("give either fromSession or conditions and actions, not both; use update_rule afterwards to add more")
	}
	f := in.FromSession
	o := service.FlowRuleOverrides{
		Status: f.Status, Body: f.Body, JSONSet: f.JSONSet, DelayMs: f.DelayMs, URL: f.URL, HeaderName: f.HeaderName, HeaderValue: f.HeaderValue,
	}
	name := in.Name
	if name == "" {
		name = f.Kind + " from session " + f.ID
	}
	rule, err := s.svc.AgentRuleFromFlow(f.ID, f.Kind, name, o)
	if err != nil {
		return nil, err
	}
	rule.Description = in.Description
	rule.Enabled = in.Enabled == nil || *in.Enabled
	if in.Priority != nil {
		rule.Priority = *in.Priority
	}
	return rule, nil
}

func (s *Server) updateRule(ctx context.Context, req *sdk.CallToolRequest, in updateRuleInput) (*sdk.CallToolResult, ruleWriteOutput, error) {
	if err := checkWriteBack("the rule", in.Conditions, in.Actions); err != nil {
		return nil, ruleWriteOutput{}, err
	}
	actions, err := toActions(in.Actions)
	if err != nil {
		return nil, ruleWriteOutput{}, err
	}
	w := service.AgentRuleWrite{ManageAll: s.Access().ManageAll}
	if in.TTLMinutes != nil {
		w.TTL = time.Duration(*in.TTLMinutes) * time.Minute
		if *in.TTLMinutes == 0 {
			w.TTL = -1
		}
	}
	updated, err := s.svc.UpdateAgentRule(in.ID, func(r *service.InterceptRule) {
		in.apply(r, actions)
	}, w)
	if err != nil {
		return nil, ruleWriteOutput{}, ruleError(in.ID, err)
	}
	noteObject(ctx, updated.ID)
	return nil, ruleWriteOutput{Rule: s.shownRule(updated)}, nil
}

func (in updateRuleInput) apply(r *service.InterceptRule, actions []service.InterceptAction) {
	if in.Name != nil {
		r.Name = *in.Name
	}
	if in.Description != nil {
		r.Description = *in.Description
	}
	if in.Enabled != nil {
		r.Enabled = *in.Enabled
	}
	if in.Logic != "" {
		r.LogicOperator = logicOperator(in.Logic)
	}
	if in.Conditions != nil {
		r.Conditions = toConditions(in.Conditions)
	}
	if in.Actions != nil {
		r.Actions = actions
	}
	if in.Priority != nil {
		r.Priority = *in.Priority
	}
}

func (s *Server) deleteRule(ctx context.Context, req *sdk.CallToolRequest, in deleteRuleInput) (*sdk.CallToolResult, ruleWriteOutput, error) {
	manageAll := s.Access().ManageAll
	rule, err := s.svc.AgentRule(in.ID)
	if err == nil && !manageAll && !service.IsAgentSource(rule.CreatedBy) {
		err = service.ErrRuleNotOwned
	}
	if err != nil {
		return nil, ruleWriteOutput{}, ruleError(in.ID, err)
	}
	ask, err := confirm(req, fmt.Sprintf("Delete the Sniffy rule %q (%s)?", truncate(rule.Name, maxFieldChars), rule.ID))
	if ask != nil || err != nil {
		return ask, ruleWriteOutput{}, err
	}
	deleted, err := s.svc.DeleteAgentRule(in.ID, manageAll)
	if err != nil {
		return nil, ruleWriteOutput{}, ruleError(in.ID, err)
	}
	noteObject(ctx, deleted.ID)
	return nil, ruleWriteOutput{Rule: s.shownRule(deleted), Deleted: true}, nil
}

func ruleError(id string, err error) error {
	if errors.Is(err, service.ErrRuleNotFound) {
		return fmt.Errorf("rule %q not found; list_rules shows the current rules", id)
	}
	return err
}

// shownRule 是返回给模型的规则，脱敏与截短同 list_rules。
func (s *Server) shownRule(rule *service.InterceptRule) *service.InterceptRule {
	c := service.NewAgentRedactor(nil, false).Rule(rule)
	clipRule(&c)
	return &c
}
