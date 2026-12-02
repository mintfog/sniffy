// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package service

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mintfog/sniffy/internal/core"
	"github.com/mintfog/sniffy/internal/flow"
)

func agentRule(name string) *InterceptRule {
	return &InterceptRule{
		Name: name, Enabled: true,
		Conditions: []InterceptCondition{{Type: "url_host", Operator: "equals", Value: "a.test"}},
		Actions:    []InterceptAction{{Type: "block", Parameters: map[string]any{}, Enabled: true}},
	}
}

// TestRuleExpirySurvivesRestart 到期时刻随规则落盘：加载时已到期的被删除并落盘，未到期的按时清理并通知界面。
func TestRuleExpirySurvivesRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rules.json")
	gone := agentRule("gone")
	gone.ID, gone.ExpiresAt = "gone", time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)
	soon := agentRule("soon")
	soon.ID, soon.ExpiresAt = "soon", time.Now().Add(1500*time.Millisecond).UTC().Format(time.RFC3339)
	kept := agentRule("kept")
	kept.ID = "kept"
	data, _ := json.Marshal([]*InterceptRule{gone, soon, kept})
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}

	rs := newRuleStore(path)
	changed := make(chan struct{}, 1)
	rs.setOnChange(func() { changed <- struct{}{} })
	if data, _ := os.ReadFile(path); strings.Contains(string(data), `"gone"`) {
		t.Error("加载时应删除已到期的规则并落盘")
	}
	if got := ruleIDs(rs.list()); len(got) != 2 || got[0] != "soon" {
		t.Fatalf("加载后 %v", got)
	}
	select {
	case <-changed:
	case <-time.After(5 * time.Second):
		t.Fatal("到期后应清理并通知")
	}
	if got := ruleIDs(newRuleStore(path).list()); len(got) != 1 || got[0] != "kept" {
		t.Errorf("清理应落盘，重启后 %v", got)
	}
}

// TestExpiredRuleHiddenBeforeSweep 清理的定时器还没触发时，到期的规则已经不再列出、取不到、改不了。
func TestExpiredRuleHiddenBeforeSweep(t *testing.T) {
	rs := newRuleStore("")
	r := agentRule("late")
	r.ID, r.ExpiresAt = "late", time.Now().Add(-time.Second).UTC().Format(time.RFC3339)
	r.setExpiry()
	rs.mu.Lock()
	rs.items[r.ID], rs.order, rs.nextExpiry = r, []string{r.ID}, r.expires
	rs.mu.Unlock()
	if got := rs.list(); len(got) != 0 {
		t.Errorf("列出了 %v", ruleIDs(got))
	}
	if _, ok := rs.get(r.ID); ok {
		t.Error("取到了到期的规则")
	}
	if _, ok := rs.toggle(r.ID, false); ok {
		t.Error("改动了到期的规则")
	}
}

