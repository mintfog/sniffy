// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

//go:build desktop

package desktop

import (
	"io"
	"os"

	"github.com/mintfog/sniffy/internal/service"
	"github.com/wailsapp/wails/v3/pkg/application"
)

func (b *Bridge) PreviewRuleImport(text string) (service.RuleImportPreview, error) {
	return b.app.Service.PreviewRuleImport(text)
}

func (b *Bridge) ImportRules(text string, indexes []int) (service.RuleImportResult, error) {
	return b.app.Service.ImportRules(text, indexes)
}

func (b *Bridge) ScanRuleExport(ids []string) service.RuleExportScan {
	return b.app.Service.ScanRuleExport(ids)
}

func (b *Bridge) ExportRules(req service.RuleExportRequest) (service.RuleExport, error) {
	return b.app.Service.ExportRules(req)
}

// ReadRuleImportFile 弹出选择文件对话框并返回文件内容，取消时为空。title 是对话框标题（已按界面语言）。
func (b *Bridge) ReadRuleImportFile(title string) (string, error) {
	app := application.Get()
	if app == nil {
		return "", nil
	}
	dlg := app.Dialog.OpenFile()
	dlg.SetTitle(title)
	dlg.AddFilter("Sniffy", "*.json")
	if w := app.Window.Current(); w != nil {
		dlg.AttachToWindow(w)
	}
	path, err := dlg.PromptForSingleSelection()
	if err != nil || path == "" {
		return "", err
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, service.MaxRuleBundleBytes+1))
	if err != nil {
		return "", err
	}
	if len(data) > service.MaxRuleBundleBytes {
		return "", service.ErrRuleBundleTooLarge
	}
	return string(data), nil
}
