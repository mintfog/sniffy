// Copyright 2025 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package websocket

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/mintfog/sniffy/capture/types"
	"github.com/mintfog/sniffy/internal/flow"
)

// Mock实现

// mockConnection 模拟连接
type mockConnection struct {
	conn   net.Conn
	reader *bufio.Reader
	writer *bufio.Writer
	server types.Server
}

func newMockConnection(conn net.Conn, server types.Server) *mockConnection {
	return &mockConnection{
		conn:   conn,
		reader: bufio.NewReader(conn),
		writer: bufio.NewWriter(conn),
		server: server,
	}
}

func (m *mockConnection) GetConn() net.Conn        { return m.conn }
func (m *mockConnection) SetConn(conn net.Conn)    { m.conn = conn }
func (m *mockConnection) GetReader() *bufio.Reader { return m.reader }
func (m *mockConnection) GetWriter() *bufio.Writer { return m.writer }
func (m *mockConnection) GetServer() types.Server  { return m.server }
func (m *mockConnection) Close() error             { return nil }

// mockServer 模拟服务器
type mockServer struct {
	logs []string
}

func newMockServer() *mockServer {
	return &mockServer{logs: make([]string, 0)}
}

func (m *mockServer) GetConfig() types.Config { return nil }
func (m *mockServer) LogInfo(msg string, args ...interface{}) {
	m.logs = append(m.logs, fmt.Sprintf("INFO: "+msg, args...))
}
func (m *mockServer) LogError(msg string, args ...interface{}) {
	m.logs = append(m.logs, fmt.Sprintf("ERROR: "+msg, args...))
}
func (m *mockServer) LogDebug(msg string, args ...interface{}) {
	m.logs = append(m.logs, fmt.Sprintf("DEBUG: "+msg, args...))
}
func (m *mockServer) FormatDataPreview(data []byte) string { return string(data) }

// mockConn 模拟网络连接
type mockConn struct {
	readBuffer    *bytes.Buffer
	writeBuffer   *bytes.Buffer
	closed        bool
	writeDeadline time.Time
}

func newMockConn(data string) *mockConn {
	return &mockConn{
		readBuffer:  bytes.NewBufferString(data),
		writeBuffer: bytes.NewBuffer(nil),
		closed:      false,
	}
}

func (m *mockConn) Read(b []byte) (n int, err error) {
	if m.closed {
		return 0, io.EOF
	}
	return m.readBuffer.Read(b)
}

func (m *mockConn) Write(b []byte) (n int, err error) {
	if m.closed {
		return 0, io.ErrClosedPipe
	}
	return m.writeBuffer.Write(b)
}

func (m *mockConn) Close() error {
	m.closed = true
	return nil
}

func (m *mockConn) LocalAddr() net.Addr {
	return &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 8080}
}
func (m *mockConn) RemoteAddr() net.Addr {
	return &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 9090}
}
func (m *mockConn) SetDeadline(t time.Time) error      { return nil }
func (m *mockConn) SetReadDeadline(t time.Time) error  { return nil }
func (m *mockConn) SetWriteDeadline(t time.Time) error { m.writeDeadline = t; return nil }

func (m *mockConn) WrittenData() string {
	return m.writeBuffer.String()
}

// 测试用例

func TestNew(t *testing.T) {
	mockConn := newMockConn("")
	mockServer := newMockServer()
	mockConnection := newMockConnection(mockConn, mockServer)

	request, _ := http.NewRequest("GET", "/ws", nil)
	request.Header.Set("Upgrade", "websocket")
	request.Header.Set("Connection", "Upgrade")

	processor := New(mockConnection, request, false)

	if processor == nil {
		t.Fatal("New() 应该返回非空的处理器")
	}

	if processor.conn != mockConnection {
		t.Error("处理器的连接设置不正确")
	}

	if processor.request != request {
		t.Error("处理器的请求设置不正确")
	}

	if processor.isHttps {
		t.Error("HTTP WebSocket的isHttps应该为false")
	}
}

