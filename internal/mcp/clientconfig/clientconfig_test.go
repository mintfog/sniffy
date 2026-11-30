// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package clientconfig

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

type fakeEnv struct {
	Env
	vars map[string]string
	clis map[string]string
	runs [][]string
	// fail 让参数以其中任一开头的命令失败。
	fail [][]string
}

func newEnv(t *testing.T) *fakeEnv {
	t.Helper()
	home := t.TempDir()
	f := &fakeEnv{vars: map[string]string{}, clis: map[string]string{}}
	f.Env = Env{
		Home: home, ConfigDir: filepath.Join(home, "config"), GOOS: runtime.GOOS,
		Getenv: func(k string) string { return f.vars[k] },
		LookPath: func(name string) (string, error) {
			if p, ok := f.clis[name]; ok {
				return p, nil
			}
			return "", errors.New("not found")
		},
		Run: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			f.runs = append(f.runs, append([]string{filepath.Base(name)}, args...))
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if slices.ContainsFunc(f.fail, func(prefix []string) bool {
				return len(args) >= len(prefix) && slices.Equal(args[:len(prefix)], prefix)
			}) {
				return []byte("boom"), errors.New("exit status 1")
			}
			return nil, nil
		},
	}
	return f
}

// relay 建一个假的中继文件并返回路径。
func relay(t *testing.T, e *fakeEnv) string {
	t.Helper()
	p := filepath.Join(e.Home, ".sniffy", "bin", "sniffy-mcp")
	writeFile(t, p, "relay")
	return p
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func status(t *testing.T, e *fakeEnv, r, id string) Status {
	t.Helper()
	for _, st := range Detect(e.Env, r) {
		if st.ID == id {
			return st
		}
	}
	t.Fatalf("没有 %s", id)
	return Status{}
}

func TestDetectStates(t *testing.T) {
	e := newEnv(t)
	r := relay(t, e)
	got := Detect(e.Env, r)
	ids := make([]string, 0, len(got))
	for _, st := range got {
		ids = append(ids, st.ID)
		if st.State != StateAbsent || st.Writable {
			t.Errorf("%s 没装时应为 absent 且不可写入，得到 %+v", st.ID, st)
		}
	}
	if want := []string{ClaudeCode, Cursor, ClaudeDesktop, VSCode, Codex}; !slices.Equal(ids, want) {
		t.Fatalf("客户端顺序 %v", ids)
	}

	cursor := filepath.Join(e.Home, ".cursor", "mcp.json")
	if err := os.MkdirAll(filepath.Dir(cursor), 0o755); err != nil {
		t.Fatal(err)
	}
	if st := status(t, e, r, Cursor); st.State != StateMissing || !st.Writable || st.Path != filepath.Join("~", ".cursor", "mcp.json") {
		t.Errorf("装了没配置 %+v", st)
	}
	writeFile(t, cursor, `{"mcpServers":{"sniffy":{"command":"/old/sniffy-mcp"}}}`)
	if st := status(t, e, r, Cursor); st.State != StateDiffers || !st.Writable {
		t.Errorf("指向旧路径 %+v", st)
	}
	writeFile(t, cursor, `{"mcpServers":{"sniffy":{"command":`+quote(r)+`}}}`)
	if st := status(t, e, r, Cursor); st.State != StateCurrent {
		t.Errorf("指向当前中继 %+v", st)
	}

	vscode := filepath.Join(e.ConfigDir, "Code", "User", "mcp.json")
	writeFile(t, vscode, "{\n  // 注释\n  \"servers\": {}\n}")
	if st := status(t, e, r, VSCode); st.State != StateUnreadable || st.Writable || st.Error == "" {
		t.Errorf("带注释的 mcp.json %+v", st)
	}
}

func quote(s string) string {
	b, _ := marshal(s)
	return string(b)
}

// TestWriteJSONKeepsOtherContent：只改 sniffy 所在的片段，其余内容逐字节不变；新加的部分照文件原有的
// 缩进单位、所在行的缩进与换行符排版，写在一行里的对象照样写成一行。
func TestWriteJSONKeepsOtherContent(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want func(r string) string
	}{
		{
			name: "一行里的对象",
			in:   `{"zeta":1,"mcpServers":{"other":{"command":"x","env":{"TOKEN":"<t&k>"}},"sniffy":{"command":"/old"}},"alpha":[1,2]}`,
			want: func(r string) string {
				return `{"zeta":1,"mcpServers":{"other":{"command":"x","env":{"TOKEN":"<t&k>"}},"sniffy":{"command":` + r + `}},"alpha":[1,2]}`
			},
		},
		{
			name: "Tab 缩进与 CRLF，追加在其他服务之后",
			in:   "{\r\n\t\"mcpServers\": {\r\n\t\t\"other\": { \"command\": \"x\", \"args\": [\"-y\", \"pkg\"] }\r\n\t}\r\n}\r\n",
			want: func(r string) string {
				return "{\r\n\t\"mcpServers\": {\r\n\t\t\"other\": { \"command\": \"x\", \"args\": [\"-y\", \"pkg\"] },\r\n" +
					"\t\t\"sniffy\": {\r\n\t\t\t\"command\": " + r + "\r\n\t\t}\r\n\t}\r\n}\r\n"
			},
		},
		{
			name: "四空格缩进，替换原有的 sniffy",
			in: "{\n    \"mcpServers\": {\n        \"sniffy\": {\n            \"command\": \"/old\",\n            \"args\": []\n        },\n" +
				"        \"other\": {\"command\": \"x\"}\n    }\n}\n",
			want: func(r string) string {
				return "{\n    \"mcpServers\": {\n        \"sniffy\": {\n            \"command\": " + r + "\n        },\n" +
					"        \"other\": {\"command\": \"x\"}\n    }\n}\n"
			},
		},
		{
			name: "没有 mcpServers，文件末尾没有换行",
			in:   "{\n  \"theme\": \"dark\"\n}",
			want: func(r string) string {
				return "{\n  \"theme\": \"dark\",\n  \"mcpServers\": {\n    \"sniffy\": {\n      \"command\": " + r + "\n    }\n  }\n}"
			},
		},
		{
			name: "mcpServers 是空对象",
			in:   "{\n  \"mcpServers\": {},\n  \"x\": 1\n}\n",
			want: func(r string) string {
				return "{\n  \"mcpServers\": {\n    \"sniffy\": {\n      \"command\": " + r + "\n    }\n  },\n  \"x\": 1\n}\n"
			},
		},
		{
			name: "mcpServers 是 null",
			in:   "{\n  \"mcpServers\": null\n}\n",
			want: func(r string) string {
				return "{\n  \"mcpServers\": {\n    \"sniffy\": {\n      \"command\": " + r + "\n    }\n  }\n}\n"
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			r := relay(t, e)
			path := filepath.Join(e.Home, ".cursor", "mcp.json")
			writeFile(t, path, c.in)
			st, err := Write(context.Background(), e.Env, Cursor, r)
			if err != nil {
				t.Fatal(err)
			}
			if st.State != StateCurrent {
				t.Errorf("写入后 %+v", st)
			}
			if got, want := readFile(t, path), c.want(quote(r)); got != want {
				t.Errorf("写入后的内容\n%q\n期望\n%q", got, want)
			}
		})
	}
}