// TestUIEditsKeepSourceAndExpiry 界面与 REST 的编辑不改来源与到期时刻，新建时也设不了它们。
func TestUIEditsKeepSourceAndExpiry(t *testing.T) {
	svc := newTestService(t)
	r, err := svc.CreateAgentRule(agentRule("mine"), AgentRuleWrite{CreatedBy: "mcp:x", TTL: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	edit := agentRule("edited")
	edit.CreatedBy, edit.ExpiresAt = "", ""
	updated, ok := svc.UpdateRule(r.ID, edit)
	if !ok || updated.Name != "edited" || updated.CreatedBy != "mcp:x" || updated.ExpiresAt != r.ExpiresAt {
		t.Errorf("编辑后 %+v", updated)
	}
	forged := agentRule("forged")
	forged.CreatedBy, forged.ExpiresAt = "mcp:x", time.Now().Add(time.Minute).Format(time.RFC3339)
	if c := svc.CreateRule(forged); c.CreatedBy != "" || c.ExpiresAt != "" {
		t.Errorf("界面新建的规则 %+v", c)
	}
}

// TestRulesChangedEvent 规则增删改都发 rules_changed，界面据此重新查询。
func TestRulesChangedEvent(t *testing.T) {
	bus := core.NewEventBus()
	svc := New(nil, bus, "", "")
	events, cancel := bus.Subscribe()
	defer cancel()
	expect := func(what string) {
		t.Helper()
		timeout := time.After(5 * time.Second)
		for {
			select {
			case e := <-events:
				if e.Type == core.EventRulesChanged {
					return
				}
			case <-timeout:
				t.Fatalf("%s 后没有 rules_changed", what)
			}
		}
	}
	r := svc.CreateRule(agentRule("a"))
	expect("新建")
	svc.UpdateRule(r.ID, agentRule("b"))
	expect("更新")
	svc.ToggleRule(r.ID, false)
	expect("开关")
	svc.DeleteRule(r.ID)
	expect("删除")
	if _, err := svc.CreateAgentRule(agentRule("c"), AgentRuleWrite{}); err != nil {
		t.Fatal(err)
	}
	expect("MCP 新建")
}

// TestUpdateAgentRuleChecks 改动不合法时不落盘；到期时长不能超过上限；用户建的规则可以改与删，改后来源不变。
func TestUpdateAgentRuleChecks(t *testing.T) {
	svc := newTestService(t)
	r, _ := svc.CreateAgentRule(agentRule("mine"), AgentRuleWrite{CreatedBy: "mcp:x"})
	_, err := svc.UpdateAgentRule(r.ID, func(c *InterceptRule) { c.Conditions = nil }, AgentRuleWrite{})
	if err == nil || !strings.Contains(err.Error(), "at least one condition") {
		t.Errorf("err = %v", err)
	}
	if got, _ := svc.AgentRule(r.ID); len(got.Conditions) != 1 {
		t.Error("出错时不应改动")
	}
	for _, op := range []string{"contains", "not_contains", "starts_with", "ends_with"} {
		_, err := svc.UpdateAgentRule(r.ID, func(c *InterceptRule) { c.Conditions[0] = InterceptCondition{Type: "url", Operator: op} }, AgentRuleWrite{})
		if err == nil || !strings.Contains(err.Error(), "needs a value") {
			t.Errorf("%s 不带值: err = %v", op, err)
		}
	}
	_, err = svc.UpdateAgentRule(r.ID, func(c *InterceptRule) {
		c.Conditions[0] = InterceptCondition{Type: "request_header", HeaderName: "Authorization", Operator: "regex", Value: "Bearer s3cret("}
	}, AgentRuleWrite{})
	if err == nil || strings.Contains(err.Error(), "s3cret") {
		t.Errorf("正则的错误不应带出表达式: %v", err)
	}
	if _, err := svc.UpdateAgentRule(r.ID, func(*InterceptRule) {}, AgentRuleWrite{TTL: MaxRuleTTL + time.Minute}); err == nil {
		t.Error("超过上限的到期时长应报错")
	}
	user := svc.CreateRule(agentRule("user"))
	if got, err := svc.UpdateAgentRule(user.ID, func(c *InterceptRule) { c.Enabled = false }, AgentRuleWrite{CreatedBy: "mcp:x"}); err != nil || got.Enabled || got.CreatedBy != "" {
		t.Errorf("改用户规则: %+v, err = %v", got, err)
	}
	if _, err := svc.DeleteAgentRule(user.ID); err != nil {
		t.Errorf("删用户规则: err = %v", err)
	}
	if _, err := svc.DeleteAgentRule("missing"); !errors.Is(err, ErrRuleNotFound) {
		t.Errorf("err = %v", err)
	}
}

// TestUpdateAgentRuleChecksOnlyEdits 用户规则里 MCP 写不出、引擎照常执行的值不妨碍模型改启停与名称；
// 模型改写的条件与动作照样按 MCP 的要求检查。
func TestUpdateAgentRuleChecksOnlyEdits(t *testing.T) {
	svc := newTestService(t)
	delay := func(ms float64) []InterceptAction {
		return []InterceptAction{{Type: "delay", Parameters: map[string]any{"milliseconds": ms}}}
	}
	userRules := map[string]func(*InterceptRule){
		"block 状态码为 0": func(r *InterceptRule) { r.Actions[0].Parameters["statusCode"] = float64(0) },
		"延时 120 秒":     func(r *InterceptRule) { r.Actions = delay(120_000) },
		"延时为 0":        func(r *InterceptRule) { r.Actions = delay(0) },
		"contains 不带值": func(r *InterceptRule) { r.Conditions = []InterceptCondition{{Type: "url", Operator: "contains"}} },
		"没有名称":         func(r *InterceptRule) { r.Name = "" },
	}
	for name, setup := range userRules {
		r := agentRule("user")
		setup(r)
		id := svc.CreateRule(r).ID
		updated, err := svc.UpdateAgentRule(id, func(c *InterceptRule) { c.Enabled = false }, AgentRuleWrite{})
		if err != nil || updated.Enabled {
			t.Errorf("停用%s的用户规则: err = %v", name, err)
		}
	}

	id := svc.CreateRule(agentRule("user")).ID
	edits := map[string]func(*InterceptRule){
		"out of range":     func(c *InterceptRule) { c.Actions = delay(120_000) },
		"needs a value":    func(c *InterceptRule) { c.Conditions[0] = InterceptCondition{Type: "url", Operator: "contains"} },
		"name is required": func(c *InterceptRule) { c.Name = " " },
	}
	for want, edit := range edits {
		if _, err := svc.UpdateAgentRule(id, edit, AgentRuleWrite{}); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v, want %q", err, want)
		}
	}
}

// TestValidateRule REST 写入时挡下静默失效或危害流量的规则。
func TestValidateRule(t *testing.T) {
	cases := []struct {
		rule *InterceptRule
		want string
	}{
		{&InterceptRule{LogicOperator: "XOR"}, "logic"},
		{&InterceptRule{Conditions: []InterceptCondition{{Type: "url", Operator: "regex", Value: "("}}}, "invalid regex"},
		{&InterceptRule{Conditions: []InterceptCondition{{Type: "request_header", HeaderName: "a b"}}}, "invalid header name"},
		{&InterceptRule{Actions: []InterceptAction{{Type: "modify_status", Parameters: map[string]any{"statusCode": float64(42)}}}}, "out of range"},
		{&InterceptRule{Actions: []InterceptAction{{Type: "block", Parameters: map[string]any{"statusCode": float64(-1)}}}}, "out of range"},
		{&InterceptRule{Actions: []InterceptAction{{Type: "modify_headers", Parameters: map[string]any{"name": "X", "value": "a\nb"}}}}, "CR or LF"},
		{&InterceptRule{Actions: []InterceptAction{{Type: "replace_body", Parameters: map[string]any{"contentType": "a\r\n"}}}}, "CR or LF"},
		{&InterceptRule{Actions: []InterceptAction{{Type: "auto_respond", Parameters: map[string]any{"response": map[string]any{"status": float64(1000)}}}}}, "out of range"},
		{&InterceptRule{Actions: []InterceptAction{{Type: "auto_respond", Parameters: map[string]any{"response": map[string]any{"headers": map[string]any{"X": []any{"ok", "a\nb"}}}}}}}, "CR or LF"},
		{&InterceptRule{Actions: []InterceptAction{{Type: "modify_response_headers", Parameters: map[string]any{"responseHeaders": map[string]any{"remove": []any{"bad name"}}}}}}, "invalid header name"},
	}
	for _, c := range cases {
		if err := ValidateRule(c.rule); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: err = %v, want %q", c.rule, err, c.want)
		}
	}
	if err := ValidateRule(newRule("ok", true)); err != nil {
		t.Errorf("合法的规则: %v", err)
	}
}