func TestNew_HTTPS(t *testing.T) {
	mockConn := newMockConn("")
	mockServer := newMockServer()
	mockConnection := newMockConnection(mockConn, mockServer)

	request, _ := http.NewRequest("GET", "/ws", nil)
	request.Header.Set("Upgrade", "websocket")
	request.Header.Set("Connection", "Upgrade")

	processor := New(mockConnection, request, true)

	if !processor.isHttps {
		t.Error("HTTPS WebSocket的isHttps应该为true")
	}
}

func TestIsWebSocketRequest(t *testing.T) {
	tests := []struct {
		name     string
		headers  map[string]string
		expected bool
	}{
		{
			name: "Valid WebSocket request",
			headers: map[string]string{
				"Upgrade":    "websocket",
				"Connection": "Upgrade",
			},
			expected: true,
		},
		{
			name: "Missing Upgrade header",
			headers: map[string]string{
				"Connection": "Upgrade",
			},
			expected: false,
		},
		{
			name: "Missing Connection header",
			headers: map[string]string{
				"Upgrade": "websocket",
			},
			expected: false,
		},
		{
			name: "Wrong Upgrade value",
			headers: map[string]string{
				"Upgrade":    "http2",
				"Connection": "Upgrade",
			},
			expected: false,
		},
		{
			name: "Wrong Connection value",
			headers: map[string]string{
				"Upgrade":    "websocket",
				"Connection": "close",
			},
			expected: false,
		},
		{
			name: "Upgrade 不区分大小写",
			headers: map[string]string{
				"Upgrade":    "WebSocket",
				"Connection": "Upgrade",
			},
			expected: true,
		},
		{
			name: "Connection 小写(Node 内置 WebSocket)",
			headers: map[string]string{
				"Upgrade":    "websocket",
				"Connection": "upgrade",
			},
			expected: true,
		},
		{
			name: "Connection 含多个 token(旧版 Firefox)",
			headers: map[string]string{
				"Upgrade":    "websocket",
				"Connection": "keep-alive, Upgrade",
			},
			expected: true,
		},
		{
			name: "upgrade 只是另一个 token 的一部分",
			headers: map[string]string{
				"Upgrade":    "websocket",
				"Connection": "keep-alive, upgraded",
			},
			expected: false,
		},
		{
			name:     "No headers",
			headers:  map[string]string{},
			expected: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			request, _ := http.NewRequest("GET", "/ws", nil)
			for key, value := range tt.headers {
				request.Header.Set(key, value)
			}

			result := IsWebSocketRequest(request)
			if result != tt.expected {
				t.Errorf("IsWebSocketRequest() = %v, expected %v", result, tt.expected)
			}
		})
	}
}

func TestBuildWebSocketURL(t *testing.T) {
	tests := []struct {
		name     string
		host     string
		path     string
		isHttps  bool
		expected string
	}{
		{
			name:     "HTTP WebSocket",
			host:     "example.com",
			path:     "/ws",
			isHttps:  false,
			expected: "ws://example.com/ws",
		},
		{
			name:     "HTTPS WebSocket",
			host:     "example.com",
			path:     "/ws",
			isHttps:  true,
			expected: "wss://example.com/ws",
		},
		{
			name:     "Root path",
			host:     "localhost:8080",
			path:     "/",
			isHttps:  false,
			expected: "ws://localhost:8080/",
		},
		{
			name:     "Complex path",
			host:     "api.example.com",
			path:     "/v1/websocket/chat",
			isHttps:  true,
			expected: "wss://api.example.com/v1/websocket/chat",
		},
		{
			name:     "Path with query string",
			host:     "example.com",
			path:     "/socket.io/?EIO=4&transport=websocket",
			isHttps:  true,
			expected: "wss://example.com/socket.io/?EIO=4&transport=websocket",
		},
		{
			name:     "Query with auth token",
			host:     "api.example.com",
			path:     "/ws?token=abc123",
			isHttps:  false,
			expected: "ws://api.example.com/ws?token=abc123",
		},
		{
			name:     "Empty path",
			host:     "example.com",
			path:     "",
			isHttps:  false,
			expected: "ws://example.com",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockConn := newMockConn("")
			mockServer := newMockServer()
			mockConnection := newMockConnection(mockConn, mockServer)

			request, _ := http.NewRequest("GET", tt.path, nil)
			request.Host = tt.host

			processor := New(mockConnection, request, tt.isHttps)
			result := processor.buildWebSocketURL()

			if result != tt.expected {
				t.Errorf("buildWebSocketURL() = %s, expected %s", result, tt.expected)
			}
		})
	}
}

