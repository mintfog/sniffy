// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package mcp

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mintfog/sniffy/internal/mcp/socketpath"
)

// buildCommand 把 pkg 编译到临时目录。没有 go 命令（如在别的系统上运行交叉编译的测试）时跳过。
func buildCommand(t *testing.T, pkg string) string {
	t.Helper()
	if testing.Short() {
		t.Skip("-short 跳过编译")
	}
	gobin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("没有 go 命令")
	}
	out := filepath.Join(t.TempDir(), filepath.Base(pkg))
	if runtime.GOOS == "windows" {
		out += ".exe"
	}
	if msg, err := exec.Command(gobin, "build", "-o", out, pkg).CombinedOutput(); err != nil {
		t.Fatalf("编译 %s: %v\n%s", pkg, err, msg)
	}
	return out
}

// TestRelayEndToEnd MCP 客户端把中继当作 stdio 服务端拉起，经 socket 与 Sniffy 的 MCP 服务通信。
// sniffy-mcp 与 headless 的 sniffy -mcp-relay 各跑两代协议。
func TestRelayEndToEnd(t *testing.T) {
	svc := newTestService(t)
	addFlow(svc, "s1", "https://api.example.com/users")
	path := filepath.Join(t.TempDir(), "sniffy", "mcp.sock")
	l, err := newServer(t, svc, Access{}).ListenSocket(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(l.Close)

	relays := map[string][]string{
		"sniffy-mcp":        {buildCommand(t, "github.com/mintfog/sniffy/cmd/sniffy-mcp")},
		"sniffy -mcp-relay": {buildCommand(t, "github.com/mintfog/sniffy/cmd/sniffy"), "-mcp-relay"},
	}
	for name, argv := range relays {
		for _, era := range eras {
			t.Run(name+"/"+era.name, func(t *testing.T) {
				cmd := exec.Command(argv[0], argv[1:]...)
				cmd.Env = append(os.Environ(), socketpath.EnvVar+"="+path)
				c := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "0"}, nil)
				cs, err := c.Connect(context.Background(), &sdk.CommandTransport{Command: cmd}, &sdk.ClientSessionOptions{ProtocolVersion: era.version})
				if err != nil {
					t.Fatal(err)
				}
				if got := cs.InitializeResult().ProtocolVersion; got != era.name {
					t.Errorf("协商出 %s", got)
				}
				if !strings.Contains(mustCall(t, cs, "search_sessions", nil), "api.example.com/users") {
					t.Error("search_sessions 没有列出会话")
				}
				if err := cs.Close(); err != nil {
					t.Errorf("关闭后中继应正常退出: %v", err)
				}
			})
		}
	}
}

// TestRelayWithoutSniffy Sniffy 没在运行时，中继在 stderr 写明原因并以非零码退出。
func TestRelayWithoutSniffy(t *testing.T) {
	bin := buildCommand(t, "github.com/mintfog/sniffy/cmd/sniffy-mcp")
	var stderr bytes.Buffer
	cmd := exec.Command(bin, "-wait", "200ms", "-socket", filepath.Join(t.TempDir(), "mcp.sock"))
	cmd.Stderr = &stderr
	var exit *exec.ExitError
	if err := cmd.Run(); !errors.As(err, &exit) || exit.ExitCode() != 1 {
		t.Fatalf("应以 1 退出: %v", err)
	}
	if !strings.Contains(stderr.String(), "Sniffy is not running") {
		t.Errorf("stderr: %s", stderr.String())
	}
}

// TestRelayAnswersBeforeStdinEOF：一次性调用（printf … | sniffy-mcp）把请求写完就关闭 stdin，
// 已发出的请求照样得到答复。
func TestRelayAnswersBeforeStdinEOF(t *testing.T) {
	svc := newTestService(t)
	addFlow(svc, "s1", "https://api.example.com/users")
	path := filepath.Join(t.TempDir(), "sniffy", "mcp.sock")
	l, err := newServer(t, svc, Access{}).ListenSocket(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(l.Close)

	frames := []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"printf","version":"0"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"search_sessions","arguments":{}}}`,
	}
	var stdout, stderr bytes.Buffer
	cmd := exec.Command(buildCommand(t, "github.com/mintfog/sniffy/cmd/sniffy-mcp"), "-socket", path)
	cmd.Stdin = strings.NewReader(strings.Join(frames, "\n") + "\n")
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("%v\n%s", err, stderr.String())
	}
	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], `"id":1`) || !strings.Contains(lines[1], `"id":2`) ||
		!strings.Contains(lines[1], "api.example.com/users") {
		t.Fatalf("stdout:\n%s", stdout.String())
	}
}
