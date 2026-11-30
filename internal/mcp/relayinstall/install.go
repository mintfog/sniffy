// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

// Package relayinstall 把桌面版随包的 MCP 中继复制到固定位置，并在升级后保持一致。
//
// 客户端配置写的是中继的绝对路径，随包的那份不能直接用：AppImage 的挂载点每次启动都变、升级后文件名也变，
// 免安装版与 macOS app 包可能被移动。固定位置放在用户目录而不是 AppData：MSIX 打包的客户端（如 Claude
// Desktop）对 AppData 下的路径做文件系统重定向。
package relayinstall

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

// 安装状态。
const (
	// StateMissing 表示还没安装。
	StateMissing = "missing"
	// StateCurrent 表示已安装的与随包的一致。
	StateCurrent = "current"
	// StateOutdated 表示已安装的与随包的不一致，下次启动时替换，也可以在 AI 助手页重新安装。
	StateOutdated = "outdated"
	// StateInstalled 表示已安装，但这个构建没有随包的中继可比较（开发构建）。
	StateInstalled = "installed"
)

// Status 是中继的安装状态。
type Status struct {
	// Bundled 报告这个构建是否随包带着中继，没有时不能安装。
	Bundled bool   `json:"bundled"`
	Path    string `json:"path,omitempty"`
	State   string `json:"state"`
	// WSLPath 是 WSL 里经 interop 运行 Windows 侧中继的路径，只在 Windows 上有。
	WSLPath string `json:"wslPath,omitempty"`
	Error   string `json:"error,omitempty"`
}

// fileName 是中继的文件名。
func fileName() string {
	if runtime.GOOS == "windows" {
		return "sniffy-mcp.exe"
	}
	return "sniffy-mcp"
}

// Target 返回中继的安装位置 ~/.sniffy/bin/sniffy-mcp（Windows 为 %USERPROFILE%\.sniffy\bin\sniffy-mcp.exe）。
func Target() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("取用户目录: %w", err)
	}
	return filepath.Join(home, ".sniffy", "bin", fileName()), nil
}

// Bundled 返回与 Sniffy 可执行文件同目录的中继：NSIS 安装目录与免安装 zip、macOS app 包的 Contents/MacOS、
// DEB 的 /usr/bin 与 AppImage 的 usr/bin。没有时返回空。
func Bundled() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	path := filepath.Join(filepath.Dir(exe), fileName())
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
		return ""
	}
	return path
}

// Inspect 比较随包的中继 bundled（空表示没有）与 target 处已安装的。
func Inspect(bundled, target string) Status {
	st := Status{Bundled: bundled != "", Path: target, WSLPath: WSLPath(target)}
	if _, err := os.Stat(target); err != nil {
		st.State = StateMissing
		if !errors.Is(err, fs.ErrNotExist) {
			st.Error = err.Error()
		}
		return st
	}
	if bundled == "" {
		st.State = StateInstalled
		return st
	}
	same, err := sameContent(bundled, target)
	switch {
	case err != nil:
		st.State, st.Error = StateOutdated, err.Error()
	case same:
		st.State = StateCurrent
	default:
		st.State = StateOutdated
	}
	return st
}

// Inspector 在两份中继的大小与修改时间都没变时沿用上次 Inspect 的结论：比对要把两份可执行文件各读一遍
// 算哈希，而界面在 MCP 状态每次变化时都来查询，AI 的每次修改都算一次变化。安装与替换都写出新文件，
// 修改时间随之改变。不可并发使用。
type Inspector struct {
	bundled, target string
	// files 是上次比对时 target 与 bundled 的文件信息，为空表示没有可沿用的结论。
	files []fs.FileInfo
	last  Status
}

// NewInspector 返回比较 bundled 与 target 的 Inspector，参数同 Inspect。
func NewInspector(bundled, target string) *Inspector {
	return &Inspector{bundled: bundled, target: target}
}

// Inspect 返回中继的安装状态，结论与包级的 Inspect 相同。
func (in *Inspector) Inspect() Status {
	files := in.stat()
	if files != nil && slices.EqualFunc(files, in.files, sameVersion) {
		return in.last
	}
	in.last = Inspect(in.bundled, in.target)
	in.files = files
	// 读文件出错可能只是一时的，下次重新比对。
	if in.last.Error != "" {
		in.files = nil
	}
	return in.last
}