// TestValidateRuleAcceptsEngineDefaults 引擎能照常执行的值 REST 放行：延时被截断、状态码 0 换成默认值、
// mock 正文不设上限。MCP 写入同样的值时报错。
func TestValidateRuleAcceptsEngineDefaults(t *testing.T) {
	cases := []struct {
		action InterceptAction
		want   string
	}{
		{InterceptAction{Type: "delay", Parameters: map[string]any{"milliseconds": float64(120_000)}}, "milliseconds"},
		{InterceptAction{Type: "block", Parameters: map[string]any{"statusCode": float64(0)}}, "statusCode"},
		{InterceptAction{Type: "auto_respond", Parameters: map[string]any{"response": map[string]any{"status": float64(0)}}}, "response status"},
		{InterceptAction{Type: "auto_respond", Parameters: map[string]any{"response": map[string]any{"body": strings.Repeat("x", maxMockBody+1)}}}, "larger than"},
	}
	for _, c := range cases {
		r := agentRule("limits")
		r.Actions = []InterceptAction{c.action}
		if err := ValidateRule(r); err != nil {
			t.Errorf("REST 写入 %+v: %v", c.action, err)
		}
		if err := validateAgentRule(r); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("MCP 写入 %+v: err = %v, want %q", c.action, err, c.want)
		}
	}
}

