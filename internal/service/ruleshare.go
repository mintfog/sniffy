// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package service

import (
	"bytes"
	"cmp"
	"compress/flate"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"time"
	"unicode"
)

const (
	RuleBundleFormat  = "sniffy-rules"
	RuleBundleVersion = 1
	// RuleShareCodePrefix 里的 v1 是分享码的编码版本，与包 JSON 的 version 各自独立。
	RuleShareCodePrefix = "sniffy-rules:v1:"
	// RuleImportSourcePrefix 是导入的规则的来源前缀，createdBy 形如 import:接口联调 mock。
	RuleImportSourcePrefix = "import:"

	// MaxRuleBundleBytes 是包文本与解压后 JSON 的上限。
	MaxRuleBundleBytes = 4 << 20
	maxRuleBundleRules = 500
	maxRuleBundleName  = 100
	maxRuleTags        = 20
	maxRuleTagChars    = 50
)

// 规则分享的错误文本是稳定代码，界面据此本地化。
var (
	ErrRuleBundleInvalid    = errors.New("rule_bundle_invalid")
	ErrRuleBundleTooNew     = errors.New("rule_bundle_too_new")
	ErrRuleBundleTooLarge   = errors.New("rule_bundle_too_large")
	ErrRuleShareCodeInvalid = errors.New("rule_share_code_invalid")
	ErrRuleImportEmpty      = errors.New("rule_import_empty")
	ErrRuleImportRejected   = errors.New("rule_import_rejected")
	ErrRuleExportEmpty      = errors.New("rule_export_empty")
)

// RuleBundle 是 .sniffy-rules.json 文件与分享码的内容。
type RuleBundle struct {
	Format     string       `json:"format"`
	Version    int          `json:"version"`
	Name       string       `json:"name,omitempty"`
	ExportedAt string       `json:"exportedAt,omitempty"`
	Rules      []SharedRule `json:"rules"`
}

// SharedRule 是包里的一条规则，只带内容；标识、时间、来源、到期与启停由导入方决定。
type SharedRule struct {
	Name          string               `json:"name"`
	Description   string               `json:"description,omitempty"`
	Priority      int                  `json:"priority"`
	LogicOperator string               `json:"logicOperator,omitempty"`
	Conditions    []InterceptCondition `json:"conditions"`
	Actions       []InterceptAction    `json:"actions"`
	Tags          []string             `json:"tags,omitempty"`
}

func (r SharedRule) rule() *InterceptRule {
	return &InterceptRule{
		Name:          r.Name,
		Description:   r.Description,
		Priority:      r.Priority,
		LogicOperator: normalizeLogic(r.LogicOperator),
		Conditions:    r.Conditions,
		Actions:       r.Actions,
		Tags:          normalizeTags(r.Tags),
	}
}

func normalizeLogic(logic string) string {
	if strings.EqualFold(logic, "OR") {
		return "OR"
	}
	return "AND"
}

// normalizeTags 去掉首尾空白与空标签，不区分大小写去重，限制个数与长度。
func normalizeTags(tags []string) []string {
	var out []string
	for _, tag := range tags {
		tag = truncateRunes(strings.TrimSpace(tag), maxRuleTagChars)
		if tag == "" || slices.ContainsFunc(out, func(t string) bool { return strings.EqualFold(t, tag) }) {
			continue
		}
		if len(out) == maxRuleTags {
			break
		}
		out = append(out, tag)
	}
	return out
}

// bundleName 去掉控制字符与首尾空白并限制长度：包名会进入规则的来源与标签。
func bundleName(name string) string {
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, name)
	return truncateRunes(strings.TrimSpace(name), maxRuleBundleName)
}

