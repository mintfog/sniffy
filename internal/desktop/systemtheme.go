// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

//go:build desktop

package desktop

import "github.com/wailsapp/wails/v3/pkg/application"

// windowBackground 是网页首帧绘出前可见的窗口底色。主题偏好只存在前端，这里按系统深浅色取，
// 与默认的跟随系统一致。主窗口在 app.Run 前创建，那时 Env.IsDarkMode 恒为 false，
// 故由各平台的 systemPrefersDark 直接读系统设置。
func windowBackground() application.RGBA {
	if systemPrefersDark() {
		return application.NewRGB(17, 17, 23)
	}
	return application.NewRGB(255, 255, 255)
}
