// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/mintfog/sniffy/internal/service"
)

func TestRuleShareAPI(t *testing.T) {
	t.Parallel()
	s, mux := newTestServer(t)
	rule := s.svc.CreateRule(&service.InterceptRule{
		Name:       "带令牌",
		Enabled:    true,
		Conditions: []service.InterceptCondition{{Type: "url_host", Operator: "equals", Value: "a.test"}},
		Actions:    []service.InterceptAction{{Type: "modify_headers", Parameters: map[string]any{"name": "Authorization", "value": "Bearer abc"}}},
	})

	rec := do(t, mux, http.MethodPost, "/api/intercept/rule-share/scan", `{"ids":["`+rule.ID+`"]}`)
	var scan struct {
		Data service.RuleExportScan `json:"data"`
	}
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &scan) != nil || len(scan.Data.Secrets) != 1 {
		t.Fatalf("scan: %d %s", rec.Code, rec.Body)
	}

	rec = do(t, mux, http.MethodPost, "/api/intercept/rule-share/export", `{"ids":["`+rule.ID+`"],"name":"包"}`)
	var export struct {
		Data service.RuleExport `json:"data"`
	}
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &export) != nil || export.Data.Cleared != 1 {
		t.Fatalf("export: %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(export.Data.Bundle, "Bearer abc") {
		t.Error("导出内容里还有令牌")
	}

	text, _ := json.Marshal(export.Data.Code)
	rec = do(t, mux, http.MethodPost, "/api/intercept/rule-share/preview", `{"text":`+string(text)+`}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"level":"medium"`) {
		t.Fatalf("preview: %d %s", rec.Code, rec.Body)
	}
	rec = do(t, mux, http.MethodPost, "/api/intercept/rule-share/import", `{"text":`+string(text)+`,"indexes":[0]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("import: %d %s", rec.Code, rec.Body)
	}
	rules := s.svc.Rules()
	if len(rules) != 2 || rules[1].Enabled || rules[1].CreatedBy != "import:包" {
		t.Errorf("导入的规则 = %+v", rules[1])
	}

	for _, c := range []struct {
		body string
		want int
	}{
		{`{"text":"nope"}`, http.StatusBadRequest},
		{`not json`, http.StatusBadRequest},
	} {
		if rec := do(t, mux, http.MethodPost, "/api/intercept/rule-share/preview", c.body); rec.Code != c.want {
			t.Errorf("%s: %d, want %d", c.body, rec.Code, c.want)
		}
	}
	if rec := do(t, mux, http.MethodGet, "/api/intercept/rule-share/export", ""); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET export: %d", rec.Code)
	}
	if rec := do(t, mux, http.MethodPost, "/api/intercept/rule-share/other", "{}"); rec.Code != http.StatusNotFound {
		t.Errorf("未知动作: %d", rec.Code)
	}
}
