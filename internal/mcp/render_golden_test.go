// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package mcp

import (
	"flag"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mintfog/sniffy/internal/flow"
)

var updateRenderGolden = flag.Bool("update-render-golden", false, "重新生成 testdata/render.golden.txt")

// fingerprintPattern 匹配脱敏占位里的指纹，指纹的密钥每个进程不同，比较前换成固定文本。
var fingerprintPattern = regexp.MustCompile(`#[0-9a-f]{6}\]`)

// TestRenderGolden 把 get_session 的全部字段与 read_body 各模式的标题、续读提示和 golden 比较；f1 的 JSON 正文按字段脱敏，hex 读它会被拒绝，二进制正文的 hex 用 f2。
func TestRenderGolden(t *testing.T) {
	svc := newTestService(t)
	at := time.Date(2026, 11, 27, 8, 30, 0, 0, time.UTC)
	f := addFlow(svc, "f1", "https://api.example.com/v1/orders?id=7&token=query-secret", func(f *flow.Flow) {
		f.Request.Method = "POST"
		f.Request.Path = "/v1/orders"
		f.Request.Proto = "HTTP/2.0"
		f.Request.ClientIP = "127.0.0.1"
		f.Request.RawHeaders = [][2]string{
			{"Content-Type", "application/json"},
			{"Authorization", "Bearer header-secret"},
			{"Accept", "application/json"},
			{"Accept", "text/plain"},
		}
		f.Request.Header = map[string][]string{"Content-Type": {"application/json"}, "Authorization": {"Bearer header-secret"}, "Accept": {"application/json", "text/plain"}}
		f.Request.Body = []byte(`{"user":"kia","password":"body-secret"}`)
		f.Response.Status = 402
		f.Response.Header = map[string][]string{"Content-Type": {"application/json; charset=utf-8"}, "Set-Cookie": {"sid=cookie-secret", "lang=en"}}
		f.Response.Body = []byte("{\n  \"code\": 4021,\n  \"message\": \"quota\",\n  \"items\": [1, 2, 3],\n  \"token\": \"body-token-secret\"\n}\n")
		f.Response.Trailer = map[string][]string{"Grpc-Status": {"0"}}
		f.Executions = []flow.Execution{{Kind: "rule", ID: "r1", Name: "tag orders", Phase: flow.PhaseRequest}}
		f.Error = flow.ErrTextResponseIncomplete + "unexpected EOF"
		f.Modified = true
		f.SetProcess(&flow.ProcessInfo{PID: 42, Name: "curl"})
		f.Timing = flow.Timing{RequestAt: at, ResponseAt: at.Add(20 * time.Millisecond), CompletedAt: at.Add(35 * time.Millisecond), DurationMs: 35, TTFBMs: 20}
	})
	addFlow(svc, "f2", "https://api.example.com/blob", withResponseBody("application/octet-stream", []byte("\x00\x01binary\xff\xfe tail bytes")))
	// 业务码由 service 按用户规则在记录时填入，测试直接写在存下的会话上。
	f.Biz = &flow.BizStatus{Code: "4021", Message: "quota", Failed: true}
	cs := connect(t, newServer(t, svc, Access{}), "")
	calls := []struct {
		tool string
		args map[string]any
	}{
		{"get_session", map[string]any{"id": "f1"}},
		{"read_body", map[string]any{"id": "f1", "side": "response"}},
		{"read_body", map[string]any{"id": "f1", "side": "response", "limit": 20}},
		{"read_body", map[string]any{"id": "f1", "side": "response", "mode": "json", "pointer": "/items"}},
		{"read_body", map[string]any{"id": "f1", "side": "response", "mode": "grep", "pattern": "code|items", "context": 1}},
		{"read_body", map[string]any{"id": "f1", "side": "response", "mode": "shape"}},
		{"read_body", map[string]any{"id": "f1", "side": "request", "mode": "hex", "limit": 16}},
		{"read_body", map[string]any{"id": "f2", "side": "response", "mode": "hex", "limit": 16}},
	}
	var b strings.Builder
	for _, c := range calls {
		text, res := call(t, cs, c.tool, c.args)
		b.WriteString("=== " + c.tool + " " + argsLine(c.args))
		if res.IsError {
			b.WriteString(" (error)")
		}
		b.WriteString("\n" + text + "\n")
	}
	got := fingerprintPattern.ReplaceAllString(b.String(), "#fp]")
	path := filepath.Join("testdata", "render.golden.txt")
	if *updateRenderGolden {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读 golden 失败（首次请用 -update-render-golden 生成）: %v", err)
	}
	if got != string(want) {
		t.Errorf("渲染与 golden 不一致，确认改动后用 -update-render-golden 更新:\n%s", got)
	}
}

// argsLine 按固定顺序写出参数，golden 里的标题行因此稳定。
func argsLine(args map[string]any) string {
	keys := slices.Sorted(maps.Keys(args))
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = fmt.Sprintf("%s=%v", k, args[k])
	}
	return strings.Join(parts, " ")
}
