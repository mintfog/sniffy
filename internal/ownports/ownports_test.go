// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package ownports

import (
	"context"
	"errors"
	"net"
	"strconv"
	"syscall"
	"testing"

	"github.com/mintfog/sniffy/internal/flow"
)

func listen(t *testing.T, addr string) (net.Listener, string) {
	t.Helper()
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		t.Skipf("监听 %s: %v", addr, err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	return ln, strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
}

// interfaceIP 返回本机网卡上一个不是回环的 IPv4 地址。
func interfaceIP(t *testing.T) string {
	t.Helper()
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		t.Skip(err)
	}
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && !n.IP.IsLoopback() && n.IP.To4() != nil {
			return n.IP.String()
		}
	}
	t.Skip("没有非回环的网卡地址")
	return ""
}

// TestCheckRejectsOwnPortsOnLocalAddresses 自身端口在回环、未指定与本机网卡地址上被拒，其它端口与外部地址不受限。
func TestCheckRejectsOwnPortsOnLocalAddresses(t *testing.T) {
	ln, port := listen(t, "0.0.0.0:0")
	_, other := listen(t, "127.0.0.1:0")
	Track(ln)
	for _, c := range []struct {
		addr string
		want error
	}{
		{"127.0.0.1:" + port, ErrOwnPort},
		{"127.0.0.2:" + port, ErrOwnPort},
		{"[::1]:" + port, ErrOwnPort},
		{"0.0.0.0:" + port, ErrOwnPort},
		{net.JoinHostPort(interfaceIP(t), port), ErrOwnPort},
		{"127.0.0.1:" + other, nil},
		{"192.0.2.10:" + port, nil},
	} {
		if err := Check(c.addr); !errors.Is(err, c.want) {
			t.Errorf("%s: %v，期望 %v", c.addr, err, c.want)
		}
	}
}

// TestTrackUnregistersOnClose 关闭后端口不再算自身端口，重复关闭不会把计数减到别的监听器头上。
func TestTrackUnregistersOnClose(t *testing.T) {
	ln, port := listen(t, "127.0.0.1:0")
	tracked := Track(ln)
	second := Track(ln)
	_ = tracked.Close()
	_ = tracked.Close()
	if Check("127.0.0.1:"+port) == nil {
		t.Fatal("还有一个监听器登记着，端口仍应被拒")
	}
	_ = second.Close()
	if err := Check("127.0.0.1:" + port); err != nil {
		t.Errorf("全部关闭后: %v", err)
	}
}

// TestGuardDialer 带守卫的拨号器连不上自身端口，连别处照常，原有的 Control 仍会执行。
func TestGuardDialer(t *testing.T) {
	own, ownPort := listen(t, "127.0.0.1:0")
	Track(own)
	_, otherPort := listen(t, "127.0.0.1:0")
	calls := 0
	d := Guard(&net.Dialer{Control: func(string, string, syscall.RawConn) error { calls++; return nil }})
	if conn, err := d.Dial("tcp", "127.0.0.1:"+ownPort); !errors.Is(err, ErrOwnPort) {
		if conn != nil {
			_ = conn.Close()
		}
		t.Errorf("连自身端口: %v", err)
	}
	conn, err := d.Dial("tcp", "127.0.0.1:"+otherPort)
	if err != nil {
		t.Fatalf("连别的端口: %v", err)
	}
	_ = conn.Close()
	if calls != 1 {
		t.Errorf("原有的 Control 执行了 %d 次", calls)
	}
	ctxCalls := 0
	d = Guard(&net.Dialer{ControlContext: func(context.Context, string, string, syscall.RawConn) error { ctxCalls++; return nil }})
	if _, err := d.Dial("tcp", "127.0.0.1:"+ownPort); !errors.Is(err, ErrOwnPort) || ctxCalls != 0 {
		t.Errorf("ControlContext 拨号器连自身端口: %v，原回调 %d 次", err, ctxCalls)
	}
}

// TestCheckURL 解析到本机的域名与写死的回环地址都被拒，没写端口时按协议的默认端口查。
func TestCheckURL(t *testing.T) {
	own, port := listen(t, "127.0.0.1:0")
	Track(own)
	for _, raw := range []string{"http://127.0.0.1:" + port + "/mcp", "http://localhost:" + port + "/"} {
		if err := CheckURL(context.Background(), raw); !errors.Is(err, ErrOwnPort) {
			t.Errorf("%s: %v", raw, err)
		}
	}
	if err := CheckURL(context.Background(), "http://localhost/"); err != nil {
		t.Errorf("默认端口: %v", err)
	}
	if !Guarded(WithGuard(context.Background())) || Guarded(context.Background()) {
		t.Error("守卫标记")
	}
}

// TestCheckTokenShort 用户自己设的短 token 只在能用来认证的地方算数，别处出现同样的字母不拦。
func TestCheckTokenShort(t *testing.T) {
	for _, c := range []struct {
		r    flow.Request
		want bool
	}{
		{flow.Request{URL: "https://dev.example.com/dev?q=dev", Body: []byte("dev")}, false},
		{flow.Request{URL: "https://a.example.com/", RawHeaders: [][2]string{{"Authorization", "bearer dev"}}}, true},
		{flow.Request{URL: "https://a.example.com/", Header: map[string][]string{"Authorization": {"Bearer dev"}}}, true},
		{flow.Request{URL: "https://a.example.com/", RawHeaders: [][2]string{{"Authorization", "Bearer develop"}}}, false},
		{flow.Request{URL: "http://127.0.0.1:9000/api/ws?token=dev"}, true},
	} {
		if got := errors.Is(CheckToken("dev", &c.r), ErrOwnToken); got != c.want {
			t.Errorf("%+v: 拒绝 %v，应为 %v", c.r, got, c.want)
		}
	}
}