func TestSendWebSocketError(t *testing.T) {
	mockConn := newMockConn("")
	mockServer := newMockServer()
	mockConnection := newMockConnection(mockConn, mockServer)

	request, _ := http.NewRequest("GET", "/ws", nil)
	processor := New(mockConnection, request, false)

	err := processor.sendWebSocketError()
	if err != nil {
		t.Errorf("sendWebSocketError() 返回错误: %v", err)
	}

	// 检查写入的响应
	written := mockConn.WrittenData()
	expectedParts := []string{
		"HTTP/1.1 502 Bad Gateway",
		"Content-Type: text/plain",
		"Content-Length: 28",
		"WebSocket connection failed",
	}

	for _, part := range expectedParts {
		if !strings.Contains(written, part) {
			t.Errorf("错误响应应该包含 '%s'，但实际响应为: %s", part, written)
		}
	}
}

type deadlineConfig struct{ write time.Duration }

func (c deadlineConfig) GetAddress() string             { return "" }
func (c deadlineConfig) GetPort() int                   { return 0 }
func (c deadlineConfig) GetBufferSize() int             { return 0 }
func (c deadlineConfig) GetReadTimeout() time.Duration  { return 0 }
func (c deadlineConfig) GetWriteTimeout() time.Duration { return c.write }
func (c deadlineConfig) IsLoggingEnabled() bool         { return false }
func (c deadlineConfig) GetThreads() int                { return 1 }

type deadlineServer struct {
	*mockServer
	cfg types.Config
}

func (s deadlineServer) GetConfig() types.Config { return s.cfg }

func TestArmClientWriteDeadline(t *testing.T) {
	mc := newMockConn("")
	server := deadlineServer{mockServer: newMockServer(), cfg: deadlineConfig{write: 2 * time.Second}}
	conn := newMockConnection(mc, server)
	p := New(conn, &http.Request{}, false)

	before := time.Now()
	p.armClientWriteDeadline(server)
	if mc.writeDeadline.Before(before.Add(time.Second)) {
		t.Fatalf("WebSocket 握手写 deadline 未续期: %v", mc.writeDeadline)
	}

	server.cfg = deadlineConfig{}
	p.armClientWriteDeadline(server)
	if !mc.writeDeadline.IsZero() {
		t.Fatalf("WriteTimeout=0 时应清除过期写 deadline: %v", mc.writeDeadline)
	}
}

func TestProcessor_Process_InvalidConnection(t *testing.T) {
	// 测试无效连接的处理
	mockConn := newMockConn("")
	mockServer := newMockServer()
	mockConnection := newMockConnection(mockConn, mockServer)

	request, _ := http.NewRequest("GET", "/ws", nil)
	request.Header.Set("Upgrade", "websocket")
	request.Header.Set("Connection", "Upgrade")
	request.Host = "nonexistent.example.com"

	processor := New(mockConnection, request, false)

	// Process会失败，因为无法连接到目标服务器
	err := processor.Process(mockServer)

	// 检查是否记录了适当的日志
	hasDebugLog := false
	hasErrorLog := false
	for _, log := range mockServer.logs {
		if strings.Contains(log, "开始处理WebSocket连接") {
			hasDebugLog = true
		}
		if strings.Contains(log, "ERROR") {
			hasErrorLog = true
		}
	}

	if !hasDebugLog {
		t.Error("应该记录开始处理WebSocket连接的日志")
	}

	// 由于连接会失败，应该有错误日志或者错误返回
	if err == nil && !hasErrorLog {
		t.Error("无效连接应该产生错误")
	}
}

