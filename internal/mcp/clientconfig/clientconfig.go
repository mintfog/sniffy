// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

// Package clientconfig 检测本机各 MCP 客户端的配置里是否已有 Sniffy 的中继，并按用户要求写入。
//
// Cursor、Claude Desktop、VS Code 的配置是只在用户改设置时才写的 JSON 文件，直接合并写入。Claude Code
// 的 ~/.claude.json 还存着它运行中不断更新的状态，Codex 的配置是 TOML，直接改都可能与客户端互相覆盖，
// 改为调用它们自己的命令行 `claude mcp add`、`codex mcp add`。
package clientconfig

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// 客户端，与界面的 i18n 键一致。
const (
	ClaudeCode    = "claudeCode"
	Cursor        = "cursor"
	ClaudeDesktop = "claudeDesktop"
	VSCode        = "vscode"
	Codex         = "codex"
)

// 配置里 Sniffy 的状态。
const (
	// StateAbsent 表示没找到客户端：它的配置目录不存在。
	StateAbsent = "absent"
	// StateMissing 表示配置里还没有 sniffy。
	StateMissing = "missing"
	// StateCurrent 表示 sniffy 启动的就是当前的中继。
	StateCurrent = "current"
	// StateDiffers 表示有 sniffy，但启动的不是当前的中继。
	StateDiffers = "differs"
	// StateUnreadable 表示配置读不了或解析不了，例如 VS Code 的 mcp.json 里写了注释；这时不自动写入。
	StateUnreadable = "unreadable"
)

// 一键写入的方式。
const (
	// MethodFile 直接合并写入配置文件，保留其中的其他内容。
	MethodFile = "file"
	// MethodCLI 调用客户端自己的命令行。
	MethodCLI = "cli"
)

// ServerName 是写进客户端配置的 MCP 服务名。
const ServerName = "sniffy"

// Status 是一个客户端的配置状态。
type Status struct {
	ID string `json:"id"`
	// Path 是配置文件，用户目录写成 ~。
	Path   string `json:"path"`
	State  string `json:"state"`
	Method string `json:"method"`
	// CLI 是找到的客户端命令行，只在 cli 方式下有。
	CLI string `json:"cli,omitempty"`
	// Writable 报告现在能否一键写入：找到了客户端、配置能解析；cli 方式还要找到命令行，且命令行能覆盖已有的 sniffy
	// 或配置里还没有 sniffy。
	Writable bool   `json:"writable"`
	Error    string `json:"error,omitempty"`
}

// Env 是检测与写入用到的本机环境，测试里换成临时目录与假的命令行。
type Env struct {
	Home string
	// ConfigDir 是 os.UserConfigDir 的结果。
	ConfigDir string
	GOOS      string
	Getenv    func(string) string
	LookPath  func(string) (string, error)
	// Run 运行客户端的命令行，返回合并的输出。
	Run func(ctx context.Context, name string, args ...string) ([]byte, error)
}

// client 是一个客户端的配置位置与写入方式。
type client struct {
	id     string
	method string
	// locate 返回配置文件，以及存在即说明装了客户端的目录。
	locate func(Env) (config, marker string)
	// read 从配置内容里取 sniffy 启动的命令；found 为 false 表示没有 sniffy。
	read func(data []byte) (command string, found bool, err error)
	// json 是 file 方式的合并写入，cli 是 cli 方式的命令行名与参数。
	json *jsonFormat
	cli  *cliFormat
}

var clients = []client{
	{
		id: ClaudeCode, method: MethodCLI, locate: locateClaudeCode, read: readJSONCommand("mcpServers"),
		cli: &cliFormat{
			name: "claude",
			add:  func(relay string) []string { return []string{"mcp", "add", "-s", "user", ServerName, "--", relay} },
		},
	},
	{
		id: Cursor, method: MethodFile, locate: locateCursor, read: readJSONCommand("mcpServers"),
		json: &jsonFormat{key: "mcpServers", entry: func(relay string) any { return map[string]any{"command": relay} }},
	},
	{
		id: ClaudeDesktop, method: MethodFile, locate: locateClaudeDesktop, read: readJSONCommand("mcpServers"),
		json: &jsonFormat{key: "mcpServers", entry: func(relay string) any { return map[string]any{"command": relay} }},
	},
	{
		id: VSCode, method: MethodFile, locate: locateVSCode, read: readJSONCommand("servers"),
		json: &jsonFormat{key: "servers", entry: func(relay string) any { return map[string]any{"type": "stdio", "command": relay} }},
	},
	{
		id: Codex, method: MethodCLI, locate: locateCodex, read: readCodexCommand,
		cli: &cliFormat{
			name:       "codex",
			add:        func(relay string) []string { return []string{"mcp", "add", ServerName, "--", relay} },
			overwrites: true,
		},
	},
}

func locateClaudeCode(e Env) (string, string) {
	if dir := e.Getenv("CLAUDE_CONFIG_DIR"); dir != "" {
		return filepath.Join(dir, ".claude.json"), dir
	}
	return filepath.Join(e.Home, ".claude.json"), filepath.Join(e.Home, ".claude")
}

func locateCursor(e Env) (string, string) {
	dir := filepath.Join(e.Home, ".cursor")
	return filepath.Join(dir, "mcp.json"), dir
}

