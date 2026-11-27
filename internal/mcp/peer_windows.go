// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package mcp

import (
	"fmt"
	"net"
	"unsafe"

	"golang.org/x/sys/windows"
)

// sioAFUnixGetPeerPID 即 afunix.h 的 SIO_AF_UNIX_GETPEERPID（_WSAIOR(IOC_VENDOR, 256)）。
const sioAFUnixGetPeerPID = 0x58000100

// checkPeer 返回连接对端的 PID。Windows 取不到对端的用户，只有当前用户能进 socket 所在的目录，
// 见 restrictSocketDir。
func checkPeer(c *net.UnixConn) (int, error) {
	raw, err := c.SyscallConn()
	if err != nil {
		return 0, err
	}
	var pid uint32
	var ioErr error
	if err := raw.Control(func(fd uintptr) {
		var n uint32
		ioErr = windows.WSAIoctl(windows.Handle(fd), sioAFUnixGetPeerPID, nil, 0,
			(*byte)(unsafe.Pointer(&pid)), uint32(unsafe.Sizeof(pid)), &n, nil, 0)
	}); err != nil {
		return 0, err
	}
	if ioErr != nil {
		return 0, fmt.Errorf("取对端的进程: %w", ioErr)
	}
	return int(pid), nil
}