// ParseRuleBundle 解析分享码、包 JSON，或 rules.json 式的规则数组（包名为空）。
func ParseRuleBundle(text string) (*RuleBundle, error) {
	if len(text) > MaxRuleBundleBytes {
		return nil, ErrRuleBundleTooLarge
	}
	text = strings.TrimSpace(strings.TrimPrefix(text, "\ufeff"))
	data := []byte(text)
	squeezed := ""
	if !strings.HasPrefix(text, "{") && !strings.HasPrefix(text, "[") {
		// 分享码经聊天软件转发时可能被折行，前缀也可能被折开。
		squeezed = strings.Join(strings.Fields(text), "")
	}
	switch {
	case strings.HasPrefix(squeezed, RuleShareCodePrefix):
		var err error
		if data, err = decodeShareCode(squeezed[len(RuleShareCodePrefix):]); err != nil {
			return nil, err
		}
	case strings.HasPrefix(squeezed, RuleBundleFormat+":"):
		return nil, ErrRuleBundleTooNew
	}
	data = bytes.TrimSpace(data)
	var b RuleBundle
	switch {
	case len(data) > 0 && data[0] == '[':
		if json.Unmarshal(data, &b.Rules) != nil {
			return nil, ErrRuleBundleInvalid
		}
		b.Format, b.Version = RuleBundleFormat, RuleBundleVersion
	case json.Unmarshal(data, &b) != nil || b.Format != RuleBundleFormat || b.Version < 1:
		return nil, ErrRuleBundleInvalid
	case b.Version > RuleBundleVersion:
		return nil, ErrRuleBundleTooNew
	}
	if len(b.Rules) > maxRuleBundleRules {
		return nil, ErrRuleBundleTooLarge
	}
	b.Name = bundleName(b.Name)
	return &b, nil
}

func decodeShareCode(payload string) ([]byte, error) {
	payload = strings.TrimRight(payload, "=")
	compressed, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return nil, ErrRuleShareCodeInvalid
	}
	inflated := flate.NewReader(bytes.NewReader(compressed))
	// 解压按上限截断读取，压缩比极高的分享码不会撑爆内存。
	data, err := io.ReadAll(io.LimitReader(inflated, MaxRuleBundleBytes+1))
	switch {
	case err != nil:
		return nil, ErrRuleShareCodeInvalid
	case len(data) > MaxRuleBundleBytes:
		return nil, ErrRuleBundleTooLarge
	}
	return data, nil
}

func encodeShareCode(data []byte) string {
	var buf bytes.Buffer
	w, _ := flate.NewWriter(&buf, flate.BestCompression)
	w.Write(data)
	w.Close()
	return RuleShareCodePrefix + base64.RawURLEncoding.EncodeToString(buf.Bytes())
}

// 影响等级，预览按等级从高到低排列。
const (
	RuleImpactHigh   = "high"
	RuleImpactMedium = "medium"
	RuleImpactLow    = "low"
)

var impactRank = map[string]int{RuleImpactHigh: 3, RuleImpactMedium: 2, RuleImpactLow: 1}

// RuleImpact 是规则一个动作的影响。
type RuleImpact struct {
	Action string `json:"action"`
	Level  string `json:"level"`
	// Target 是 redirect 与 modify_url 改写到的主机，看不出主机时为空。
	Target string `json:"target,omitempty"`
}

// RuleImportItem 是导入预览里的一条规则。
type RuleImportItem struct {
	// Index 是规则在包里的序号，导入时按它选择。
	Index int        `json:"index"`
	Rule  SharedRule `json:"rule"`
	// Error 是严格校验不通过的原因，不为空时这条规则不能导入。
	Error   string       `json:"error,omitempty"`
	Level   string       `json:"level,omitempty"`
	Impacts []RuleImpact `json:"impacts,omitempty"`
	// AnyHost 表示条件没有把主机收窄，规则可能命中所有网站。
	AnyHost bool `json:"anyHost,omitempty"`
	// Duplicate 表示本机已有名称、条件、动作都相同的规则。
	Duplicate bool `json:"duplicate,omitempty"`
}

// RuleImportPreview 是导入前的预览，Rules 按影响等级从高到低，校验不通过的排在最后。
type RuleImportPreview struct {
	Name       string           `json:"name"`
	ExportedAt string           `json:"exportedAt,omitempty"`
	Rules      []RuleImportItem `json:"rules"`
}

// PreviewRuleImport 解析并校验要导入的规则，列出每条的影响，不写入。
func (s *Service) PreviewRuleImport(text string) (RuleImportPreview, error) {
	b, err := ParseRuleBundle(text)
	if err != nil {
		return RuleImportPreview{}, err
	}
	return s.previewBundle(b), nil
}

func (s *Service) previewBundle(b *RuleBundle) RuleImportPreview {
	existing := make(map[string]bool)
	for _, r := range s.rules.list() {
		existing[ruleIdentity(r)] = true
	}
	items := make([]RuleImportItem, len(b.Rules))
	for i, shared := range b.Rules {
		item := RuleImportItem{Index: i, Rule: shared}
		r := shared.rule()
		if err := validateAgentRule(r); err != nil {
			item.Error = err.Error()
		} else {
			item.Impacts = ruleImpacts(r)
			item.Level = highestImpact(item.Impacts)
			item.AnyHost = matchesAnyHost(r)
			item.Duplicate = existing[ruleIdentity(r)]
		}
		items[i] = item
	}
	slices.SortStableFunc(items, func(a, b RuleImportItem) int {
		return cmp.Compare(impactRank[b.Level], impactRank[a.Level])
	})
	return RuleImportPreview{Name: b.Name, ExportedAt: b.ExportedAt, Rules: items}
}

