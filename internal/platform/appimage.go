// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package platform

import (
	"os"
	"path/filepath"
)

// RunningAppImage 返回运行着本进程的 AppImage 文件及其信息，不在 AppImage 里运行时 path 为空。
func RunningAppImage() (path string, info os.FileInfo) {
	exe, err := os.Executable()
	if err != nil {
		return "", nil
	}
	return AppImageOf(os.Getenv("APPIMAGE"), os.Getenv("APPDIR"), exe)
}

// AppImageOf 按 AppImage 运行时给进程设下的 APPIMAGE（AppImage 文件）与 APPDIR（挂载点）判断可执行文件
// exe 是否运行在 AppImage 里，是时返回 AppImage 文件及其信息。exe 须在挂载点之下，否则这两个环境变量
// 是从别的 AppImage 程序继承来的。
func AppImageOf(image, appDir, exe string) (string, os.FileInfo) {
	if image == "" || appDir == "" {
		return "", nil
	}
	rel, err := filepath.Rel(resolveMountDir(appDir), exe)
	if err != nil || !filepath.IsLocal(rel) {
		return "", nil
	}
	info, err := os.Stat(image)
	if err != nil || !info.Mode().IsRegular() {
		return "", nil
	}
	return image, info
}

// resolveMountDir 解析挂载点 appDir 所在目录里的符号链接：挂载点在临时目录下，临时目录本身可能是
// 符号链接，而可执行文件路径（os.Executable、/proc/<pid>/exe）是解析过的。只解析上级目录，因为别的
// 用户（含 root）访问不了不带 allow_other 的 FUSE 挂载点本身。
func resolveMountDir(appDir string) string {
	parent, err := filepath.EvalSymlinks(filepath.Dir(appDir))
	if err != nil {
		return appDir
	}
	return filepath.Join(parent, filepath.Base(appDir))
}
