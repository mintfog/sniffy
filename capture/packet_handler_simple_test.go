// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0

package capture

import (
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/mintfog/sniffy/capture/types"
)

func TestSimplePacketHandlerConfigurationAndLogging(t *testing.T) {
	cfg := defaultTestConfig()
	h := NewDefaultPacketHandler(cfg)
	if h.GetConfig() != cfg {
		t.Fatal("GetConfig did not return the configured value")
	}

	logger := &recordingLogger{}
	h.SetLogger(logger)
	h.LogInfo("listening on %d", 8080)
	h.LogError("failed: %s", "boom")
	h.LogDebug("accepted %s", "client")
	h.HandleError(errors.New("bad packet"), "read")

	server, client := net.Pipe()
	defer server.Close()
	defer client.Close()
	if err := h.OnConnectionStart(server); err != nil {
		t.Fatalf("OnConnectionStart returned %v", err)
	}
	h.OnConnectionEnd(server, time.Millisecond)

	for _, fragment := range []string{"listening on 8080", "failed: boom", "accepted client", "错误 [read]", "连接开始", "连接结束"} {
		if !logger.contains(fragment) {
			t.Errorf("missing log entry containing %q", fragment)
		}
	}
}

func TestSimplePacketHandlerDataPreview(t *testing.T) {
	h := NewDefaultPacketHandler(defaultTestConfig())
	if got := h.FormatDataPreview([]byte{0x01, 0xab}); got != "01ab" {
		t.Fatalf("short preview = %q", got)
	}

	data := []byte(strings.Repeat("x", 65))
	got := h.FormatDataPreview(data)
	if !strings.Contains(got, "truncated, total: 65 bytes") || strings.Contains(got, strings.Repeat("78", 65)) {
		t.Fatalf("long preview was not truncated correctly: %q", got)
	}
}

// TestSimplePacketHandlerDispatch：首字节为 5 的连接按 SOCKS5 握手，大写字母开头的交给 HTTP 处理，其余直接关闭。
func TestSimplePacketHandlerDispatch(t *testing.T) {
	for _, tc := range []struct {
		name, input string
		wantPrefix  string // 写回内容的开头，空表示什么都不写回
	}{
		{"SOCKS5", "\x05\x01\x00", "\x05\x00"},
		{"HTTP", "MKCOL http://cert.sniffy/ HTTP/1.1\r\nHost: cert.sniffy\r\n\r\n", "HTTP/1.1 "},
		{"其他", "\x16\x03\x01", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := NewDefaultPacketHandler(defaultTestConfig())
			h.SetLogger(&recordingLogger{})
			conn := newMemoryConn([]byte(tc.input))
			h.HandleConnection(conn, &types.ConnectionInfo{LocalAddr: conn.LocalAddr(), RemoteAddr: conn.RemoteAddr()})
			switch got := conn.output(); {
			case tc.wantPrefix == "" && got != "":
				t.Fatalf("不该写回任何内容，写回了 %q", got)
			case !strings.HasPrefix(got, tc.wantPrefix):
				t.Fatalf("写回 %q，期望以 %q 开头", got, tc.wantPrefix)
			}
			if !conn.isClosed() {
				t.Fatal("处理结束后连接没有关闭")
			}
		})
	}
}

func TestSimplePacketHandlerFallbackLogging(t *testing.T) {
	output := captureStandardLog(t)
	h := NewDefaultPacketHandler(defaultTestConfig())
	h.LogInfo("info %d", 1)
	h.LogError("error %d", 2)
	h.LogDebug("debug %d", 3)

	for _, fragment := range []string{"[INFO] info 1", "[ERROR] error 2", "[DEBUG] debug 3"} {
		if !strings.Contains(output.String(), fragment) {
			t.Errorf("missing fallback log %q in %q", fragment, output.String())
		}
	}
}