// ruleIdentity 是判断重复用的键：名称、逻辑、条件与动作。经 copyRule 的 JSON 往返，
// 进程内建的 int 参数与读回的 float64 比得上。
func ruleIdentity(r *InterceptRule) string {
	c := copyRule(r)
	b, _ := json.Marshal([]any{c.Name, normalizeLogic(c.LogicOperator), c.Conditions, c.Actions})
	return string(b)
}

func ruleImpacts(r *InterceptRule) []RuleImpact {
	out := make([]RuleImpact, 0, len(r.Actions))
	for _, a := range r.Actions {
		impact := RuleImpact{Action: a.Type, Level: RuleImpactLow}
		switch a.Type {
		case "redirect":
			impact.Level, impact.Target = RuleImpactHigh, urlHost(paramString(a.Parameters["url"]))
		case "modify_url":
			impact.Level, impact.Target = RuleImpactHigh, urlHost(paramString(a.Parameters["replacement"]))
		case "auto_respond", "modify_response_body":
			impact.Level = RuleImpactHigh
		case "modify_response_headers", "modify_headers", "modify_body", "replace_body", "modify_method":
			impact.Level = RuleImpactMedium
		}
		out = append(out, impact)
	}
	return out
}

// urlHost 取替换值里的主机。只认带协议或 // 开头的写法，路径与带 $1 的片段看不出主机。
func urlHost(raw string) string {
	if !strings.Contains(raw, "//") {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Host
}

func highestImpact(impacts []RuleImpact) string {
	level := ""
	for _, impact := range impacts {
		if impactRank[impact.Level] > impactRank[level] {
			level = impact.Level
		}
	}
	return level
}

// matchesAnyHost 判断条件有没有把主机收窄：AND 时至少一个条件收窄，OR 时每个条件都收窄。
func matchesAnyHost(r *InterceptRule) bool {
	narrowed := 0
	for _, c := range r.Conditions {
		if narrowsHost(c) {
			narrowed++
		}
	}
	if normalizeLogic(r.LogicOperator) == "OR" {
		return narrowed < len(r.Conditions)
	}
	return narrowed == 0
}

func narrowsHost(c InterceptCondition) bool {
	if c.Negate {
		return false
	}
	switch c.Type {
	case "url_host":
		return slices.Contains([]string{"equals", "contains", "starts_with", "ends_with", "regex", "in_list"}, c.Operator)
	case "url":
		// URL 以 scheme://主机 开头才算收窄主机，contains "/api" 这类条件在所有网站上都可能命中。
		v := paramString(c.Value)
		return (c.Operator == "equals" || c.Operator == "starts_with") && urlHost(v) != ""
	}
	return false
}

// RuleImportResult 是导入写入的规则与包名。
type RuleImportResult struct {
	Name  string           `json:"name"`
	Rules []*InterceptRule `json:"rules"`
}

// ImportRules 以停用状态写入包里序号为 indexes 的规则，排在现有规则之后，来源记为 import:<包名>，
// 并打上包名标签。indexes 为 nil 时导入所有通过校验且不重复的规则。
func (s *Service) ImportRules(text string, indexes []int) (RuleImportResult, error) {
	b, err := ParseRuleBundle(text)
	if err != nil {
		return RuleImportResult{}, err
	}
	preview := s.previewBundle(b)
	byIndex := make(map[int]RuleImportItem, len(preview.Rules))
	for _, item := range preview.Rules {
		byIndex[item.Index] = item
	}
	if indexes == nil {
		for i := range b.Rules {
			if item := byIndex[i]; item.Error == "" && !item.Duplicate {
				indexes = append(indexes, i)
			}
		}
	}
	indexes = slices.Compact(slices.Sorted(slices.Values(indexes)))
	if len(indexes) == 0 {
		return RuleImportResult{}, ErrRuleImportEmpty
	}
	selected := make([]*InterceptRule, 0, len(indexes))
	for _, i := range indexes {
		item, ok := byIndex[i]
		if !ok {
			return RuleImportResult{}, fmt.Errorf("%w: no rule %d", ErrRuleImportRejected, i)
		}
		if item.Error != "" {
			return RuleImportResult{}, fmt.Errorf("%w: rule %d: %s", ErrRuleImportRejected, i, item.Error)
		}
		r := b.Rules[i].rule()
		r.Enabled = false
		r.CreatedBy = RuleImportSourcePrefix + b.Name
		// 包名排在最前：标签已满时截掉的是规则自带的，按包名筛选与整组操作不会漏掉它。
		if b.Name != "" {
			r.Tags = normalizeTags(append([]string{b.Name}, r.Tags...))
		}
		selected = append(selected, r)
	}
	// 包里的优先级只决定相对顺序，写入时重新编号排在现有规则之后。
	slices.SortStableFunc(selected, func(a, b *InterceptRule) int { return cmp.Compare(a.Priority, b.Priority) })
	return RuleImportResult{Name: b.Name, Rules: s.rules.appendAll(selected)}, nil
}

// RuleExportCheck 是一条要导出的规则在导入方严格校验下的结果。
type RuleExportCheck struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Error string `json:"error,omitempty"`
}

