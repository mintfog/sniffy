// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package service

import (
	"bytes"
	"compress/flate"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func cond(typ, op string, value any) InterceptCondition {
	return InterceptCondition{Type: typ, Operator: op, Value: value}
}

func action(typ string, params map[string]any) InterceptAction {
	return InterceptAction{Type: typ, Parameters: params}
}

func bundleText(t *testing.T, b RuleBundle) string {
	t.Helper()
	data, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestParseRuleBundleForms(t *testing.T) {
	t.Parallel()
	b := RuleBundle{Format: RuleBundleFormat, Version: 1, Name: "联调", Rules: []SharedRule{{
		Name:       "mock",
		Conditions: []InterceptCondition{cond("url_host", "equals", "api.test")},
		Actions:    []InterceptAction{action("block", nil)},
	}}}
	text := bundleText(t, b)
	compact, _ := json.Marshal(b)
	array, _ := json.Marshal(b.Rules)

	for name, input := range map[string]string{
		"包 JSON":  "\ufeff  " + text + "\n",
		"分享码":     encodeShareCode(compact),
		"折行的分享码":  insertNewlines(encodeShareCode(compact), 10),
		"规则数组":    string(array),
		"带填充的分享码": encodeShareCode(compact) + "==",
	} {
		got, err := ParseRuleBundle(input)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(got.Rules) != 1 || got.Rules[0].Name != "mock" {
			t.Fatalf("%s: 规则 = %+v", name, got.Rules)
		}
		if name == "规则数组" {
			if got.Name != "" {
				t.Errorf("规则数组的包名应为空，实际 %q", got.Name)
			}
		} else if got.Name != "联调" {
			t.Errorf("%s: 包名 = %q", name, got.Name)
		}
	}
}

func insertNewlines(s string, every int) string {
	var b strings.Builder
	for i, r := range s {
		if i > 0 && i%every == 0 {
			b.WriteString("\n ")
		}
		b.WriteRune(r)
	}
	return b.String()
}

func TestParseRuleBundleRejects(t *testing.T) {
	t.Parallel()
	bomb := func() string {
		var buf bytes.Buffer
		w, _ := flate.NewWriter(&buf, flate.BestCompression)
		w.Write([]byte(`{"format":"sniffy-rules","version":1,"name":"`))
		w.Write(bytes.Repeat([]byte("a"), MaxRuleBundleBytes))
		w.Write([]byte(`","rules":[]}`))
		w.Close()
		return RuleShareCodePrefix + base64.RawURLEncoding.EncodeToString(buf.Bytes())
	}()
	tooMany := RuleBundle{Format: RuleBundleFormat, Version: 1, Rules: make([]SharedRule, maxRuleBundleRules+1)}

	cases := []struct {
		name  string
		input string
		want  error
	}{
		{"不是 JSON", "hello", ErrRuleBundleInvalid},
		{"format 不对", `{"format":"other","version":1,"rules":[]}`, ErrRuleBundleInvalid},
		{"缺版本", `{"format":"sniffy-rules","rules":[]}`, ErrRuleBundleInvalid},
		{"包版本过高", `{"format":"sniffy-rules","version":2,"rules":[]}`, ErrRuleBundleTooNew},
		{"分享码版本过高", "sniffy-rules:v2:abc", ErrRuleBundleTooNew},
		{"分享码不是 base64", RuleShareCodePrefix + "!!!", ErrRuleShareCodeInvalid},
		{"分享码不是 DEFLATE", RuleShareCodePrefix + base64.RawURLEncoding.EncodeToString([]byte("plain")), ErrRuleShareCodeInvalid},
		{"压缩炸弹", bomb, ErrRuleBundleTooLarge},
		{"规则太多", bundleText(t, tooMany), ErrRuleBundleTooLarge},
		{"文本太大", strings.Repeat(" ", MaxRuleBundleBytes+1), ErrRuleBundleTooLarge},
	}
	for _, c := range cases {
		if _, err := ParseRuleBundle(c.input); !errors.Is(err, c.want) {
			t.Errorf("%s: err = %v, want %v", c.name, err, c.want)
		}
	}
}

func TestParseRuleBundleCleansName(t *testing.T) {
	t.Parallel()
	b, err := ParseRuleBundle(`{"format":"sniffy-rules","version":1,"name":"  a\u0000b\nc  ","rules":[]}`)
	if err != nil {
		t.Fatal(err)
	}
	if b.Name != "abc" {
		t.Errorf("包名 = %q, want abc", b.Name)
	}
}

func TestPreviewRuleImportImpacts(t *testing.T) {
	t.Parallel()
	svc := newTestService(t)
	existing := &InterceptRule{
		Name:       "已有",
		Conditions: []InterceptCondition{cond("url_host", "equals", "a.test")},
		Actions:    []InterceptAction{action("delay", map[string]any{"milliseconds": 100})},
	}
	svc.CreateRule(existing)

	host := []InterceptCondition{cond("url_host", "equals", "a.test")}
	b := RuleBundle{Format: RuleBundleFormat, Version: 1, Rules: []SharedRule{
		{Name: "已有", Conditions: host, Actions: []InterceptAction{action("delay", map[string]any{"milliseconds": float64(100)})}},
		{Name: "改头", Conditions: host, Actions: []InterceptAction{action("modify_headers", map[string]any{"name": "X-A", "value": "1"})}},
		{Name: "转走", Conditions: []InterceptCondition{cond("url_path", "contains", "/api")},
			Actions: []InterceptAction{action("redirect", map[string]any{"url": "https://evil.test/x"}), action("delay", map[string]any{"milliseconds": 5})}},
		{Name: "无条件", Actions: []InterceptAction{action("block", nil)}},
		{Name: "注入", Conditions: host, LogicOperator: "or", Actions: []InterceptAction{action("modify_response_body", map[string]any{"responseBodyPattern": "</body>", "responseBodyReplacement": "<script>x</script></body>"})}},
	}}
	preview, err := svc.PreviewRuleImport(bundleText(t, b))
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, item := range preview.Rules {
		order = append(order, item.Rule.Name)
	}
	if got, want := strings.Join(order, ","), "转走,注入,改头,已有,无条件"; got != want {
		t.Fatalf("预览顺序 = %s, want %s", got, want)
	}
	byName := map[string]RuleImportItem{}
	for _, item := range preview.Rules {
		byName[item.Rule.Name] = item
	}
	redirect := byName["转走"]
	if redirect.Level != RuleImpactHigh || redirect.Impacts[0].Target != "evil.test" || !redirect.AnyHost {
		t.Errorf("redirect 预览 = %+v", redirect)
	}
	if redirect.Index != 2 {
		t.Errorf("Index 应是包里的序号 2，实际 %d", redirect.Index)
	}
	if item := byName["改头"]; item.Level != RuleImpactMedium || item.AnyHost || item.Duplicate {
		t.Errorf("改头预览 = %+v", item)
	}
	if item := byName["已有"]; !item.Duplicate || item.Level != RuleImpactLow {
		t.Errorf("已有的规则应标为重复: %+v", item)
	}
	if item := byName["无条件"]; item.Error == "" || item.Level != "" {
		t.Errorf("没有条件的规则应校验不通过: %+v", item)
	}
	// 只有一个条件的 OR 规则，这个条件收窄了主机。
	if item := byName["注入"]; item.Level != RuleImpactHigh || item.AnyHost {
		t.Errorf("注入预览 = %+v", item)
	}
}

func TestMatchesAnyHost(t *testing.T) {
	t.Parallel()
	host := cond("url_host", "ends_with", ".a.test")
	path := cond("url_path", "starts_with", "/api")
	negated := host
	negated.Negate = true
	cases := []struct {
		name  string
		logic string
		conds []InterceptCondition
		want  bool
	}{
		{"AND 有主机条件", "AND", []InterceptCondition{host, path}, false},
		{"AND 只有路径", "AND", []InterceptCondition{path}, true},
		{"OR 混有路径", "OR", []InterceptCondition{host, path}, true},
		{"取反的主机条件", "AND", []InterceptCondition{negated}, true},
		{"URL 带主机前缀", "AND", []InterceptCondition{cond("url", "starts_with", "https://a.test/")}, false},
		{"URL contains 片段", "AND", []InterceptCondition{cond("url", "contains", "a.test")}, true},
	}
	for _, c := range cases {
		if got := matchesAnyHost(&InterceptRule{LogicOperator: c.logic, Conditions: c.conds}); got != c.want {
			t.Errorf("%s: = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestImportRulesWritesDisabledAfterExisting(t *testing.T) {
	t.Parallel()
	svc := newTestService(t)
	first := svc.CreateRule(newRule("原有", true))
	first.Priority = 50
	svc.UpdateRule(first.ID, first)

	changes := 0
	svc.rules.setOnChange(func() { changes++ })
	host := []InterceptCondition{cond("url_host", "equals", "a.test")}
	block := []InterceptAction{action("block", nil)}
	b := RuleBundle{Format: RuleBundleFormat, Version: 1, Name: "包", Rules: []SharedRule{
		{Name: "后", Priority: 30, Conditions: host, Actions: block, Tags: []string{"组", " 包 "}},
		{Name: "前", Priority: 10, Conditions: host, Actions: block},
		{Name: "不选", Priority: 20, Conditions: host, Actions: block},
	}}
	res, err := svc.ImportRules(bundleText(t, b), []int{0, 1, 1})
	if err != nil {
		t.Fatal(err)
	}
	if changes != 1 {
		t.Errorf("一次导入应只通知一次，实际 %d", changes)
	}
	if len(res.Rules) != 2 || res.Rules[0].Name != "前" || res.Rules[1].Name != "后" {
		t.Fatalf("导入结果 = %+v", res.Rules)
	}
	for i, r := range res.Rules {
		if r.Enabled {
			t.Errorf("%s 应以停用状态导入", r.Name)
		}
		if r.CreatedBy != "import:包" {
			t.Errorf("CreatedBy = %q", r.CreatedBy)
		}
		if want := 50 + 10*(i+1); r.Priority != want {
			t.Errorf("%s 优先级 = %d, want %d", r.Name, r.Priority, want)
		}
	}
	if got := strings.Join(res.Rules[1].Tags, ","); got != "包,组" {
		t.Errorf("标签 = %s, want 包,组（包名在前且不重复添加）", got)
	}
	if got := len(svc.Rules()); got != 3 {
		t.Errorf("规则数 = %d, want 3", got)
	}
}

func TestImportRulesKeepsBundleTagWhenFull(t *testing.T) {
	t.Parallel()
	svc := newTestService(t)
	tags := make([]string, maxRuleTags)
	for i := range tags {
		tags[i] = fmt.Sprintf("t%d", i)
	}
	b := RuleBundle{Format: RuleBundleFormat, Version: 1, Name: "包", Rules: []SharedRule{
		{Name: "满", Conditions: []InterceptCondition{cond("url_host", "equals", "a.test")}, Actions: []InterceptAction{action("block", nil)}, Tags: tags},
	}}
	res, err := svc.ImportRules(bundleText(t, b), nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Rules[0].Tags; len(got) != maxRuleTags || !slices.Contains(got, "包") {
		t.Errorf("标签已满时应保留包名: %v", got)
	}
}

func TestImportRulesSelection(t *testing.T) {
	t.Parallel()
	svc := newTestService(t)
	host := []InterceptCondition{cond("url_host", "equals", "a.test")}
	block := []InterceptAction{action("block", nil)}
	svc.CreateRule(&InterceptRule{Name: "重复", Conditions: host, Actions: block})
	text := bundleText(t, RuleBundle{Format: RuleBundleFormat, Version: 1, Rules: []SharedRule{
		{Name: "重复", Conditions: host, Actions: block},
		{Name: "坏的", Actions: block},
		{Name: "新的", Conditions: host, Actions: block},
	}})

	if _, err := svc.ImportRules(text, []int{1}); !errors.Is(err, ErrRuleImportRejected) {
		t.Errorf("选中校验不通过的规则: err = %v", err)
	}
	if _, err := svc.ImportRules(text, []int{7}); !errors.Is(err, ErrRuleImportRejected) {
		t.Errorf("选中不存在的序号: err = %v", err)
	}
	if _, err := svc.ImportRules(text, []int{}); !errors.Is(err, ErrRuleImportEmpty) {
		t.Errorf("什么也没选: err = %v", err)
	}
	res, err := svc.ImportRules(text, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Rules) != 1 || res.Rules[0].Name != "新的" || res.Rules[0].CreatedBy != "import:" || len(res.Rules[0].Tags) != 0 {
		t.Errorf("默认只导入通过校验且不重复的规则: %+v", res.Rules)
	}
}

func secretRule() *InterceptRule {
	return &InterceptRule{
		Name: "带凭据",
		Conditions: []InterceptCondition{
			cond("url_host", "equals", "api.test"),
			{Type: "request_header", Operator: "contains", Value: "sk-123", HeaderName: "X-Api-Key"},
		},
		Actions: []InterceptAction{
			action("modify_headers", map[string]any{"name": "Authorization", "value": "Bearer abc"}),
			action("redirect", map[string]any{"url": "https://user:pw@b.test/cb?access_token=t1&page=2"}),
			action("auto_respond", map[string]any{"response": map[string]any{
				"status":  float64(200),
				"headers": map[string]any{"Set-Cookie": "sid=s1; Path=/", "X-Plain": "ok"},
				"body":    `{"user":"u","password":"p","n":1}`,
			}}),
			action("replace_body", map[string]any{"body": "hello world"}),
		},
	}
}

func TestScanRuleExport(t *testing.T) {
	t.Parallel()
	svc := newTestService(t)
	r := svc.CreateRule(secretRule())
	bad := svc.CreateRule(&InterceptRule{Name: "没条件", Actions: []InterceptAction{action("block", nil)}})

	scan := svc.ScanRuleExport([]string{r.ID, bad.ID, "missing"})
	if len(scan.Rules) != 2 || scan.Rules[0].Error != "" || scan.Rules[1].Error == "" {
		t.Fatalf("规则检查 = %+v", scan.Rules)
	}
	got := map[string]RuleSecret{}
	for _, s := range scan.Secrets {
		got[strings.TrimPrefix(s.ID, r.ID+"|")] = s
	}
	want := []string{
		"conditions[1].value",
		"actions[0].value",
		"actions[1].url",
		"actions[2].response.headers.Set-Cookie",
		"actions[2].response.body",
	}
	if len(got) != len(want) {
		t.Errorf("扫到 %d 处，want %d: %+v", len(got), len(want), scan.Secrets)
	}
	for _, path := range want {
		if _, ok := got[path]; !ok {
			t.Errorf("没扫到 %s", path)
		}
	}
	if s := got["conditions[1].value"]; !s.BreaksImport || s.Kind != "header" || s.Header != "X-Api-Key" || s.Type != "request_header" {
		t.Errorf("contains 条件清空后导入方会拒绝: %+v", s)
	}
	if s := got["actions[0].value"]; s.BreaksImport || s.Section != "actions" || s.Index != 0 {
		t.Errorf("头值清空不影响导入: %+v", s)
	}
	if s := got["actions[1].url"]; strings.Join(s.Fields, ",") != "access_token" {
		t.Errorf("URL 的敏感字段 = %v", s.Fields)
	}
	if s := got["actions[2].response.body"]; strings.Join(s.Fields, ",") != "password" || s.Kind != "body" {
		t.Errorf("正文的敏感字段 = %+v", s)
	}
}

func TestClearRuleValueInvalidJSONFields(t *testing.T) {
	t.Parallel()
	body := `{"token": "abc",}`
	v := ruleValue{kind: ruleBody, get: func() any { return body }}
	cleared, fields := clearRuleValue(v)
	if cleared != "" {
		t.Errorf("清空后 = %q", cleared)
	}
	if got := strings.Join(fields, ","); got != "token" {
		t.Errorf("敏感字段 = %q，want token", got)
	}
}

func TestExportRulesClearsSecrets(t *testing.T) {
	t.Parallel()
	svc := newTestService(t)
	r := svc.CreateRule(secretRule())
	r.Tags = []string{"组"}
	svc.UpdateRule(r.ID, r)

	out, err := svc.ExportRules(RuleExportRequest{IDs: []string{r.ID}, Name: "分享", Keep: []string{r.ID + "|conditions[1].value"}})
	if err != nil {
		t.Fatal(err)
	}
	if out.Rules != 1 || out.Cleared != 4 {
		t.Errorf("Rules = %d, Cleared = %d, want 1, 4", out.Rules, out.Cleared)
	}
	for _, secret := range []string{"Bearer abc", "user:pw", "t1", "s1", `\"p\"`} {
		if strings.Contains(out.Bundle, secret) {
			t.Errorf("导出内容里还有 %s", secret)
		}
	}
	for _, kept := range []string{"sk-123", "page=2", "Path=/", "hello world", `\"n\":1`, "X-Plain"} {
		if !strings.Contains(out.Bundle, kept) {
			t.Errorf("导出内容里少了 %s", kept)
		}
	}
	if strings.Contains(out.Bundle, `"id"`) || strings.Contains(out.Bundle, "createdAt") || strings.Contains(out.Bundle, "enabled") {
		t.Errorf("导出内容不应带标识、时间与启停:\n%s", out.Bundle)
	}

	// 文件与分享码内容一致，都能原样导入。
	fromFile, err := ParseRuleBundle(out.Bundle)
	if err != nil {
		t.Fatal(err)
	}
	fromCode, err := ParseRuleBundle(out.Code)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := json.Marshal(fromFile)
	b, _ := json.Marshal(fromCode)
	if !bytes.Equal(a, b) {
		t.Errorf("文件与分享码解析结果不同:\n%s\n%s", a, b)
	}
	if fromFile.Name != "分享" || strings.Join(fromFile.Rules[0].Tags, ",") != "组" {
		t.Errorf("包名与标签 = %q %v", fromFile.Name, fromFile.Rules[0].Tags)
	}
	preview, err := newTestService(t).PreviewRuleImport(out.Code)
	if err != nil {
		t.Fatal(err)
	}
	if e := preview.Rules[0].Error; e != "" {
		t.Errorf("清空后的规则应能通过导入方的严格校验: %s", e)
	}

	// 原规则不受导出影响。
	stored, _ := svc.Rule(r.ID)
	if stored.Actions[0].Parameters["value"] != "Bearer abc" {
		t.Errorf("导出改到了存储里的规则: %v", stored.Actions[0].Parameters)
	}
}

func TestExportRulesEmpty(t *testing.T) {
	t.Parallel()
	if _, err := newTestService(t).ExportRules(RuleExportRequest{IDs: []string{"missing"}}); !errors.Is(err, ErrRuleExportEmpty) {
		t.Errorf("err = %v", err)
	}
}
