// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package platform

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAppImageOf(t *testing.T) {
	t.Parallel()
	image := filepath.Join(t.TempDir(), "Sniffy.AppImage")
	if err := os.WriteFile(image, []byte("appimage"), 0o700); err != nil {
		t.Fatal(err)
	}
	appDir := filepath.Join(t.TempDir(), ".mount_Sniffy")
	// 可执行文件路径是解析过的；临时目录可能经符号链接（macOS 的 /var）或 8.3 短名（Windows runner）给出。
	parent, err := filepath.EvalSymlinks(filepath.Dir(appDir))
	if err != nil {
		t.Fatal(err)
	}
	mount := filepath.Join(parent, filepath.Base(appDir))
	for _, tc := range []struct {
		name               string
		image, appDir, exe string
		want               bool
	}{
		{"在挂载点之下", image, appDir, filepath.Join(mount, "usr", "bin", "sniffy"), true},
		// 从别的 AppImage 程序（如终端）里启动时，这两个环境变量是继承来的。
		{"不在挂载点之下", image, appDir, "/usr/bin/sniffy", false},
		{"挂载点的同名前缀", image, appDir, mount + "x/usr/bin/sniffy", false},
		{"没有 APPIMAGE", "", appDir, filepath.Join(mount, "sniffy"), false},
		{"没有 APPDIR", image, "", filepath.Join(mount, "sniffy"), false},
		{"AppImage 文件不在", filepath.Join(t.TempDir(), "missing"), appDir, filepath.Join(mount, "sniffy"), false},
		{"AppImage 不是普通文件", t.TempDir(), appDir, filepath.Join(mount, "sniffy"), false},
	} {
		path, info := AppImageOf(tc.image, tc.appDir, tc.exe)
		if got := path != ""; got != tc.want || got != (info != nil) {
			t.Errorf("%s：AppImageOf = %q, %v，期望识别结果 %v", tc.name, path, info, tc.want)
		}
	}
}
