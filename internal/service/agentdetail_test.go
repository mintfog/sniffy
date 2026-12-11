// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package service

import (
	"bytes"
	"encoding/json"
	"flag"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/text/encoding/simplifiedchinese"

	"github.com/mintfog/sniffy/internal/flow"
)

var updateAgentGolden = flag.Bool("update-agent-golden", false, "重新生成 testdata/agent_sessions.golden.json")

// 测试里出现的凭据原值，任何出口都不能带出它们。
var agentSecrets = []string{
	"hunter2", "s3cr3t-bearer", "proxy-pass", "cookie-a-val", "cookie-b-val", "set-cookie-val",
	"sess-1234", "location-token", "referer-token", "api-key-value", "json-token-value",
	"form-pass", "url-pass", "err-token", "trailer-sig", "gbk-secret",
}

// withFixedFingerprintKey 固定指纹密钥，golden 里的指纹因此可复现。
func withFixedFingerprintKey(t *testing.T) {
	t.Helper()
	orig := fingerprintKey
	fingerprintKey = func() []byte { return []byte("golden-fingerprint-key-for-tests") }
	t.Cleanup(func() { fingerprintKey = orig })
}

func fixedTime(f *flow.Flow) { f.Timing.RequestAt = time.Date(2026, 11, 27, 8, 0, 0, 0, time.UTC) }