// locateClaudeDesktop 在 Windows 上优先用 MSIX 包内的配置：包内已有这份文件时，Claude Desktop 读的是它，
// 改 %AppData% 下的那份不会生效。
func locateClaudeDesktop(e Env) (string, string) {
	const name = "claude_desktop_config.json"
	if e.GOOS == "windows" {
		if dir := msixRoaming(e, "Claude_", "Claude"); dir != "" {
			if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
				return filepath.Join(dir, name), dir
			}
		}
	}
	dir := filepath.Join(e.ConfigDir, "Claude")
	return filepath.Join(dir, name), dir
}

// msixRoaming 返回 MSIX 包内重定向的 AppData\Roaming\<app> 目录，没装这个包时为空。
// 按前缀比对目录项而不用 Glob：路径里的 [ 之类会被 Glob 当成通配符。
func msixRoaming(e Env, packagePrefix, app string) string {
	local := e.Getenv("LOCALAPPDATA")
	if local == "" {
		return ""
	}
	packages := filepath.Join(local, "Packages")
	entries, _ := os.ReadDir(packages)
	for _, entry := range entries {
		if entry.IsDir() && strings.HasPrefix(entry.Name(), packagePrefix) {
			return filepath.Join(packages, entry.Name(), "LocalCache", "Roaming", app)
		}
	}
	return ""
}

func locateVSCode(e Env) (string, string) {
	dir := filepath.Join(e.ConfigDir, "Code")
	return filepath.Join(dir, "User", "mcp.json"), dir
}

func locateCodex(e Env) (string, string) {
	dir := e.Getenv("CODEX_HOME")
	if dir == "" {
		dir = filepath.Join(e.Home, ".codex")
	}
	return filepath.Join(dir, "config.toml"), dir
}

// DefaultEnv 返回当前用户的环境。
func DefaultEnv() (Env, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return Env{}, fmt.Errorf("取用户目录: %w", err)
	}
	configDir, err := os.UserConfigDir()
	if err != nil {
		return Env{}, fmt.Errorf("取配置目录: %w", err)
	}
	return Env{Home: home, ConfigDir: configDir, GOOS: runtime.GOOS, Getenv: os.Getenv, LookPath: exec.LookPath, Run: runCLI}, nil
}

// Detect 返回各客户端的配置状态，relay 是中继安装后的绝对路径。
func Detect(e Env, relay string) []Status {
	out := make([]Status, 0, len(clients))
	for _, c := range clients {
		out = append(out, c.detect(e, relay))
	}
	return out
}

func (c client) detect(e Env, relay string) Status {
	config, marker := c.locate(e)
	st := Status{ID: c.id, Path: displayPath(e, config), Method: c.method}
	if c.cli != nil {
		st.CLI = findCLI(e, c.cli.name)
	}
	data, err := os.ReadFile(config)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if _, err := os.Stat(marker); err != nil {
			st.State = StateAbsent
			return st
		}
		st.State = StateMissing
	case err != nil:
		st.State, st.Error = StateUnreadable, err.Error()
	default:
		command, found, err := c.read(data)
		switch {
		case err != nil:
			st.State, st.Error = StateUnreadable, err.Error()
		case !found:
			st.State = StateMissing
		case samePath(e.GOOS, command, relay):
			st.State = StateCurrent
		default:
			st.State = StateDiffers
		}
	}
	switch {
	case st.State == StateUnreadable:
	case c.cli == nil:
		st.Writable = true
	default:
		st.Writable = st.CLI != "" && (st.State == StateMissing || c.cli.overwrites)
	}
	return st
}

// Write 把中继写进客户端 id 的配置，返回写入后的状态。
func Write(ctx context.Context, e Env, id, relay string) (Status, error) {
	c, ok := findClient(id)
	if !ok {
		return Status{}, fmt.Errorf("未知的客户端 %q", id)
	}
	if _, err := os.Stat(relay); err != nil {
		return c.detect(e, relay), errors.New("中继还没安装，请先安装中继")
	}
	before := c.detect(e, relay)
	if !before.Writable {
		return before, notWritable(before)
	}
	var err error
	if c.json != nil {
		config, _ := c.locate(e)
		err = c.json.write(config, relay)
	} else {
		err = runArgs(ctx, e, before.CLI, c.cli.add(relay))
	}
	return c.detect(e, relay), err
}

func findClient(id string) (client, bool) {
	for _, c := range clients {
		if c.id == id {
			return c, true
		}
	}
	return client{}, false
}

func notWritable(st Status) error {
	switch {
	case st.State == StateAbsent:
		return fmt.Errorf("没有找到客户端的配置目录（%s 所在的目录）", st.Path)
	case st.State == StateUnreadable:
		return fmt.Errorf("读不了 %s，请手动添加：%s", st.Path, st.Error)
	case st.CLI == "":
		return errors.New("没有找到客户端的命令行，请复制命令到终端里运行")
	case st.State == StateCurrent:
		return errors.New("配置里已经是当前的中继")
	default:
		return errors.New("配置里已有指向别处的 sniffy，客户端的命令行不能直接覆盖，请复制命令到终端里运行")
	}
}

// displayPath 把用户目录写成 ~。
func displayPath(e Env, path string) string {
	rel, err := filepath.Rel(e.Home, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return path
	}
	return "~" + string(filepath.Separator) + rel
}

func samePath(goos, a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	a, b = filepath.Clean(a), filepath.Clean(b)
	if goos == "windows" || goos == "darwin" {
		return strings.EqualFold(a, b)
	}
	return a == b
}
