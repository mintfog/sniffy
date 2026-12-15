// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package http

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/net/http2"
	"golang.org/x/net/proxy"

	"github.com/mintfog/sniffy/capture/types"
	"github.com/mintfog/sniffy/internal/flow"
)

// startSOCKSProxy 启动一个只跑 ServeSOCKS5 的监听器，等价于代理端口收到首字节为 5 的连接。清理时关掉仍在
// 处理的连接并等它们退出，之后才轮到还原包级全局的清理。
func startSOCKSProxy(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var (
		wg    sync.WaitGroup
		mu    sync.Mutex
		conns []net.Conn
	)
	wg.Go(func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			conns = append(conns, c)
			mu.Unlock()
			wg.Go(func() {
				defer c.Close()
				_ = ServeSOCKS5(types.NewConnection(c, newMockServer()))
			})
		}
	})
	t.Cleanup(func() {
		ln.Close()
		mu.Lock()
		for _, c := range conns {
			c.Close()
		}
		mu.Unlock()
		wg.Wait()
	})
	return ln.Addr().String()
}

// dialSOCKS 经 SOCKS5 代理连到 target，auth 为 nil 时不带凭据。
func dialSOCKS(t *testing.T, proxyAddr, target string, auth *proxy.Auth) (net.Conn, error) {
	t.Helper()
	dialer, err := proxy.SOCKS5("tcp", proxyAddr, auth, &net.Dialer{Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	conn, err := dialer.(proxy.ContextDialer).DialContext(context.Background(), "tcp", target)
	if err == nil {
		_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	}
	return conn, err
}

func mustDialSOCKS(t *testing.T, proxyAddr, target string) net.Conn {
	t.Helper()
	conn, err := dialSOCKS(t, proxyAddr, target, nil)
	if err != nil {
		t.Fatalf("SOCKS5 连接 %s: %v", target, err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

// withSinkAndUpstream 装上记录 flow 的 sink 和出站客户端；dialTo 非空时出站一律连它，域名无须解析。
func withSinkAndUpstream(t *testing.T, dialTo string) *collectingSink {
	t.Helper()
	tr := &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}
	if dialTo != "" {
		tr.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, dialTo)
		}
	}
	withTestUpstream(t, tr)
	sink := &collectingSink{}
	flowSink = sink
	return sink
}

// TestSOCKS5PlainHTTP：明文 HTTP 经 SOCKS5 进请求管道并记录，目标给域名或 IP 都行。
func TestSOCKS5PlainHTTP(t *testing.T) {
	restoreScopeGlobals(t)
	tunnelUpstream.Store(nil)
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "origin saw "+r.Host)
	}))
	defer origin.Close()
	originAddr := origin.Listener.Addr().String()
	sink := withSinkAndUpstream(t, originAddr)
	proxyAddr := startSOCKSProxy(t)

	for _, tc := range []struct{ name, target, host string }{
		{"IP", originAddr, originAddr},
		{"域名", "plain.test:80", "plain.test"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn := mustDialSOCKS(t, proxyAddr, tc.target)
			if _, err := fmt.Fprintf(conn, "DELETE /item HTTP/1.1\r\nHost: %s\r\nConnection: close\r\n\r\n", tc.host); err != nil {
				t.Fatal(err)
			}
			resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
			if err != nil {
				t.Fatalf("读响应: %v", err)
			}
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if want := "origin saw " + tc.host; string(body) != want {
				t.Fatalf("响应体 = %q，期望 %q", body, want)
			}
			f := sink.waitLast(func(f *flow.Flow) bool { return f.Request.Host == tc.host })
			if f == nil || f.Request.Method != http.MethodDelete || f.Request.Host != tc.host {
				t.Fatalf("没有记下这个请求：%+v", f)
			}
		})
	}
}

