// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package clientconfig

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/mintfog/sniffy/internal/platform"
)

// maxCLIOutput 是命令行失败时错误里保留的输出长度。
const maxCLIOutput = 600

// cliFormat 是用客户端自己的命令行写入的配置。
type cliFormat struct {
	name string
	add  func(relay string) []string
	// overwrites 报告 add 能否原地覆盖同名的服务。不能时（claude），配置里已有指向别处的 sniffy 就不自动写入，
	// 由用户在终端里先删再加。
	overwrites bool
}

func runArgs(ctx context.Context, e Env, cli string, args []string) error {
	if out, err := e.Run(ctx, cli, args...); err != nil {
		return cliError(cli, args, out, err)
	}
	return nil
}

func cliError(cli string, args []string, out []byte, err error) error {
	msg := strings.TrimSpace(string(out))
	if len(msg) > maxCLIOutput {
		msg = msg[:maxCLIOutput] + "…"
	}
	if msg != "" {
		return fmt.Errorf("%s %s 失败: %v\n%s", filepath.Base(cli), strings.Join(args[:2], " "), err, msg)
	}
	return fmt.Errorf("%s %s 失败: %v", filepath.Base(cli), strings.Join(args[:2], " "), err)
}

// findCLI 先在 PATH 里找，再找各安装方式的默认位置：从 Finder、开始菜单启动的 Sniffy 拿到的 PATH
// 往往不含用户在 shell 里加的目录。
func findCLI(e Env, name string) string {
	if p, err := e.LookPath(name); err == nil && runnable(e.GOOS, p) {
		return p
	}
	file := name
	if e.GOOS == "windows" {
		file += ".exe"
	}
	for _, dir := range cliDirs(e) {
		p := filepath.Join(dir, file)
		if info, err := os.Stat(p); err == nil && info.Mode().IsRegular() {
			return p
		}
	}
	return ""
}

// runnable 在 Windows 上只认 exe：npm 装的 .cmd 要经 cmd.exe 解释，参数里的路径无法可靠转义。
func runnable(goos, path string) bool {
	return goos != "windows" || strings.EqualFold(filepath.Ext(path), ".exe")
}

func cliDirs(e Env) []string {
	dirs := []string{
		filepath.Join(e.Home, ".local", "bin"),
		filepath.Join(e.Home, ".claude", "local"),
	}
	if e.GOOS != "windows" {
		dirs = append(dirs, "/opt/homebrew/bin", "/usr/local/bin",
			filepath.Join(e.Home, ".npm-global", "bin"), filepath.Join(e.Home, ".bun", "bin"))
	}
	return dirs
}

// runCLI 运行命令行，PATH 前面补上它所在的目录与常见的安装目录：npm 装的命令行要靠 PATH 找到 node。
func runCLI(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	path := []string{filepath.Dir(name)}
	if runtime.GOOS != "windows" {
		path = append(path, "/opt/homebrew/bin", "/usr/local/bin")
	}
	cmd.Env = append(os.Environ(), "PATH="+strings.Join(append(path, os.Getenv("PATH")), string(os.PathListSeparator)))
	platform.HideConsole(cmd)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	return out.Bytes(), err
}
