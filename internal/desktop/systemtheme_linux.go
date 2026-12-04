// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

//go:build desktop && linux

package desktop

import (
	"context"
	"time"

	"github.com/godbus/dbus/v5"
)

// 门户服务可被 D-Bus 按需拉起，没有上限时首次启动可能卡在默认的 25 秒调用超时上。
const portalThemeTimeout = 500 * time.Millisecond

// systemPrefersDark 读 freedesktop 门户的 color-scheme（1 为偏好深色），与 Wails 在 Linux 上
// 判断深色模式的来源相同。没有门户或读取失败时按亮色处理。
func systemPrefersDark() bool {
	conn, err := dbus.SessionBus()
	if err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), portalThemeTimeout)
	defer cancel()
	var value dbus.Variant
	err = conn.Object("org.freedesktop.portal.Desktop", "/org/freedesktop/portal/desktop").
		CallWithContext(ctx, "org.freedesktop.portal.Settings.Read", 0, "org.freedesktop.appearance", "color-scheme").
		Store(&value)
	if err != nil {
		return false
	}
	// Read 把值再包一层 variant 返回。
	inner, ok := value.Value().(dbus.Variant)
	if !ok {
		return false
	}
	scheme, ok := inner.Value().(uint32)
	return ok && scheme == 1
}