// stat 返回 target 与 bundled 的文件信息。target 没安装时为空：这时 Inspect 不读文件，不必沿用。
func (in *Inspector) stat() []fs.FileInfo {
	t, err := os.Stat(in.target)
	if err != nil {
		return nil
	}
	if in.bundled == "" {
		return []fs.FileInfo{t}
	}
	b, err := os.Stat(in.bundled)
	if err != nil {
		return nil
	}
	return []fs.FileInfo{t, b}
}

func sameVersion(a, b fs.FileInfo) bool {
	return a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

// Sync 在已安装的中继与随包的不一致时替换它，没安装过的不装。返回是否替换了。
func Sync(bundled, target string) (bool, error) {
	if bundled == "" {
		return false, nil
	}
	if _, err := os.Stat(target); errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	same, err := sameContent(bundled, target)
	if err == nil && same {
		return false, nil
	}
	return true, Install(bundled, target)
}

// Install 把随包的中继原子地放到 target：先写同目录的临时文件，再改名替换。
func Install(bundled, target string) error {
	if bundled == "" {
		return errors.New("这个构建没有附带中继")
	}
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("创建中继目录: %w", err)
	}
	tmp, err := copyToTemp(bundled, dir)
	if err != nil {
		return err
	}
	if err := replace(tmp, target); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("安装中继: %w", err)
	}
	return nil
}

func copyToTemp(src, dir string) (string, error) {
	in, err := os.Open(src)
	if err != nil {
		return "", fmt.Errorf("读取随包的中继: %w", err)
	}
	defer in.Close()
	out, err := os.CreateTemp(dir, ".sniffy-mcp-*.tmp")
	if err != nil {
		return "", fmt.Errorf("创建临时文件: %w", err)
	}
	_, err = io.Copy(out, in)
	if err == nil {
		err = out.Chmod(0o755)
	}
	if err == nil {
		err = out.Sync()
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(out.Name())
		return "", fmt.Errorf("写入中继: %w", err)
	}
	return out.Name(), nil
}

// rename 供测试模拟 Windows 上运行中的 exe 不能被覆盖。
var rename = os.Rename

// oldSuffix 是被挪开的旧中继的后缀，Cleanup 按它清理。
const oldSuffix = ".old-"

// replace 把 src 改名为 dst。Windows 上运行中的 exe 不能被覆盖，但能改名：覆盖失败时先把旧文件挪开再放新文件，
// 挪开的旧文件还在运行，删不掉，留给下次启动时的 Cleanup。
func replace(src, dst string) error {
	err := rename(src, dst)
	if err == nil {
		return nil
	}
	if _, statErr := os.Lstat(dst); statErr != nil {
		return err
	}
	old := dst + oldSuffix + strconv.FormatInt(time.Now().UnixNano(), 36)
	if rerr := rename(dst, old); rerr != nil {
		return err
	}
	if rerr := rename(src, dst); rerr != nil {
		_ = rename(old, dst)
		return rerr
	}
	_ = os.Remove(old)
	return nil
}

// Cleanup 删掉上次替换时挪开的旧中继，仍在运行的删不掉，留到再下次。
// 按前缀比对目录项而不用 Glob：用户目录里的 [ 之类会被 Glob 当成通配符。
func Cleanup(target string) {
	dir, prefix := filepath.Dir(target), filepath.Base(target)+oldSuffix
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), prefix) {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

func sameContent(a, b string) (bool, error) {
	ia, err := os.Stat(a)
	if err != nil {
		return false, err
	}
	ib, err := os.Stat(b)
	if err != nil {
		return false, err
	}
	if ia.Size() != ib.Size() {
		return false, nil
	}
	ha, err := fileHash(a)
	if err != nil {
		return false, err
	}
	hb, err := fileHash(b)
	if err != nil {
		return false, err
	}
	return bytes.Equal(ha, hb), nil
}

func fileHash(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return nil, err
	}
	return h.Sum(nil), nil
}

// WSLPath 把 Windows 路径换成 WSL 里经 /mnt/<盘符> 访问的路径；WSL2 连不到 Windows 上的 AF_UNIX socket，
// WSL 里的客户端要经 interop 运行 Windows 侧的中继。不是盘符路径时返回空。
func WSLPath(path string) string {
	if len(path) < 3 || path[1] != ':' || (path[2] != '\\' && path[2] != '/') {
		return ""
	}
	drive := path[0] | 0x20
	if drive < 'a' || drive > 'z' {
		return ""
	}
	return "/mnt/" + string(drive) + strings.ReplaceAll(path[2:], `\`, "/")
}
