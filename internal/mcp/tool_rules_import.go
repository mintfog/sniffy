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

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mintfog/sniffy/internal/service"
)

type importRulesInput struct {
	Text    string `json:"text" jsonschema:"a share code starting with sniffy-rules:v1:, the content of a .sniffy-rules.json file, or a JSON array of rules as in Sniffy's rules.json"`
	Indexes []int  `json:"indexes,omitempty" jsonschema:"index of each rule to import, as listed by dryRun; by default every rule that passes validation and isn't already present"`
	DryRun  bool   `json:"dryRun,omitempty" jsonschema:"only list the rules with what each would do and whether it can be imported"`
}

// auditSummary 不记包的原文：规则里可能带凭据，审计只要知道导入了哪个包的哪几条。
func (in importRulesInput) auditSummary(*service.AgentRedactor) string {
	m := map[string]any{"dryRun": in.DryRun}
	if b, err := service.ParseRuleBundle(in.Text); err == nil {
		m["bundle"], m["rules"] = b.Name, len(b.Rules)
	}
	if in.Indexes != nil {
		m["indexes"] = in.Indexes
	}
	out, _ := json.Marshal(m)
	return string(out)
}

type importPreviewItem struct {
	Index     int                    `json:"index"`
	Rule      *service.InterceptRule `json:"rule"`
	Error     string                 `json:"error,omitempty"`
	Level     string                 `json:"level,omitempty"`
	Impacts   []service.RuleImpact   `json:"impacts,omitempty"`
	AnyHost   bool                   `json:"anyHost,omitempty"`
	Duplicate bool                   `json:"duplicate,omitempty"`
}

type importRulesOutput struct {
	Bundle   string                   `json:"bundle"`
	DryRun   bool                     `json:"dryRun,omitempty"`
	Preview  []importPreviewItem      `json:"preview,omitempty"`
	Imported []*service.InterceptRule `json:"imported,omitempty"`
}

var importRulesTool = &sdk.Tool{
	Name:  "import_rules",
	Title: "Import shared intercept rules",
	Description: "Import intercept rules someone shared from Sniffy. Run it with dryRun first: it lists each rule with the impact of its actions " +
		"(high: redirects requests with their cookies to another host, or rewrites what pages receive; medium: rewrites requests or response headers; low: blocks, delays or changes the status), " +
		"whether it may match every site, whether it is already present, and why a rule can't be imported. " +
		"Imported rules are always disabled; tell the user which rules were imported so they can review and enable them in Sniffy.",
	InputSchema: mustSchema[importRulesInput](),
	Annotations: &sdk.ToolAnnotations{DestructiveHint: new(false), OpenWorldHint: new(false)},
}

func (s *Server) importRules(ctx context.Context, _ *sdk.CallToolRequest, in importRulesInput) (*sdk.CallToolResult, importRulesOutput, error) {
	if in.DryRun {
		preview, err := s.svc.PreviewRuleImport(in.Text)
		if err != nil {
			return nil, importRulesOutput{}, ruleShareError(err)
		}
		out := importRulesOutput{Bundle: preview.Name, DryRun: true}
		for _, item := range preview.Rules {
			r := item.Rule
			out.Preview = append(out.Preview, importPreviewItem{
				Index:     item.Index,
				Rule:      s.shownRule(&service.InterceptRule{Name: r.Name, Description: r.Description, LogicOperator: r.LogicOperator, Conditions: r.Conditions, Actions: r.Actions, Tags: r.Tags}),
				Error:     item.Error,
				Level:     item.Level,
				Impacts:   item.Impacts,
				AnyHost:   item.AnyHost,
				Duplicate: item.Duplicate,
			})
		}
		return nil, out, nil
	}
	// 模型常给可选数组传 []，按没传处理；service 里的空列表表示一条不导。
	if len(in.Indexes) == 0 {
		in.Indexes = nil
	}
	if err := checkImportWriteBack(in); err != nil {
		return nil, importRulesOutput{}, err
	}
	res, err := s.svc.ImportRules(in.Text, in.Indexes)
	if err != nil {
		return nil, importRulesOutput{}, ruleShareError(err)
	}
	out := importRulesOutput{Bundle: res.Name}
	for _, r := range res.Rules {
		noteObject(ctx, r.ID)
		out.Imported = append(out.Imported, s.shownRule(r))
	}
	return nil, out, nil
}

// checkImportWriteBack 拒绝带脱敏占位的规则：模型可能照 list_rules 显示的规则拼出要导入的数组。
// 没指定 indexes 时检查整个包，带占位的规则即使本会因校验失败被跳过，也让模型知道它的值不完整。
func checkImportWriteBack(in importRulesInput) error {
	b, err := service.ParseRuleBundle(in.Text)
	if err != nil {
		return ruleShareError(err)
	}
	for i, r := range b.Rules {
		if in.Indexes != nil && !slices.Contains(in.Indexes, i) {
			continue
		}
		if err := checkWriteBack(fmt.Sprintf("rule %d", i), r.Conditions, r.Actions); err != nil {
			return err
		}
	}
	return nil
}

// ruleShareError 把 service 的错误代码换成模型能据以改正的说明。
func ruleShareError(err error) error {
	switch {
	case errors.Is(err, service.ErrRuleBundleInvalid):
		return errors.New("text is not a Sniffy rule share code, .sniffy-rules.json content or rules array")
	case errors.Is(err, service.ErrRuleShareCodeInvalid):
		return errors.New("the share code is damaged; ask the user to copy it again in full")
	case errors.Is(err, service.ErrRuleBundleTooNew):
		return errors.New("the rules were shared from a newer Sniffy; the user needs to update Sniffy to import them")
	case errors.Is(err, service.ErrRuleBundleTooLarge):
		return fmt.Errorf("the shared rules are larger than %d MiB or more than the import limit", service.MaxRuleBundleBytes>>20)
	case errors.Is(err, service.ErrRuleImportEmpty):
		return errors.New("no rule to import: every rule failed validation or is already present; run with dryRun to see why")
	}
	return err
}
