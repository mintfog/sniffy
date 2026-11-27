// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package mcp

import (
	"golang.org/x/sys/unix"
)

// processInfo 经 sysctl 取进程的程序名（至多 16 个字符）与父进程。
func processInfo(pid int) (name string, ppid int, ok bool) {
	kp, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil || kp.Proc.P_pid != int32(pid) {
		return "", 0, false
	}
	return unix.ByteSliceToString(kp.Proc.P_comm[:]), int(kp.Eproc.Ppid), true
}
