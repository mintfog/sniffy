// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package socketpath

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// defaultDir 是 $TMPDIR/sniffy。$TMPDIR 是每用户目录；客户端以精简的环境拉起中继时可能没有，
// 按 _CS_DARWIN_USER_TEMP_DIR 取同一个目录，不退回共享的 /tmp。
func defaultDir() (string, error) {
	tmp := os.Getenv("TMPDIR")
	if tmp == "" {
		out, err := exec.Command("/usr/bin/getconf", "DARWIN_USER_TEMP_DIR").Output()
		if err != nil {
			return "", errors.New("can't locate the per-user temporary directory: TMPDIR is empty and getconf DARWIN_USER_TEMP_DIR failed")
		}
		tmp = strings.TrimSpace(string(out))
	}
	return filepath.Join(tmp, "sniffy"), nil
}