// RuleSecret 是要导出的规则里一处含凭据的值，不带原值。
type RuleSecret struct {
	// ID 在一次导出里唯一，导出时用它指定要保留的位置。
	ID     string `json:"id"`
	RuleID string `json:"ruleId"`
	// Section 是 conditions 或 actions，Index 是在其中的序号，Type 是条件或动作的类型。
	Section string `json:"section"`
	Index   int    `json:"index"`
	Type    string `json:"type"`
	// Kind 是 header、url、query 或 body；Header 是头值所属的头名。
	Kind   string `json:"kind"`
	Header string `json:"header,omitempty"`
	// Fields 是判为敏感的查询参数或正文字段名，头值与 URL 内嵌的账号密码不列。
	Fields []string `json:"fields,omitempty"`
	// BreaksImport 表示清空这处后，导入方的严格校验会拒绝这条规则。
	BreaksImport bool `json:"breaksImport,omitempty"`
}

// RuleExportScan 是导出前的检查结果。
type RuleExportScan struct {
	Rules   []RuleExportCheck `json:"rules"`
	Secrets []RuleSecret      `json:"secrets"`
}

// ScanRuleExport 检查要导出的规则：导入方会不会拒绝，哪些位置含凭据。
func (s *Service) ScanRuleExport(ids []string) RuleExportScan {
	scan := RuleExportScan{Rules: []RuleExportCheck{}, Secrets: []RuleSecret{}}
	for _, r := range s.exportedRules(ids) {
		check := RuleExportCheck{ID: r.ID, Name: r.Name}
		err := validateAgentRule(sharedRule(r).rule())
		if err != nil {
			check.Error = err.Error()
		}
		scan.Rules = append(scan.Rules, check)
		scan.Secrets = append(scan.Secrets, ruleSecrets(r, err == nil)...)
	}
	return scan
}

// exportedRules 返回 ids 里存在的规则，按优先级排列。
func (s *Service) exportedRules(ids []string) []*InterceptRule {
	want := make(map[string]bool, len(ids))
	for _, id := range ids {
		want[id] = true
	}
	var out []*InterceptRule
	for _, r := range s.rules.list() {
		if want[r.ID] {
			out = append(out, r)
		}
	}
	slices.SortStableFunc(out, func(a, b *InterceptRule) int { return cmp.Compare(a.Priority, b.Priority) })
	return out
}

func sharedRule(r *InterceptRule) SharedRule {
	c := copyRule(r)
	return SharedRule{
		Name:          c.Name,
		Description:   c.Description,
		Priority:      c.Priority,
		LogicOperator: normalizeLogic(c.LogicOperator),
		Conditions:    c.Conditions,
		Actions:       c.Actions,
		Tags:          normalizeTags(c.Tags),
	}
}

// ruleSecrets 列出规则里含凭据的位置。valid 表示规则本身通过严格校验，此时才判断清空某处会不会让导入方拒绝它。
func ruleSecrets(r *InterceptRule, valid bool) []RuleSecret {
	var out []RuleSecret
	c := copyRule(r)
	eachRuleValue(&c, func(v ruleValue) {
		cleared, fields := clearRuleValue(v)
		if reflect.DeepEqual(cleared, v.get()) {
			return
		}
		secret := RuleSecret{
			ID:      secretID(r.ID, v.path),
			RuleID:  r.ID,
			Section: v.section,
			Index:   v.index,
			Kind:    ruleValueKindName[v.kind],
			Header:  v.header,
			Fields:  fields,
		}
		if v.section == "conditions" {
			secret.Type = c.Conditions[v.index].Type
		} else {
			secret.Type = c.Actions[v.index].Type
		}
		if valid {
			only, _ := clearedRule(r, func(path string) bool { return path == v.path })
			secret.BreaksImport = validateAgentRule(only.rule()) != nil
		}
		out = append(out, secret)
	})
	return out
}