func TestWriteJSONCreatesFile(t *testing.T) {
	e := newEnv(t)
	r := relay(t, e)
	if err := os.MkdirAll(filepath.Join(e.ConfigDir, "Code"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Write(context.Background(), e.Env, VSCode, r); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(e.ConfigDir, "Code", "User", "mcp.json")
	want := "{\n  \"servers\": {\n    \"sniffy\": {\n      \"command\": " + quote(r) + ",\n      \"type\": \"stdio\"\n    }\n  }\n}\n"
	if got := readFile(t, path); got != want {
		t.Errorf("新建的 mcp.json\n%s", got)
	}
	if runtime.GOOS != "windows" {
		if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
			t.Errorf("新文件的权限 %v", info.Mode().Perm())
		}
	}
	entries, _ := os.ReadDir(filepath.Dir(path))
	if len(entries) != 1 {
		t.Errorf("目录里留下了临时文件 %v", entries)
	}
}

func TestWriteJSONKeepsBOMAndSymlink(t *testing.T) {
	e := newEnv(t)
	r := relay(t, e)
	real := filepath.Join(e.Home, "dotfiles", "mcp.json")
	writeFile(t, real, "\uFEFF{}")
	link := filepath.Join(e.Home, ".cursor", "mcp.json")
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("建不了符号链接: %v", err)
	}
	if _, err := Write(context.Background(), e.Env, Cursor, r); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("符号链接被换成了普通文件")
	}
	if got := readFile(t, real); !strings.HasPrefix(got, "\uFEFF{\n  \"mcpServers\"") {
		t.Errorf("链接指向的文件 %q", got)
	}
}

