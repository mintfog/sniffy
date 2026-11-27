// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

//go:build !windows

package platform

import (
	"fmt"
	"os"
	"syscall"
)

// RestrictToOwner 把 path 的权限收紧为只有属主可访问：目录 0700，文件 0600。
func RestrictToOwner(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	mode := os.FileMode(0o600)
	if info.IsDir() {
		mode = 0o700
	}
	if info.Mode().Perm() == mode {
		return nil
	}
	return os.Chmod(path, mode)
}

// RestrictToOwnerAndAdmins 同 RestrictToOwner：root 不受权限位限制，无须另行授权。
func RestrictToOwnerAndAdmins(path string) error {
	return RestrictToOwner(path)
}

// OwnedByCurrentUser 判断 path 本身（不跟随符号链接）的属主是不是当前用户。
func OwnedByCurrentUser(path string) (bool, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return false, err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return false, fmt.Errorf("can't read the owner of %s", path)
	}
	return int(st.Uid) == os.Getuid(), nil
}

// OwnerOnly 判断 path 本身（不跟随符号链接）是否只有属主能访问：组与其他用户没有任何权限。
func OwnerOnly(path string) (bool, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return false, err
	}
	return info.Mode().Perm()&0o077 == 0, nil
}