// TestSOCKS5TLSDecrypts：目标只给 IP 时按 SNI 里的域名签发证书并解密，h1 与 h2 的请求都发往客户端指定的
// IP（域名 mitm.test 无法解析，只有固定拨号目标才到得了源站）。
func TestSOCKS5TLSDecrypts(t *testing.T) {
	restoreScopeGlobals(t)
	SetDecryptScope(true, "all", nil, nil)
	tunnelUpstream.Store(nil)
	withPinnedUpstream(t)
	sink := &collectingSink{}
	flowSink = sink
	proxyAddr := startSOCKSProxy(t)

	t.Run("HTTP/1.1", func(t *testing.T) {
		origin := startOrigin(t)
		defer origin.Close()
		_, port, _ := net.SplitHostPort(origin.Addr().String())
		conn := mustDialSOCKS(t, proxyAddr, origin.Addr().String())
		tlsConn := tls.Client(conn, &tls.Config{ServerName: "mitm.test", RootCAs: sniffyRootPool(t), NextProtos: []string{"http/1.1"}})
		if err := tlsConn.Handshake(); err != nil {
			t.Fatalf("按 SNI 签发的证书应当通过校验: %v", err)
		}
		if body := getOver(t, tlsConn, "mitm.test:"+port); body != "TUNNELED" {
			t.Fatalf("响应体 = %q", body)
		}
		f := sink.waitLast(func(f *flow.Flow) bool { return f.Protocol == flow.ProtoHTTPS })
		if f == nil || f.Protocol != flow.ProtoHTTPS || f.Request.Host != "mitm.test:"+port {
			t.Fatalf("没有记下解密后的请求：%+v", f)
		}
	})
	t.Run("HTTP/2", func(t *testing.T) {
		origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, "h2 origin saw "+r.Host)
		}))
		defer origin.Close()
		originAddr := origin.Listener.Addr().String()
		_, port, _ := net.SplitHostPort(originAddr)
		conn := mustDialSOCKS(t, proxyAddr, originAddr)
		tlsConn := tls.Client(conn, &tls.Config{ServerName: "mitm.test", RootCAs: sniffyRootPool(t), NextProtos: []string{"h2"}})
		cc, err := (&http2.Transport{}).NewClientConn(tlsConn)
		if err != nil {
			t.Fatalf("建立 h2 连接: %v", err)
		}
		req, _ := http.NewRequest(http.MethodGet, "https://mitm.test:"+port+"/", nil)
		resp, err := cc.RoundTrip(req)
		if err != nil {
			t.Fatalf("h2 请求: %v", err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if want := "h2 origin saw mitm.test:" + port; string(body) != want {
			t.Fatalf("响应体 = %q，期望 %q", body, want)
		}
	})
}

// TestSOCKS5PlainHTTPDialPin：目标只给 IP 时，明文请求发往该 IP，不在本机解析 Host。
func TestSOCKS5PlainHTTPDialPin(t *testing.T) {
	restoreScopeGlobals(t)
	tunnelUpstream.Store(nil)
	withPinnedUpstream(t)
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "origin saw "+r.Host)
	}))
	defer origin.Close()
	originAddr := origin.Listener.Addr().String()
	_, port, _ := net.SplitHostPort(originAddr)

	conn := mustDialSOCKS(t, startSOCKSProxy(t), originAddr)
	if body := getOver(t, conn, "pin.test:"+port); body != "origin saw pin.test:"+port {
		t.Fatalf("响应体 = %q", body)
	}
}

// TestSOCKS5TLSWithoutALPN：不带 ALPN 的 TLS 在 443 以外的端口上原样转发，IMAPS 这类服务端先说话的协议照常收到问候语。
func TestSOCKS5TLSWithoutALPN(t *testing.T) {
	restoreScopeGlobals(t)
	SetDecryptScope(true, "all", nil, nil)
	tunnelUpstream.Store(nil)
	origin := startTLSBannerOrigin(t, "* OK IMAP ready\r\n")

	conn := mustDialSOCKS(t, startSOCKSProxy(t), origin.Addr().String())
	tlsConn := tls.Client(conn, &tls.Config{ServerName: "imap.test", InsecureSkipVerify: true})
	expectRead(t, tlsConn, "* OK IMAP ready\r\n")
	if issuer := tlsConn.ConnectionState().PeerCertificates[0].Issuer.CommonName; issuer != originCN {
		t.Fatalf("证书签发者 = %q，期望源站自己的 %q", issuer, originCN)
	}
}