// secretID 拼出 RuleSecret.ID。
func secretID(ruleID, path string) string {
	return ruleID + "|" + path
}

var ruleValueKindName = map[ruleValueKind]string{
	ruleHeaderValue: "header",
	ruleURLPart:     "url",
	ruleQuery:       "query",
	ruleURL:         "url",
	ruleBody:        "body",
}

// clearedRule 返回规则的分享副本与清空的处数，clear 选中的位置里的凭据被清空。
func clearedRule(r *InterceptRule, clear func(path string) bool) (SharedRule, int) {
	shared := sharedRule(r)
	// c 与 shared 共用条件与动作，经 c 改写的值就是 shared 里的值。
	c := InterceptRule{Conditions: shared.Conditions, Actions: shared.Actions}
	n := 0
	eachRuleValue(&c, func(v ruleValue) {
		if !clear(v.path) {
			return
		}
		if cleared, _ := clearRuleValue(v); !reflect.DeepEqual(cleared, v.get()) {
			v.set(cleared)
			n++
		}
	})
	return shared, n
}

// clearRuleValue 返回清空凭据后的值与判为敏感的字段名。规则同 HAR 导出的脱敏，替换值是空串。
func clearRuleValue(v ruleValue) (any, []string) {
	var fields []string
	z := newSanitizer(SanitizeOptions{Redact: true})
	z.clear = true
	if v.kind != ruleHeaderValue {
		z.seen = func(name string) {
			if !slices.Contains(fields, name) {
				fields = append(fields, name)
			}
		}
	}
	f := (&AgentRedactor{z: z}).valueFunc(v)
	if v.kind == ruleBody {
		f = func(s string) string { return clearBody(s, z) }
	}
	return mapStrings(v.get(), f), fields
}

// clearBody 清空正文里的凭据：JSON 与表单按字段清空值，其余文本出现「敏感字段名=值」时整段清空。
func clearBody(text string, z *sanitizer) string {
	trimmed := strings.TrimSpace(text)
	if kind := guessBodyKind(trimmed); kind != "" {
		if out, ok := z.redactText(kind, trimmed); ok {
			if z.stats.Redacted == 0 {
				return text
			}
			return out
		}
	}
	if namesSensitiveField(trimmed, z) {
		return ""
	}
	return text
}

// RuleExportRequest 是导出的参数。
type RuleExportRequest struct {
	IDs  []string `json:"ids"`
	Name string   `json:"name"`
	// Keep 是要原样保留的 RuleSecret.ID，其余扫到的位置一律清空。
	Keep []string `json:"keep,omitempty"`
}

// RuleExport 是导出的包，Bundle 是文件内容，Code 是分享码。
type RuleExport struct {
	Bundle  string `json:"bundle"`
	Code    string `json:"code"`
	Rules   int    `json:"rules"`
	Cleared int    `json:"cleared"`
}

// ExportRules 把规则打成包，扫到的凭据除 Keep 指定的以外一律清空。
func (s *Service) ExportRules(req RuleExportRequest) (RuleExport, error) {
	rules := s.exportedRules(req.IDs)
	if len(rules) == 0 {
		return RuleExport{}, ErrRuleExportEmpty
	}
	keep := make(map[string]bool, len(req.Keep))
	for _, id := range req.Keep {
		keep[id] = true
	}
	b := RuleBundle{
		Format:     RuleBundleFormat,
		Version:    RuleBundleVersion,
		Name:       bundleName(req.Name),
		ExportedAt: time.Now().UTC().Format(time.RFC3339),
		Rules:      make([]SharedRule, 0, len(rules)),
	}
	cleared := 0
	for _, r := range rules {
		shared, n := clearedRule(r, func(path string) bool { return !keep[secretID(r.ID, path)] })
		b.Rules = append(b.Rules, shared)
		cleared += n
	}
	pretty, err := json.MarshalIndent(b, "", "  ")
	if err != nil {
		return RuleExport{}, err
	}
	compact, _ := json.Marshal(b)
	return RuleExport{Bundle: string(pretty) + "\n", Code: encodeShareCode(compact), Rules: len(b.Rules), Cleared: cleared}, nil
}
