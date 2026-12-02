// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

//go:build !windows && !darwin

package socketpath

import (
	"os"
	"path/filepath"
	"strconv"
)

// defaultDir 是 $XDG_RUNTIME_DIR/sniffy；没有该变量时是 /tmp/sniffy-<uid>，/tmp 是共享目录，
// Sniffy 监听前核对目录的属主与权限。
func defaultDir() (string, error) {
	if dir := os.Getenv("XDG_RUNTIME_DIR"); dir != "" {
		return filepath.Join(dir, "sniffy"), nil
	}
	return filepath.Join("/tmp", "sniffy-"+strconv.Itoa(os.Getuid())), nil
}