func TestWriteRefuses(t *testing.T) {
	e := newEnv(t)
	r := filepath.Join(e.Home, ".sniffy", "bin", "sniffy-mcp")
	path := filepath.Join(e.Home, ".cursor", "mcp.json")
	writeFile(t, path, "{}")
	if _, err := Write(context.Background(), e.Env, Cursor, r); err == nil {
		t.Error("中继没安装时应拒绝写入")
	}
	relay(t, e)
	writeFile(t, path, `{"mcpServers": [], }`)
	if _, err := Write(context.Background(), e.Env, Cursor, r); err == nil {
		t.Error("解析不了的配置应拒绝写入")
	}
	if got := readFile(t, path); got != `{"mcpServers": [], }` {
		t.Errorf("拒绝写入时改了文件 %q", got)
	}
	if _, err := Write(context.Background(), e.Env, ClaudeDesktop, r); err == nil {
		t.Error("没装的客户端应拒绝写入")
	}
	if _, err := Write(context.Background(), e.Env, "zed", r); err == nil {
		t.Error("未知的客户端应报错")
	}
}

func TestWriteViaCLI(t *testing.T) {
	e := newEnv(t)
	r := relay(t, e)
	writeFile(t, filepath.Join(e.Home, ".claude.json"), `{"mcpServers":{"sniffy":{"type":"stdio","command":"/old"}},"projects":{}}`)
	if st := status(t, e, r, ClaudeCode); st.State != StateDiffers || st.Writable {
		t.Fatalf("找不到命令行时不可写入 %+v", st)
	}
	if _, err := Write(context.Background(), e.Env, ClaudeCode, r); err == nil {
		t.Error("找不到命令行时应报错")
	}
	e.clis["claude"] = filepath.Join(e.Home, "bin", "claude")
	if runtime.GOOS == "windows" {
		e.clis["claude"] += ".exe"
	}
	// claude mcp add 不能覆盖同名的服务：已有指向别处的 sniffy 时由用户在终端里先删再加。
	if st := status(t, e, r, ClaudeCode); st.Writable {
		t.Errorf("已有指向别处的 sniffy 时不可写入 %+v", st)
	}
	if _, err := Write(context.Background(), e.Env, ClaudeCode, r); err == nil || len(e.runs) != 0 {
		t.Errorf("已有指向别处的 sniffy 时应报错且不运行命令: %v %v", err, e.runs)
	}
	writeFile(t, filepath.Join(e.Home, ".claude.json"), `{"mcpServers":{},"projects":{}}`)
	if _, err := Write(context.Background(), e.Env, ClaudeCode, r); err != nil {
		t.Fatal(err)
	}
	want := [][]string{{filepath.Base(e.clis["claude"]), "mcp", "add", "-s", "user", "sniffy", "--", r}}
	if !slices.EqualFunc(e.runs, want, slices.Equal) {
		t.Errorf("运行了 %v", e.runs)
	}

	e.runs = nil
	e.fail = [][]string{{"mcp", "add"}}
	codex := filepath.Join(e.Home, ".codex", "config.toml")
	writeFile(t, codex, "model = \"o3\"\n")
	e.clis["codex"] = e.clis["claude"]
	_, err := Write(context.Background(), e.Env, Codex, r)
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Errorf("命令行失败时应带上输出: %v", err)
	}
	if len(e.runs) != 1 || e.runs[0][2] != "add" {
		t.Errorf("没有 sniffy 时只运行 add: %v", e.runs)
	}

	e.runs, e.fail = nil, nil
	writeFile(t, codex, "[mcp_servers.sniffy]\ncommand = \"/old\"\n")
	if _, err := Write(context.Background(), e.Env, Codex, r); err != nil {
		t.Fatal(err)
	}
	if len(e.runs) != 1 || e.runs[0][2] != "add" {
		t.Errorf("codex 的 add 原地覆盖，改写时不先 remove: %v", e.runs)
	}
}

