// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/mintfog/sniffy/internal/service"
)

// maxRuleShareRequest 给包文本留出 JSON 字符串转义的余量，文本本身的上限由 service 检查。
const maxRuleShareRequest = 2*service.MaxRuleBundleBytes + 64<<10

// handleRuleShare 处理 /api/intercept/rule-share/{preview,import,scan,export}，都只接受 POST。
func (s *Server) handleRuleShare(w http.ResponseWriter, r *http.Request) {
	action := strings.TrimPrefix(r.URL.Path, "/api/intercept/rule-share/")
	switch action {
	case "preview", "import", "scan", "export":
	default:
		fail(w, http.StatusNotFound, "unknown action")
		return
	}
	if !allowMethods(w, r, http.MethodPost) {
		return
	}
	var body struct {
		Text    string `json:"text"`
		Indexes []int  `json:"indexes"`
		service.RuleExportRequest
	}
	if !decodeLimitedJSON(w, r, maxRuleShareRequest, &body, "invalid json") {
		return
	}
	var (
		data any
		err  error
	)
	switch action {
	case "preview":
		data, err = s.svc.PreviewRuleImport(body.Text)
	case "import":
		data, err = s.svc.ImportRules(body.Text, body.Indexes)
	case "scan":
		data = s.svc.ScanRuleExport(body.IDs)
	case "export":
		data, err = s.svc.ExportRules(body.RuleExportRequest)
	}
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, service.ErrRuleBundleTooLarge) {
			status = http.StatusRequestEntityTooLarge
		}
		fail(w, status, err.Error())
		return
	}
	ok(w, data)
}
