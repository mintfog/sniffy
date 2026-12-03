// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

//go:build desktop

package desktop

import (
	"testing"

	"github.com/mintfog/sniffy/internal/service"
)

func TestBuildTrayMenuWithoutApplication(t *testing.T) {
	if got := buildTrayMenu(nil, labelsFor("en"), service.New(nil, nil, t.TempDir(), "")); got == nil {
		t.Fatal("托盘菜单不应为空")
	}
	showWindow(nil)
}

// 「抓取范围」子菜单单选列出全部方案，内置方案按界面语言显示，勾的是当前方案。
func TestTrayCaptureScopeMenu(t *testing.T) {
	svc := service.New(nil, nil, t.TempDir(), "")
	work, err := svc.SaveCaptureProfile(service.CaptureProfile{Name: "工作", Hosts: []string{"example.com"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetActiveCaptureProfile(work.ID); err != nil {
		t.Fatal(err)
	}
	menu := buildTrayMenu(nil, labelsFor("en"), svc)
	all, workItem := menu.FindByLabel("All"), menu.FindByLabel("工作")
	if all == nil || workItem == nil || all.Checked() || !workItem.Checked() {
		t.Fatalf("子菜单不对：全部 %v，工作 %v", all, workItem)
	}
}
