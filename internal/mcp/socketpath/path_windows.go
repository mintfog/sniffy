// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package socketpath

import (
	"os"
	"path/filepath"
)

// defaultDir 是 %TEMP%\sniffy。不能放在 AppData 下：MSIX 打包的客户端（如 Claude Desktop）拉起的
// 中继处在包的文件系统虚拟化里，AppData 下的路径被重定向，对那里的 AF_UNIX socket 的 connect
// 一律报 EINVAL；%TEMP% 不受影响。
func defaultDir() (string, error) {
	tmp := os.Getenv("TEMP")
	if tmp == "" {
		tmp = os.TempDir()
	}
	return filepath.Join(tmp, "sniffy"), nil
}
