// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package tunhost

import (
	"bytes"
	"fmt"
	"os"
	"strconv"

	"github.com/mintfog/sniffy/internal/platform"
)

// launchedAppImage 是运行着本进程的 AppImage 文件，不在 AppImage 里运行时为 nil。在包初始化时记下：
// 越早记，越不会把启动之后才替换上来的文件当成运行着本进程的那个。
var launchedAppImage = currentAppImage()

func currentAppImage() *appImage {
	path, info := platform.RunningAppImage()
	if path == "" {
		return nil
	}
	return &appImage{path: path, file: info}
}

// checkPeerAppImage 确认进程 pid 运行在 AppImage 文件 self 里，依据是它启动时的 APPIMAGE、APPDIR 与
// 它的可执行文件路径。
//
// 对端的可执行文件在它自己的 FUSE 挂载里，访问不了，只能这样间接判断。环境变量由启动对端的一方决定，
// 这比比对可执行文件弱：同一用户的程序只要让 APPIMAGE 指向这个 AppImage 文件、从 APPDIR 之下运行就能
// 通过。
func checkPeerAppImage(pid int, self *appImage) error {
	proc := "/proc/" + strconv.Itoa(pid)
	environ, err := os.ReadFile(proc + "/environ")
	if err != nil {
		return fmt.Errorf("读取进程 %d 的环境变量: %w", pid, err)
	}
	var image, appDir string
	for _, kv := range bytes.Split(environ, []byte{0}) {
		if v, ok := bytes.CutPrefix(kv, []byte("APPIMAGE=")); ok {
			image = string(v)
		} else if v, ok := bytes.CutPrefix(kv, []byte("APPDIR=")); ok {
			appDir = string(v)
		}
	}
	exe, err := os.Readlink(proc + "/exe")
	if err != nil {
		return fmt.Errorf("读取进程 %d 的可执行文件路径: %w", pid, err)
	}
	path, info := platform.AppImageOf(image, appDir, exe)
	if path == "" {
		return fmt.Errorf("进程 %d 不是从 AppImage 运行的", pid)
	}
	if !os.SameFile(info, self.file) {
		return fmt.Errorf("进程 %d 运行的不是 %s", pid, self.path)
	}
	return nil
}
