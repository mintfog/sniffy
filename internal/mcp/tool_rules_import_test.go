// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package mcp

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/mintfog/sniffy/internal/service"
)

func TestImportRules(t *testing.T) {
	svc := newTestService(t)
	host := []service.InterceptCondition{{Type: "url_host", Operator: "equals", Value: "a.test"}}
	src := svc.CreateRule(&service.InterceptRule{Name: "加令牌", Enabled: true, Conditions: host,
		Actions: []service.InterceptAction{{Type: "modify_headers", Parameters: map[string]any{"name": "Authorization", "value": "Bearer s3cret"}}}})
	share, err := svc.ExportRules(service.RuleExportRequest{IDs: []string{src.ID}, Name: "联调", Keep: []string{src.ID + "|actions[0].value"}})
	if err != nil {
		t.Fatal(err)
	}
	svc.DeleteRule(src.ID)

	s := newServer(t, svc, Access{Modify: true})
	cs := connect(t, s, "")
	_, res := call(t, cs, "import_rules", map[string]any{"text": share.Code, "dryRun": true})
	preview := structured[importRulesOutput](t, res)
	if preview.Bundle != "联调" || len(preview.Preview) != 1 || preview.Preview[0].Level != service.RuleImpactMedium {
		t.Fatalf("预览 %+v", preview)
	}
	if text, _ := call(t, cs, "import_rules", map[string]any{"text": share.Code, "dryRun": true}); strings.Contains(text, "s3cret") {
		t.Errorf("预览里的凭据应脱敏: %s", text)
	}
	if len(svc.Rules()) != 0 {
		t.Fatal("dryRun 不应写入")
	}

	_, res = call(t, cs, "import_rules", map[string]any{"text": share.Code})
	out := structured[importRulesOutput](t, res)
	rules := svc.Rules()
	if len(out.Imported) != 1 || len(rules) != 1 || rules[0].Enabled || rules[0].CreatedBy != "import:联调" || out.Bundle != "联调" {
		t.Fatalf("导入 %+v，存储 %+v", out, rules)
	}

	if text, res := call(t, cs, "import_rules", map[string]any{"text": share.Code}); !res.IsError || !strings.Contains(text, "already present") {
		t.Errorf("再导入一次: %s", text)
	}
	if text, res := call(t, cs, "import_rules", map[string]any{"text": "hello"}); !res.IsError || !strings.Contains(text, "not a Sniffy rule share code") {
		t.Errorf("不是分享码: %s", text)
	}

	// Activity 最新的在前：两次失败之前是写入的那一次。
	got := s.Activity()
	if imported := got[2]; imported.Tool != "import_rules" || !slices.Equal(imported.Objects, []string{rules[0].ID}) {
		t.Errorf("审计 %+v", imported)
	}
	for _, e := range got {
		if strings.Contains(e.Args, "s3cret") || strings.Contains(e.Args, service.RuleShareCodePrefix) {
			t.Errorf("审计不应记包的原文: %s", e.Args)
		}
	}
}

func TestImportRulesArrayInput(t *testing.T) {
	svc := newTestService(t)
	s := newServer(t, svc, Access{Modify: true})
	cs := connect(t, s, "")
	rule := func(name, value string) map[string]any {
		return map[string]any{
			"name":       name,
			"conditions": []map[string]any{{"type": "url_host", "operator": "equals", "value": "a.test"}},
			"actions":    []map[string]any{{"type": "modify_headers", "parameters": map[string]any{"name": "Authorization", "value": value}}},
		}
	}
	text := func(rules ...map[string]any) string {
		b, err := json.Marshal(rules)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}

	shown := text(rule("照抄", "Bearer [REDACTED len=22 #5db7f5]"), rule("完整", "Bearer s3cret"))
	if out, res := call(t, cs, "import_rules", map[string]any{"text": shown}); !res.IsError || !strings.Contains(out, "rule 0") {
		t.Errorf("带脱敏占位的规则应拒绝导入: %s", out)
	}
	if len(svc.Rules()) != 0 {
		t.Fatal("拒绝时不应写入")
	}
	if _, res := call(t, cs, "import_rules", map[string]any{"text": shown, "indexes": []int{1}}); res.IsError {
		t.Error("没选中带占位的规则时应能导入")
	}

	call(t, cs, "import_rules", map[string]any{"text": text(rule("甲", "Bearer a"), rule("乙", "Bearer b")), "indexes": []int{}})
	if n := len(svc.Rules()); n != 3 {
		t.Errorf("indexes 为空数组应导入全部，存储里有 %d 条", n)
	}
}