// TestAgentRuleFromFlowOverrides 覆盖项只适用于对应的规则类型；jsonSet 按 JSON Pointer 改正文。
func TestAgentRuleFromFlowOverrides(t *testing.T) {
	svc := newTestService(t)
	svc.RecordFlowCompleted(newFlow("j", withResponse(200, "application/json", []byte(`{"a":{"b":[1,2]},"big":12345678901234567890}`))))
	svc.RecordFlowCompleted(newFlow("t", withResponse(200, "text/plain", []byte("plain"))))
	body := "replaced"
	cases := []struct {
		id, kind string
		o        FlowRuleOverrides
		want     string
	}{
		{"j", FlowRuleMock, FlowRuleOverrides{JSONSet: map[string]any{"/a/b/1": "x", "/a/c": nil}}, `{"a":{"b":[1,"x"],"c":null},"big":12345678901234567890}`},
		{"j", FlowRuleMock, FlowRuleOverrides{JSONSet: map[string]any{"/a~1b": 1}}, `"a/b":1`},
		{"j", FlowRuleMock, FlowRuleOverrides{Body: &body, Status: 404}, "replaced"},
		{"j", FlowRuleMock, FlowRuleOverrides{JSONSet: map[string]any{"/a/b/5": 1}}, "error: not an index"},
		{"j", FlowRuleMock, FlowRuleOverrides{JSONSet: map[string]any{"/x/y": 1}}, `error: no key "x"`},
		{"j", FlowRuleMock, FlowRuleOverrides{JSONSet: map[string]any{"a": 1}}, "error: must start with /"},
		{"t", FlowRuleMock, FlowRuleOverrides{JSONSet: map[string]any{"/a": 1}}, "error: needs a JSON response body"},
		{"j", FlowRuleMock, FlowRuleOverrides{Body: &body, JSONSet: map[string]any{"/a": 1}}, "error: either body or jsonSet"},
		{"j", FlowRuleDelay, FlowRuleOverrides{Status: 500}, `error: status does not apply to kind "delay"`},
		{"j", FlowRuleCustom, FlowRuleOverrides{}, "error: not available"},
		{"missing", FlowRuleMock, FlowRuleOverrides{}, `error: session "missing" not found`},
	}
	for _, c := range cases {
		rule, err := svc.AgentRuleFromFlow(c.id, c.kind, "n", c.o)
		if strings.HasPrefix(c.want, "error: ") {
			if err == nil || !strings.Contains(err.Error(), strings.TrimPrefix(c.want, "error: ")) {
				t.Errorf("%s %+v: err = %v", c.kind, c.o, err)
			}
			continue
		}
		if err != nil {
			t.Fatalf("%s %+v: %v", c.kind, c.o, err)
		}
		resp := rule.Actions[0].Parameters["response"].(map[string]any)
		if got := resp["body"].(string); !strings.Contains(got, c.want) {
			t.Errorf("%+v: body = %s", c.o, got)
		}
		if c.o.Status != 0 && resp["status"] != c.o.Status {
			t.Errorf("status = %v", resp["status"])
		}
		if _, final := rule.Actions[0].Parameters["final"]; final {
			t.Errorf("%+v: 改过的 mock 不应再原样回放", c.o)
		}
	}
	if rule, _ := svc.AgentRuleFromFlow("j", FlowRuleMock, "n", FlowRuleOverrides{}); rule.Actions[0].Parameters["final"] != true {
		t.Error("没有覆盖项的 mock 应原样回放")
	}
	if len(svc.Rules()) != 0 {
		t.Error("AgentRuleFromFlow 不应写入存储")
	}
}

// TestPreviewAgentRule 预览只看已完成的会话，进行中的计入 Pending；规则不合法时报错。
func TestPreviewAgentRule(t *testing.T) {
	svc := newTestService(t)
	svc.RecordFlowCompleted(newFlow("done"))
	svc.RecordFlowStarted(newFlow("live"))
	all := func(*InterceptRule, *flow.Flow) (bool, bool) { return true, false }
	p, err := svc.PreviewAgentRule(agentRule("p"), all)
	if err != nil {
		t.Fatal(err)
	}
	if p.Matched != 1 || p.OnRequest != 1 || p.Scanned != 1 || p.Pending != 1 || len(p.Samples) != 1 || p.Samples[0] != "done" {
		t.Errorf("预览 %+v", p)
	}
	if _, err := svc.PreviewAgentRule(&InterceptRule{Name: "x"}, all); err == nil {
		t.Error("不合法的规则应报错")
	}
}

// TestRuleUpdatedAtTellsEditsApart 同一秒内的两次改动给出不同的 updatedAt，界面据此认出后端的新版本。
func TestRuleUpdatedAtTellsEditsApart(t *testing.T) {
	svc := newTestService(t)
	r := svc.CreateRule(agentRule("r"))
	seen := map[string]bool{r.UpdatedAt: true}
	for i := range 4 {
		var updated *InterceptRule
		if i < 2 {
			updated, _ = svc.ToggleRule(r.ID, i == 1)
		} else {
			updated, _ = svc.UpdateRule(r.ID, agentRule("renamed"))
		}
		if seen[updated.UpdatedAt] {
			t.Fatalf("第 %d 次改动的 updatedAt %s 与之前的重复", i+1, updated.UpdatedAt)
		}
		seen[updated.UpdatedAt] = true
	}
}
