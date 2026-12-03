// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

//go:build desktop

package desktop

import (
	_ "embed"
	"sync"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/mintfog/sniffy/internal/core"
	"github.com/mintfog/sniffy/internal/service"
)

//go:embed appicon.png
var appIcon []byte

func setupSystemTray(wapp *application.App, mainWin application.Window, labels menuLabels, svc *service.Service) {
	tray := wapp.SystemTray.New()
	if len(appIcon) > 0 {
		// macOS 模板图仅保留 alpha 通道，使用普通图标以保留彩色 logo。
		tray.SetIcon(appIcon)
	}
	tray.SetTooltip("Sniffy")

	// 语言与抓取范围方案任一变化都整份重建菜单；两者的事件在不同的 goroutine 上到达。
	var mu sync.Mutex
	rebuild := func(next *menuLabels) {
		mu.Lock()
		defer mu.Unlock()
		if next != nil {
			labels = *next
		}
		tray.SetMenu(buildTrayMenu(mainWin, labels, svc))
	}
	rebuild(nil)

	// macOS 设置左键回调后，右键仍由 Wails 默认弹出菜单。
	tray.OnClick(func() { showWindow(mainWin) })

	// 前端首次挂载和切换语言时广播，覆盖启动期的机器语言。
	wapp.Event.On("lang_changed", func(e *application.CustomEvent) {
		lang, ok := e.Data.(string)
		if !ok || lang == "" {
			return
		}
		next := labelsFor(normalizeLocale(lang))
		rebuild(&next)
	})
	wapp.Event.On(string(core.EventCaptureScope), func(*application.CustomEvent) { rebuild(nil) })
}

func buildTrayMenu(mainWin application.Window, labels menuLabels, svc *service.Service) *application.Menu {
	menu := application.NewMenu()
	menu.Add(labels.show).OnClick(func(*application.Context) { showWindow(mainWin) })
	menu.AddSeparator()
	addCaptureScopeMenu(menu.AddSubmenu(labels.captureScope), labels, svc)
	menu.AddSeparator()
	menu.Add(labels.quit).OnClick(func(*application.Context) {
		if a := application.Get(); a != nil {
			a.Quit()
		}
	})
	return menu
}

func showWindow(win application.Window) {
	if win == nil {
		return
	}
	restoreMinimisedWindow(win)
	win.Show()
	win.Focus()
}

// addCaptureScopeMenu 列出全部抓取范围方案供单选切换。切换结果经 capture_scope 事件回到 setupSystemTray 重建菜单。
func addCaptureScopeMenu(menu *application.Menu, labels menuLabels, svc *service.Service) {
	profiles := svc.CaptureProfiles()
	for _, p := range profiles.Profiles {
		name := p.Name
		if p.Builtin() {
			name = labels.allCaptureProfile
		}
		id := p.ID
		menu.AddRadio(name, id == profiles.Active).OnClick(func(*application.Context) {
			_, _ = svc.SetActiveCaptureProfile(id)
		})
	}
}