// TestSOCKS5SniffWindowCoversRTT：客户端往返慢时，应答后超过 transparentSniffTimeout 才到的 HTTP 请求仍按 HTTP 处理。
func TestSOCKS5SniffWindowCoversRTT(t *testing.T) {
	restoreScopeGlobals(t)
	tunnelUpstream.Store(nil)
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "captured")
	}))
	defer origin.Close()
	sink := withSinkAndUpstream(t, origin.Listener.Addr().String())

	conn, err := net.Dial("tcp", startSOCKSProxy(t))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	delay := transparentSniffTimeout + 100*time.Millisecond
	if _, err := conn.Write([]byte{5, 1, socksAuthNone}); err != nil {
		t.Fatal(err)
	}
	expectRead(t, conn, "\x05\x00")
	time.Sleep(delay)
	if _, err := conn.Write([]byte{5, 1, 0, 1, 127, 0, 0, 1, 0, 80}); err != nil {
		t.Fatal(err)
	}
	expectRead(t, conn, "\x05\x00\x00\x01\x00\x00\x00\x00\x00\x00")
	time.Sleep(delay)
	if body := getOver(t, conn, "slow.test"); body != "captured" {
		t.Fatalf("响应体 = %q", body)
	}
	if sink.waitLast(func(*flow.Flow) bool { return true }) == nil {
		t.Fatal("请求没有进抓包管道")
	}
}

// TestSOCKS5TLSOutOfScopeTunnels：解密范围外的 TLS 原样转发，客户端看到的是源站证书。
func TestSOCKS5TLSOutOfScopeTunnels(t *testing.T) {
	restoreScopeGlobals(t)
	SetDecryptScope(true, "allow", []string{"example.com"}, nil)
	tunnelUpstream.Store(nil)
	origin := startOrigin(t)
	defer origin.Close()
	proxyAddr := startSOCKSProxy(t)

	conn := mustDialSOCKS(t, proxyAddr, origin.Addr().String())
	tlsConn := tls.Client(conn, &tls.Config{ServerName: "mitm.test", InsecureSkipVerify: true})
	if err := tlsConn.Handshake(); err != nil {
		t.Fatalf("TLS 握手: %v", err)
	}
	if issuer := tlsConn.ConnectionState().PeerCertificates[0].Issuer.CommonName; issuer != originCN {
		t.Fatalf("证书签发者 = %q，期望源站自己的 %q", issuer, originCN)
	}
}

// TestSOCKS5NonHTTP：服务端先说话的协议与认不出的字节都原样转发。
func TestSOCKS5NonHTTP(t *testing.T) {
	restoreScopeGlobals(t)
	SetDecryptScope(true, "all", nil, nil)
	tunnelUpstream.Store(nil)
	proxyAddr := startSOCKSProxy(t)

	t.Run("服务端先说话", func(t *testing.T) {
		origin := startBannerOrigin(t, "SSH-2.0-OpenSSH_9.6\r\n")
		defer origin.Close()
		conn := mustDialSOCKS(t, proxyAddr, origin.Addr().String())
		expectRead(t, conn, "SSH-2.0-OpenSSH_9.6\r\n")
		if _, err := io.WriteString(conn, "SSH-2.0-client\r\n"); err != nil {
			t.Fatal(err)
		}
		expectRead(t, conn, "SSH-2.0-client\r\n")
	})
	t.Run("客户端先说话", func(t *testing.T) {
		origin := startBannerOrigin(t, "")
		defer origin.Close()
		for _, payload := range []string{"\x00\x01binary", "GET http://example.com/ HTTP/1.1\r\n\r\n"} {
			conn := mustDialSOCKS(t, proxyAddr, origin.Addr().String())
			if _, err := io.WriteString(conn, payload); err != nil {
				t.Fatal(err)
			}
			expectRead(t, conn, payload)
		}
	})
}

