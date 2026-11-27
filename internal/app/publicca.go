// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package app

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"sync"

	"github.com/mintfog/sniffy/internal/platform"
)

// publicCAFileName 是导出给 Agent 引用的根证书文件名，文件只含证书，不含私钥。
const publicCAFileName = "sniffy-ca.pem"

// PublicCAFile 把根证书导出到缓存区的 public 目录并返回路径。Agent 让命令信任 Sniffy 时引用这个文件，
// 接触不到存放私钥的证书目录。错误文本会交给 Agent，用英文。
func (a *App) PublicCAFile() (string, error) {
	cache, err := platform.CacheDir()
	if err == nil {
		// 取不到用户缓存目录时 CacheDir 回退到相对路径，Agent 的命令换了工作目录就找不到它。
		cache, err = filepath.Abs(cache)
	}
	if err != nil {
		return "", err
	}
	return exportPublicCA(filepath.Join(cache, "public"), a.Service.CertificatePEM())
}

// publicCAMu 串行化进程内的导出：Windows 上替换一个正被读取的文件会失败。
var publicCAMu sync.Mutex

// exportPublicCA 把 pem 写成 dir 下的 publicCAFileName，内容不变时不重写。先写临时文件再改名，
// 别的进程读不到写了一半的文件。
func exportPublicCA(dir string, pem []byte) (string, error) {
	publicCAMu.Lock()
	defer publicCAMu.Unlock()
	if len(pem) == 0 {
		return "", errors.New("the root certificate is not ready")
	}
	path := filepath.Join(dir, publicCAFileName)
	if cur, err := os.ReadFile(path); err == nil && bytes.Equal(cur, pem) {
		return path, nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(dir, publicCAFileName+".*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(pem)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(tmp.Name(), 0o644)
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		return "", err
	}
	return path, nil
}