func TestWebSocketURLSchemes(t *testing.T) {
	tests := []struct {
		name    string
		isHttps bool
		scheme  string
	}{
		{"HTTP to WS", false, "ws"},
		{"HTTPS to WSS", true, "wss"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockConn := newMockConn("")
			mockServer := newMockServer()
			mockConnection := newMockConnection(mockConn, mockServer)

			request, _ := http.NewRequest("GET", "/test", nil)
			request.Host = "example.com"

			processor := New(mockConnection, request, tt.isHttps)
			url := processor.buildWebSocketURL()

			expectedPrefix := tt.scheme + "://"
			if !strings.HasPrefix(url, expectedPrefix) {
				t.Errorf("WebSocket URL应该以 %s 开头，得到: %s", expectedPrefix, url)
			}
		})
	}
}

// TestWriteFaithfulHandshakeDropsProxyHeaders 锁定两条分支(原始头序列 / Header map 回退)
// 都不把代理专属头带给源站,同时保留握手必需的 Connection / Upgrade / Sec-WebSocket-Key。
func TestWriteFaithfulHandshakeDropsProxyHeaders(t *testing.T) {
	newReq := func() *http.Request {
		req, _ := http.NewRequest(http.MethodGet, "http://example.test/ws", nil)
		req.Host = "example.test"
		req.Header.Set("Connection", "Upgrade")
		req.Header.Set("Upgrade", "websocket")
		req.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
		req.Header.Set("Proxy-Authorization", "Basic dXNlcjpwYXNz")
		req.Header.Set("Proxy-Connection", "keep-alive")
		return req
	}

	raw := newReq()
	raw = raw.WithContext(flow.WithRawHeaders(raw.Context(), [][2]string{
		{"Host", "example.test"},
		{"Connection", "Upgrade"},
		{"Upgrade", "websocket"},
		{"Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ=="},
		{"proxy-authorization", "Basic dXNlcjpwYXNz"},
		{"Proxy-Connection", "keep-alive"},
	}))

	for name, req := range map[string]*http.Request{"原始头序列": raw, "Header map 回退": newReq()} {
		t.Run(name, func(t *testing.T) {
			var b strings.Builder
			if err := WriteFaithfulHandshake(&b, req); err != nil {
				t.Fatal(err)
			}
			got := b.String()
			if strings.Contains(strings.ToLower(got), "proxy-") {
				t.Fatalf("代理专属头被写给了源站:\n%s", got)
			}
			// 头名大小写按分支不同(回退分支经 Header map 已被规范化),故只比小写形态。
			lower := strings.ToLower(got)
			for _, want := range []string{
				"connection: upgrade", "upgrade: websocket",
				"sec-websocket-key: dghlihnhbxbszsbub25jzq==", "host: example.test",
			} {
				if !strings.Contains(lower, want) {
					t.Fatalf("缺少握手必需头 %q:\n%s", want, got)
				}
			}
		})
	}
}

func TestWebSocketUsesCheckedDialContext(t *testing.T) {
	previous := upstreamDialContext.Load()
	t.Cleanup(func() { upstreamDialContext.Store(previous) })
	blocked := errors.New("测试拨号已被拦截")
	SetDialContext(func(_ context.Context, network, address string) (net.Conn, error) {
		if network != "tcp" || address != "origin.test:8080" {
			t.Fatalf("network=%q address=%q", network, address)
		}
		return nil, blocked
	})
	r, err := http.NewRequest(http.MethodGet, "http://origin.test:8080/", nil)
	if err != nil {
		t.Fatal(err)
	}
	p := &Processor{request: r}
	conn, _, _, _, err := p.dialUpstreamFaithful()
	if conn != nil || !errors.Is(err, blocked) {
		t.Fatalf("conn=%v err=%v，期望拨号检查拦截握手", conn, err)
	}
}