// TestSOCKS5Auth：开启代理认证后只接受用户名/密码认证，凭据与 HTTP 代理的相同。
func TestSOCKS5Auth(t *testing.T) {
	restoreScopeGlobals(t)
	tunnelUpstream.Store(nil)
	SetProxyAuth(true, "user", "pass")
	t.Cleanup(func() { SetProxyAuth(false, "", "") })
	origin := startBannerOrigin(t, "hello")
	defer origin.Close()
	proxyAddr := startSOCKSProxy(t)

	for _, auth := range []*proxy.Auth{nil, {User: "user", Password: "wrong"}} {
		if conn, err := dialSOCKS(t, proxyAddr, origin.Addr().String(), auth); err == nil {
			conn.Close()
			t.Fatalf("凭据 %+v 不该通过", auth)
		}
	}
	conn, err := dialSOCKS(t, proxyAddr, origin.Addr().String(), &proxy.Auth{User: "user", Password: "pass"})
	if err != nil {
		t.Fatalf("正确的凭据被拒: %v", err)
	}
	defer conn.Close()
	expectRead(t, conn, "hello")
}

// TestSOCKS5RejectsUnsupportedRequest：BIND、UDP ASSOCIATE 与未知地址类型回对应的失败码。
func TestSOCKS5RejectsUnsupportedRequest(t *testing.T) {
	proxyAddr := startSOCKSProxy(t)
	for _, tc := range []struct {
		name    string
		request []byte
		reply   byte
	}{
		{"BIND", []byte{5, 2, 0, 1, 127, 0, 0, 1, 0, 80}, socksCommandNotSupported},
		{"UDP ASSOCIATE", []byte{5, 3, 0, 1, 0, 0, 0, 0, 0, 0}, socksCommandNotSupported},
		{"未知地址类型", []byte{5, 1, 0, 9}, socksAddrNotSupported},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn, err := net.Dial("tcp", proxyAddr)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
			if _, err := conn.Write(append([]byte{5, 1, socksAuthNone}, tc.request...)); err != nil {
				t.Fatal(err)
			}
			got := make([]byte, 12)
			if _, err := io.ReadFull(conn, got); err != nil {
				t.Fatalf("读应答: %v", err)
			}
			if got[2] != SOCKS5Version || got[3] != tc.reply {
				t.Fatalf("应答 = % x，期望失败码 0x%02x", got, tc.reply)
			}
			if _, err := conn.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
				t.Fatalf("失败应答后连接应关闭，读到 %v", err)
			}
		})
	}
}

func TestChooseSOCKSMethod(t *testing.T) {
	for _, tc := range []struct {
		offered      []byte
		authRequired bool
		want         byte
	}{
		{[]byte{socksAuthNone}, false, socksAuthNone},
		{[]byte{socksAuthPassword, socksAuthNone}, false, socksAuthNone},
		{[]byte{socksAuthPassword}, false, socksAuthPassword},
		{[]byte{0x01}, false, socksAuthNoneUsable},
		{nil, false, socksAuthNoneUsable},
		{[]byte{socksAuthNone, socksAuthPassword}, true, socksAuthPassword},
		{[]byte{socksAuthNone}, true, socksAuthNoneUsable},
	} {
		if got := chooseSOCKSMethod(tc.offered, tc.authRequired); got != tc.want {
			t.Errorf("chooseSOCKSMethod(%v, %v) = 0x%02x，期望 0x%02x", tc.offered, tc.authRequired, got, tc.want)
		}
	}
}

func TestReadSOCKSAddr(t *testing.T) {
	for _, tc := range []struct {
		addrType byte
		raw      string
		want     string
	}{
		{socksAddrIPv4, "\x7f\x00\x00\x01", "127.0.0.1"},
		{socksAddrIPv6, strings.Repeat("\x00", 15) + "\x01", "::1"},
		{socksAddrDomain, "\x0bexample.com", "example.com"},
	} {
		got, err := readSOCKSAddr(bufio.NewReader(strings.NewReader(tc.raw)), tc.addrType)
		if err != nil || got != tc.want {
			t.Errorf("地址类型 %d：得到 %q, %v，期望 %q", tc.addrType, got, err, tc.want)
		}
	}
}
