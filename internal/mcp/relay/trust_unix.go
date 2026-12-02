// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

//go:build !windows

package relay

import (
	"fmt"
	"os"
	"syscall"
)

// checkSocketDir 确认 socket 所在的目录属于当前用户、别人不能在其中建文件：没有 XDG_RUNTIME_DIR 时
// 目录在共享的 /tmp 下，别的用户可以抢先建好它、放一个自己的 socket。目录满足条件时，其中的 socket
// 只能是当前用户放的。
func checkSocketDir(dir string) error {
	info, err := os.Lstat(dir)
	if err != nil {
		return fmt.Errorf("can't check the socket directory: %w", err)
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.IsDir() {
		return fmt.Errorf("%s is not a directory; refusing to connect", dir)
	}
	if int(st.Uid) != os.Getuid() {
		return fmt.Errorf("the socket directory %s belongs to another user (uid %d); refusing to connect", dir, st.Uid)
	}
	if perm := info.Mode().Perm(); perm&0o022 != 0 {
		return fmt.Errorf("other users can write to the socket directory %s (mode %04o); refusing to connect", dir, perm)
	}
	return nil
}