func TestFindCLIFallsBackToInstallDirs(t *testing.T) {
	e := newEnv(t)
	name := "claude"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	want := filepath.Join(e.Home, ".local", "bin", name)
	writeFile(t, want, "")
	if got := findCLI(e.Env, "claude"); got != want {
		t.Errorf("找到 %q", got)
	}
	e.GOOS = "windows"
	e.clis["codex"] = `C:\npm\codex.cmd`
	if got := findCLI(e.Env, "codex"); got != "" {
		t.Errorf("Windows 上不该用 .cmd: %q", got)
	}
}

func TestClaudeDesktopPrefersMSIXConfig(t *testing.T) {
	e := newEnv(t)
	e.GOOS = "windows"
	local := filepath.Join(e.Home, "Local")
	e.vars["LOCALAPPDATA"] = local
	roaming := filepath.Join(e.ConfigDir, "Claude", "claude_desktop_config.json")
	if got, _ := locateClaudeDesktop(e.Env); got != roaming {
		t.Errorf("没装 MSIX 包时 %q", got)
	}
	packaged := filepath.Join(local, "Packages", "Claude_pzs8sxrjxfjjc", "LocalCache", "Roaming", "Claude", "claude_desktop_config.json")
	if err := os.MkdirAll(filepath.Dir(packaged), 0o755); err != nil {
		t.Fatal(err)
	}
	if got, _ := locateClaudeDesktop(e.Env); got != roaming {
		t.Errorf("包内还没有配置时应写 AppData 下的: %q", got)
	}
	writeFile(t, packaged, "{}")
	if got, _ := locateClaudeDesktop(e.Env); got != packaged {
		t.Errorf("包内已有配置时 %q", got)
	}
}

func TestReadCodexCommand(t *testing.T) {
	cases := []struct {
		name, toml, command string
		found               bool
	}{
		{"没有", "[mcp_servers.other]\ncommand = \"x\"\n", "", false},
		{"基本字符串", "[mcp_servers.sniffy]\ncommand = \"/home/u/.sniffy/bin/sniffy-mcp\"\n", "/home/u/.sniffy/bin/sniffy-mcp", true},
		{"Windows 路径", "[mcp_servers.sniffy]\ncommand = \"C:\\\\Users\\\\u\\\\sniffy-mcp.exe\" # 注释\n", `C:\Users\u\sniffy-mcp.exe`, true},
		{"字面量与引号键", "[ mcp_servers . \"sniffy\" ]\r\ncommand = 'C:\\Users\\u\\sniffy-mcp.exe'\r\n", `C:\Users\u\sniffy-mcp.exe`, true},
		{"子表不算 command", "[mcp_servers.sniffy]\nargs = []\n[mcp_servers.sniffy.env]\ncommand = \"x\"\n", "", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			command, found, err := readCodexCommand([]byte(c.toml))
			if err != nil || command != c.command || found != c.found {
				t.Errorf("得到 %q %v %v", command, found, err)
			}
		})
	}
}
