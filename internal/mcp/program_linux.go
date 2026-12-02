// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package mcp

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// processInfo 从 /proc 取进程的程序名与父进程。comm 最长 15 个字符，能读到可执行文件时取它的文件名。
func processInfo(pid int) (name string, ppid int, ok bool) {
	dir := "/proc/" + strconv.Itoa(pid)
	stat, err := os.ReadFile(dir + "/stat")
	if err != nil {
		return "", 0, false
	}
	// 格式是「pid (comm) state ppid …」，comm 里可能有空格与括号，以最后一个右括号为界。
	open, end := bytes.IndexByte(stat, '('), bytes.LastIndexByte(stat, ')')
	if open < 0 || end < open {
		return "", 0, false
	}
	fields := bytes.Fields(stat[end+1:])
	if len(fields) < 2 {
		return "", 0, false
	}
	ppid, err = strconv.Atoi(string(fields[1]))
	if err != nil {
		return "", 0, false
	}
	name = string(stat[open+1 : end])
	if exe, err := os.Readlink(dir + "/exe"); err == nil {
		// 运行中的中继被升级替换后，链接末尾带「 (deleted)」。
		name = filepath.Base(strings.TrimSuffix(exe, " (deleted)"))
	}
	return name, ppid, true
}