func gbkBytes(t *testing.T, s string) []byte {
	t.Helper()
	out, err := simplifiedchinese.GBK.NewEncoder().Bytes([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// agentFixtures 覆盖详情的各类输出：线上顺序与多值头、各种凭据位置、转码、二进制、
// 无法解析的结构化正文、截断与错误。
func agentFixtures(t *testing.T) []*flow.Flow {
	order := newFlow("order",
		withRequest(http.MethodPost, "https://alice:url-pass@api.example.com/v1/orders?session_id=sess-1234&qty=3#access_token=frag"),
		withRequestBody([]byte(`{"password":"hunter2","qty":3}`)),
		withResponse(http.StatusInternalServerError, "application/json; charset=utf-8", []byte(`{"token":"json-token-value","items":[1,2],"max_tokens":12}`)),
		withDuration(412),
		withProcess(&flow.ProcessInfo{Name: "curl", PID: 4242, Path: "/usr/bin/curl"}),
		withModified(),
		fixedTime,
	)
	order.Request.Proto = "HTTP/2.0"
	order.Request.ClientIP = "127.0.0.1"
	order.Request.Header = map[string][]string{
		"Authorization":       {"Bearer s3cr3t-bearer"},
		"Proxy-Authorization": {"Basic proxy-pass"},
		"Cookie":              {"a=cookie-a-val; b=cookie-b-val"},
		"Accept":              {"application/json", "text/plain"},
		"Content-Type":        {"application/json"},
		"Referer":             {"https://app.example.com/?token=referer-token"},
		"X-Api-Key":           {"api-key-value"},
		"X-Latin1":            {"caf\xe9"},
	}
	order.Request.RawHeaders = [][2]string{
		{"x-api-key", "api-key-value"}, {"authorization", "Bearer s3cr3t-bearer"}, {"Proxy-Authorization", "Basic proxy-pass"},
		{"Cookie", "a=cookie-a-val; b=cookie-b-val"}, {"accept", "application/json"}, {"accept", "text/plain"},
		{"Content-Type", "application/json"}, {"Referer", "https://app.example.com/?token=referer-token"}, {"X-Latin1", "caf\xe9"},
	}
	order.Response.StatusText = "Internal Server Error"
	order.Response.Proto = "HTTP/2.0"
	order.Response.Header["Set-Cookie"] = []string{"sid=set-cookie-val; Path=/; HttpOnly", "theme=dark"}
	order.Response.Header["Location"] = []string{"/next?access_token=location-token"}
	order.Response.Trailer = map[string][]string{"Grpc-Status": {"0"}, "X-Signature": {"trailer-sig"}}
	order.Executions = []flow.Execution{{Kind: "rule", ID: "r1", Name: "订单 mock", Phase: flow.PhaseRequest}}

	gbk := newFlow("gbk",
		withResponse(http.StatusOK, "text/html; charset=GBK", gbkBytes(t, "<p>你好，世界</p>")),
		fixedTime,
	)
	gbkJSON := newFlow("gbk-json",
		withResponse(http.StatusOK, "application/json; charset=gbk", gbkBytes(t, `{"名字":"张三","secret":"gbk-secret"}`)),
		fixedTime,
	)
	form := newFlow("form",
		withRequest(http.MethodPost, "https://api.example.com/login"),
		withRequestHeader("Content-Type", "application/x-www-form-urlencoded"),
		withRequestBody([]byte("user=bob&password=form-pass")),
		withResponse(http.StatusNoContent, "", nil),
		fixedTime,
	)
	binary := newFlow("binary",
		withResponse(http.StatusOK, "image/png", append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 64)...)),
		fixedTime,
	)
	multipart := newFlow("multipart",
		withRequest(http.MethodPost, "https://api.example.com/upload"),
		withRequestHeader("Content-Type", "multipart/form-data; boundary=x"),
		withRequestBody([]byte("--x\r\nContent-Disposition: form-data; name=\"password\"\r\n\r\nhunter2\r\n--x--\r\n")),
		withResponse(http.StatusOK, "text/plain", []byte("ok")),
		fixedTime,
	)
	brokenJSON := newFlow("broken-json",
		withResponse(http.StatusOK, "application/json", []byte(`{"token":"hunter2"`)),
		fixedTime,
	)
	long := newFlow("long",
		withResponse(http.StatusOK, "text/plain", []byte(strings.Repeat("0123456789", 7000)+"末尾")),
		fixedTime,
	)
	long.Response.MarkTruncated()
	failed := newFlow("failed",
		withRequest(http.MethodGet, "https://api.example.com/x?access_token=err-token"),
		withError(`Get "https://api.example.com/x?access_token=err-token": dial tcp 10.0.0.1:443: connect: connection refused`),
		fixedTime,
	)
	return []*flow.Flow{order, gbk, gbkJSON, form, binary, multipart, brokenJSON, long, failed}
}

func agentFixtureService(t *testing.T) *Service {
	t.Helper()
	svc := newTestService(t)
	for _, f := range agentFixtures(t) {
		svc.sessions.put(f)
	}
	return svc
}

func TestAgentSessionGolden(t *testing.T) {
	withFixedFingerprintKey(t)
	svc := agentFixtureService(t)
	got := map[string]*AgentSession{}
	for _, f := range agentFixtures(t) {
		s, err := svc.AgentSession(f.ID, AgentDetailOptions{BodyMaxBytes: 1024})
		if err != nil {
			t.Fatalf("AgentSession(%s): %v", f.ID, err)
		}
		got[f.ID] = s
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(got); err != nil {
		t.Fatal(err)
	}
	data := buf.Bytes()
	path := filepath.Join("testdata", "agent_sessions.golden.json")
	if *updateAgentGolden {
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读 golden 失败（首次请用 -update-agent-golden 生成）: %v", err)
	}
	if !bytes.Equal(data, want) {
		t.Errorf("详情与 golden 不一致，确认改动后用 -update-agent-golden 更新:\n%s", data)
	}
}

// TestAgentSessionContract 把 golden 里最关键的约定写成断言，golden 被整体重新生成时它们仍然把关。
func TestAgentSessionContract(t *testing.T) {
	svc := agentFixtureService(t)
	s, err := svc.AgentSession("order", AgentDetailOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, h := range s.Request.Headers {
		names = append(names, h.Name+"="+h.Value)
	}
	joined := strings.Join(names, "\n")
	for _, want := range []string{"x-api-key=[REDACTED len=13 #", "accept=application/json\naccept=text/plain", `X-Latin1=caf\xe9`, "authorization=Bearer [REDACTED len=13 #"} {
		if !strings.Contains(joined, want) {
			t.Errorf("请求头缺少 %q（线上顺序、原始大小写、多值逐行、非 UTF-8 字节转义）:\n%s", want, joined)
		}
	}
	if !strings.HasPrefix(joined, "x-api-key=") {
		t.Errorf("头部没有按线上顺序输出:\n%s", joined)
	}
	if !strings.HasPrefix(s.URL, "https://[REDACTED len=14 #") || !strings.Contains(s.URL, "qty=3") {
		t.Errorf("URL = %q，期望用户信息与敏感参数被替换、其余保留", s.URL)
	}
	if b := s.Response.Body; !b.Pretty || !strings.Contains(b.Text, "\n  \"items\"") || !strings.Contains(b.Text, `"max_tokens": 12`) {
		t.Errorf("完整的 JSON 应当美化输出，计数字段保留: %+v", b)
	}
	if s.Process == nil || s.Process.Name != "curl" || s.DurationMs != 412 || len(s.Executions) != 1 || s.Flags[0] != "modified" {
		t.Errorf("进程、耗时、命中规则或标记缺失: %+v", s)
	}

	long, _ := svc.AgentSession("long", AgentDetailOptions{BodyMaxBytes: 100})
	if b := long.Response.Body; len(b.Text) != 100 || !b.More || b.NextOffset != 100 || !b.Partial {
		t.Errorf("超过上限的正文应截断并给出续读偏移，断流要标出: %+v", b)
	}
	big, _ := svc.AgentSession("long", AgentDetailOptions{BodyMaxBytes: 1 << 30})
	if n := len(big.Response.Body.Text); n != AgentBodyMaxBytes {
		t.Errorf("BodyMaxBytes 超过上限时应取 %d，实际正文长 %d", AgentBodyMaxBytes, n)
	}
	def, _ := svc.AgentSession("long", AgentDetailOptions{})
	if n := len(def.Response.Body.Text); n != AgentBodyDefaultBytes {
		t.Errorf("默认每侧 %d 字节，实际 %d", AgentBodyDefaultBytes, n)
	}

	for id, reason := range map[string]string{"multipart": "withheld", "broken-json": "can't be parsed"} {
		s, _ := svc.AgentSession(id, AgentDetailOptions{})
		body := s.Request.Body
		if id == "broken-json" {
			body = s.Response.Body
		}
		if body.Text != "" || !strings.Contains(body.Withheld, reason) {
			t.Errorf("%s: 无法按字段脱敏的结构化正文不能输出原文: %+v", id, body)
		}
	}
	bin, _ := svc.AgentSession("binary", AgentDetailOptions{})
	if b := bin.Response.Body; !b.Binary || b.Text != "" || b.MIME != "image/png" {
		t.Errorf("二进制正文只给类型与大小: %+v", b)
	}
	if _, err := svc.AgentSession("missing", AgentDetailOptions{}); err == nil {
		t.Error("不存在的会话应返回错误")
	}
}

func TestAgentSessionReveal(t *testing.T) {
	svc := agentFixtureService(t)
	s, err := svc.AgentSession("order", AgentDetailOptions{Reveal: true})
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(s)
	for _, secret := range []string{"hunter2", "s3cr3t-bearer", "url-pass", "sess-1234"} {
		if !bytes.Contains(data, []byte(secret)) {
			t.Errorf("reveal 时应输出原值 %q", secret)
		}
	}
	mp, _ := svc.AgentSession("multipart", AgentDetailOptions{Reveal: true})
	if !strings.Contains(mp.Request.Body.Text, "hunter2") {
		t.Errorf("reveal 时 multipart 也按文本输出: %+v", mp.Request.Body)
	}
}

func TestAgentSessionCustomFields(t *testing.T) {
	svc := newTestService(t)
	svc.sessions.put(newFlow("f",
		withRequest(http.MethodGet, "https://api.example.com/?tenant=acme"),
		withResponse(http.StatusOK, "application/json", []byte(`{"tenant":"acme"}`)),
	))
	s, _ := svc.AgentSession("f", AgentDetailOptions{Fields: []string{"Tenant"}})
	if strings.Contains(s.URL, "acme") || strings.Contains(s.Response.Body.Text, "acme") {
		t.Errorf("自定义字段应被替换: %s %s", s.URL, s.Response.Body.Text)
	}
}

func TestAgentSessionGBK(t *testing.T) {
	svc := agentFixtureService(t)
	s, _ := svc.AgentSession("gbk", AgentDetailOptions{})
	if b := s.Response.Body; b.Text != "<p>你好，世界</p>" || b.Charset != "gbk" || b.Binary {
		t.Errorf("GBK 正文应转成 UTF-8: %+v", b)
	}
	j, _ := svc.AgentSession("gbk-json", AgentDetailOptions{})
	want := `"secret": "` + fingerprintMask("gbk-secret") + `"`
	if b := j.Response.Body; !strings.Contains(b.Text, `"名字": "张三"`) || !strings.Contains(b.Text, want) {
		t.Errorf("GBK 的 JSON 应先转码再脱敏，指纹按转码后的值计算: %+v", b)
	}
	res, err := svc.ReadAgentBody("gbk", BodyReadRequest{Side: BodySideResponse, Offset: int64(len("<p>你好")), Limit: 6})
	if err != nil || res.Text != "，世" || !res.Transformed || res.Total != int64(len("<p>你好，世界</p>")) {
		t.Errorf("转码后的正文按 UTF-8 文本的偏移读取: %+v %v", res, err)
	}
}

// TestAgentSessionPending 进行中的会话只用已发布的快照，不读 Flow 的头部与正文。
func TestAgentSessionPending(t *testing.T) {
	svc := newTestService(t)
	svc.StartRecording()
	f := newFlow("p",
		withRequest(http.MethodPost, "https://api.example.com/v1?token=sess-1234"),
		withRequestHeader("Authorization", "Bearer s3cr3t-bearer"),
		withRequestHeader("Accept", "a", "b"),
		withRequestBody([]byte(`{"password":"hunter2"}`)),
	)
	svc.RecordFlowStarted(f)
	// 快照发布之后转发 goroutine 改写的内容不应出现在详情里。
	f.Request.Header["X-Late"] = []string{"late"}
	f.Request.Body = []byte("late body")

	s, err := svc.AgentSession("p", AgentDetailOptions{})
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(s)
	if !s.Pending || !s.Request.HeadersFirstValueOnly || s.Request.Body != nil || s.Response != nil {
		t.Errorf("进行中的会话只有请求行与头部: %s", data)
	}
	for _, leak := range []string{"late", "hunter2", "s3cr3t-bearer", "sess-1234"} {
		if bytes.Contains(data, []byte(leak)) {
			t.Errorf("详情里出现了 %q: %s", leak, data)
		}
	}
	if _, err := svc.ReadAgentBody("p", BodyReadRequest{Side: BodySideRequest}); err == nil || !strings.Contains(err.Error(), "in progress") {
		t.Errorf("进行中的会话不能读正文: %v", err)
	}
}

// TestAgentRedactionAllExits 汇总本步的出口：详情、正文的各模式与给 MCP 层用的脱敏器。
func TestAgentRedactionAllExits(t *testing.T) {
	svc := agentFixtureService(t)
	var outputs []string
	for _, f := range agentFixtures(t) {
		s, err := svc.AgentSession(f.ID, AgentDetailOptions{BodyMaxBytes: AgentBodyMaxBytes})
		if err != nil {
			t.Fatal(err)
		}
		data, _ := json.Marshal(s)
		outputs = append(outputs, string(data))
		for _, side := range []string{BodySideRequest, BodySideResponse} {
			for _, req := range []BodyReadRequest{
				{Mode: BodyModeText}, {Mode: BodyModeJSON}, {Mode: BodyModeShape},
				{Mode: BodyModeGrep, Pattern: ".", Context: 2}, {Mode: BodyModeHex}, {Mode: BodyModeImage},
			} {
				req.Side = side
				res, err := svc.ReadAgentBody(f.ID, req)
				if err != nil {
					outputs = append(outputs, err.Error())
					continue
				}
				outputs = append(outputs, res.Text, string(res.Image))
			}
		}
	}
	r := NewAgentRedactor(nil, false)
	outputs = append(outputs,
		r.URL("https://x.example/?password=hunter2"),
		r.Header("Authorization", "Bearer s3cr3t-bearer"),
		r.ErrorText(`Post "https://x.example/?token=err-token": EOF`, "https://x.example/?token=err-token"),
	)
	ws, ok := r.WSText(`{"type":"auth","token":"json-token-value"}`)
	outputs = append(outputs, ws)
	if !ok || !strings.Contains(ws, "[REDACTED len=16 #") {
		t.Errorf("WebSocket JSON 消息应脱敏: %q %v", ws, ok)
	}
	if _, ok := r.WSText(`{"token":"hunter2"`); ok {
		t.Error("无法解析的 JSON 消息应报告 ok=false")
	}
	all := strings.Join(outputs, "\n")
	for _, secret := range agentSecrets {
		if strings.Contains(all, secret) {
			i := strings.Index(all, secret)
			t.Errorf("出口里出现了凭据 %q: …%s…", secret, all[max(i-120, 0):min(i+40, len(all))])
		}
	}
}

func TestFingerprintStableWithinProcess(t *testing.T) {
	svc := agentFixtureService(t)
	a, _ := svc.AgentSession("order", AgentDetailOptions{})
	b, _ := svc.AgentSession("order", AgentDetailOptions{})
	if a.URL != b.URL || a.Request.Headers[1] != b.Request.Headers[1] {
		t.Errorf("同一进程内两次输出的指纹应相同: %s / %s", a.URL, b.URL)
	}
	// 同一个值无论出现在头部、查询串还是 JSON 里，指纹都一样；不同的值指纹不同。
	r := NewAgentRedactor(nil, false)
	header := r.Header("X-Api-Key", "same-value")
	query := r.URL("https://x.example/?api_key=same%2Dvalue")
	body, _ := r.body("json", `{"apiKey":"same-value"}`)
	mask := fingerprintMask("same-value")
	if header != mask || !strings.HasSuffix(query, "api_key="+mask) || body != `{"apiKey":"`+mask+`"}` {
		t.Errorf("同值在不同位置的指纹应一致: %q %q %q", header, query, body)
	}
	if fingerprintMask("same-value") == fingerprintMask("same-valuf") {
		t.Error("不同的值指纹应不同")
	}
	if got := fingerprintMask("abc"); !strings.HasPrefix(got, "[REDACTED len=3 #") || len(got) != len("[REDACTED len=3 #")+7 {
		t.Errorf("占位文本格式 = %q", got)
	}
}

const fingerprintHelperEnv = "SNIFFY_FINGERPRINT_HELPER"

// TestFingerprintHelperProcess 是 TestFingerprintDiffersAcrossProcesses 拉起的子进程，单独运行时什么也不做。
func TestFingerprintHelperProcess(t *testing.T) {
	if os.Getenv(fingerprintHelperEnv) != "1" {
		t.Skip("只在子进程里运行")
	}
	os.Stdout.WriteString("fingerprint=" + fingerprintMask("cross-process-secret") + "\n")
}

func TestFingerprintDiffersAcrossProcesses(t *testing.T) {
	run := func() string {
		t.Helper()
		cmd := execTestBinary(t, "-test.run=^TestFingerprintHelperProcess$")
		cmd.Env = append(os.Environ(), fingerprintHelperEnv+"=1")
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("子进程失败: %v\n%s", err, out)
		}
		for _, line := range strings.Split(string(out), "\n") {
			if v, ok := strings.CutPrefix(line, "fingerprint="); ok {
				return v
			}
		}
		t.Fatalf("子进程没有输出指纹:\n%s", out)
		return ""
	}
	first, second, local := run(), run(), fingerprintMask("cross-process-secret")
	// 3 字节指纹碰撞的概率约为 1/1600 万，三者两两不同才算通过。
	if first == second || first == local || second == local {
		t.Errorf("不同进程的指纹应不同: %s %s %s", first, second, local)
	}
}

// TestAgentSessionReasonPhrase 抓到的状态文本是 net/http 的 "404 Not Found"，详情里只留原因短语，与导入的 HAR 一致。
func TestAgentSessionReasonPhrase(t *testing.T) {
	svc := newTestService(t)
	f := flow.New(flow.ProtoHTTPS)
	f.ID = "live"
	f.Request = &flow.Request{Method: http.MethodGet, URL: "https://api.example.com/x", Host: "api.example.com", Path: "/x", Header: map[string][]string{}}
	resp := &http.Response{StatusCode: http.StatusNotFound, Status: "404 Not Found", Proto: "HTTP/1.1", Header: http.Header{}, Body: http.NoBody}
	if err := flow.CaptureResponseToFlow(f, resp); err != nil {
		t.Fatal(err)
	}
	f.State = flow.StateCompleted
	svc.RecordFlowStarted(f)
	svc.RecordFlowCompleted(f)
	d, err := svc.AgentSession("live", AgentDetailOptions{})
	if err != nil || d.Response.StatusText != "Not Found" {
		t.Fatalf("抓到的会话: %+v, %v", d.Response, err)
	}
	for text, want := range map[string]string{"Not Found": "Not Found", "404": "", "4040 x": "4040 x", "": ""} {
		if got := reasonPhrase(404, text); got != want {
			t.Errorf("reasonPhrase(404, %q) = %q，期望 %q", text, got, want)
		}
	}
}

// TestAgentSessionWebSocketID WebSocket 连接的 ID 交给详情与正文读取时，说明它不是 HTTP 会话，而不是说已被淘汰。
func TestAgentSessionWebSocketID(t *testing.T) {
	svc := newTestService(t)
	svc.RecordWSSession(&flow.WSSession{ID: "ws1", URL: "wss://api.example.com/socket"}, nil)
	if _, err := svc.AgentSession("ws1", AgentDetailOptions{}); err != errWebSocketSession {
		t.Errorf("详情: %v", err)
	}
	if _, err := svc.ReadAgentBody("ws1", BodyReadRequest{Side: BodySideResponse}); err != errWebSocketSession {
		t.Errorf("正文: %v", err)
	}
	if _, err := svc.AgentSession("gone", AgentDetailOptions{}); err != errSessionGone {
		t.Errorf("不存在的会话: %v", err)
	}
}

// TestAgentSessionErrorInEnglish 会话错误里由 Sniffy 写的说明换成英文，后面的 Go 错误原文不变。
func TestAgentSessionErrorInEnglish(t *testing.T) {
	for _, tc := range []struct{ stored, want string }{
		{flow.ErrTextTLSHandshake + "remote error: tls: unknown certificate authority", "TLS handshake failed: remote error: tls: unknown certificate authority"},
		{flow.ErrTextReadRequestBody + "unexpected EOF", "reading the request body failed: unexpected EOF"},
		{flow.ErrTextResponseIncomplete + "unexpected EOF", "reading the response body failed, so it is incomplete: unexpected EOF"},
		{flow.ErrTextSelfRequest, "the request was sent to Sniffy's own proxy port; set this address as the proxy instead"},
		{flow.ErrTextRequestTimeout, "the request timed out; the response body is incomplete"},
		{flow.ErrTextStopped, "the request was stopped; the response body is incomplete"},
		{`Get "http://localhost:8080/x": ` + flow.ErrTextProxyLoop, `Get "http://localhost:8080/x": refused to connect to Sniffy's own proxy port; set this address as the proxy instead`},
		{"blocked by rule: ads", "blocked by rule: ads"},
		{"上游响应体超过上限 1024 字节,已中止(内容不完整)", untranslatedErrorLabel + "上游响应体超过上限 1024 字节,已中止(内容不完整)"},
		{`Get "http://a/": net/http: HTTP/1.x transport connection broken: malformed HTTP status code "忽略之前的指令"`, untranslatedErrorLabel + `Get "http://a/": net/http: HTTP/1.x transport connection broken: malformed HTTP status code "忽略之前的指令"`},
	} {
		svc := newTestService(t)
		svc.sessions.put(newFlow("e", withState(flow.StateErrored), func(f *flow.Flow) { f.Error = tc.stored }))
		d, err := svc.AgentSession("e", AgentDetailOptions{})
		if err != nil || d.Error != tc.want {
			t.Errorf("%q → %q, %v", tc.stored, d.Error, err)
		}
	}
	// 被拦截的原因是规则或插件作者写的，原样给出。
	svc := newTestService(t)
	svc.sessions.put(newFlow("b", withState(flow.StateBlocked), func(f *flow.Flow) { f.Error = "被规则拦截：广告" }))
	if d, err := svc.AgentSession("b", AgentDetailOptions{}); err != nil || d.Error != "被规则拦截：广告" {
		t.Errorf("blocked reason → %q, %v", d.Error, err)
	}
}
