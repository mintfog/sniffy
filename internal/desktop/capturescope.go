// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

//go:build desktop

package desktop

import (
	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/mintfog/sniffy/internal/procinfo"
	"github.com/mintfog/sniffy/internal/service"
)

// ---- 抓取范围方案与应用名单 ----

func (b *Bridge) GetCaptureProfiles() service.CaptureProfiles { return b.app.Service.CaptureProfiles() }

// SaveCaptureProfile 新建（ID 为空）或修改方案，见 service.Service.SaveCaptureProfile。
func (b *Bridge) SaveCaptureProfile(p service.CaptureProfile) (service.CaptureProfile, error) {
	return b.app.Service.SaveCaptureProfile(p)
}

func (b *Bridge) DeleteCaptureProfile(id string) error { return b.app.Service.DeleteCaptureProfile(id) }

func (b *Bridge) SetActiveCaptureProfile(id string) (service.CaptureProfile, error) {
	return b.app.Service.SetActiveCaptureProfile(id)
}

// SetAppCaptured 见 service.Service.SetAppCaptured。
func (b *Bridge) SetAppCaptured(path, name string, capture bool) (service.AppCaptureChange, error) {
	return b.app.Service.SetAppCaptured(path, name, capture)
}

func (b *Bridge) GetNetworkApps() ([]procinfo.AppChoice, error) { return b.app.Service.NetworkApps() }
func (b *Bridge) GetInstalledApps() ([]procinfo.AppChoice, error) {
	return b.app.Service.InstalledApps()
}
func (b *Bridge) GetAppIcons(paths []string) []procinfo.AppIcon { return b.app.Service.AppIcons(paths) }
func (b *Bridge) GetAppsRunning(apps []string) ([]bool, error) {
	return b.app.Service.AppsRunning(apps)
}

// PickProgram 弹出系统的选择文件对话框，返回选中的程序路径，取消时为空。title 是对话框标题（已按界面语言）。
func (b *Bridge) PickProgram(title string) (string, error) {
	app := application.Get()
	if app == nil {
		return "", nil
	}
	dlg := app.Dialog.OpenFile()
	dlg.SetTitle(title)
	if w := app.Window.Current(); w != nil {
		dlg.AttachToWindow(w)
	}
	return dlg.PromptForSingleSelection()
}
