// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package http

import (
	"bufio"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/http2"

	"github.com/mintfog/sniffy/capture/types"
	"github.com/mintfog/sniffy/internal/capturescope"
	"github.com/mintfog/sniffy/internal/flow"
	"github.com/mintfog/sniffy/internal/forward"
	"github.com/mintfog/sniffy/internal/pipeline"
)

// withCaptureScope 下发判定快照，测试结束后还原。
func withCaptureScope(t *testing.T, s *capturescope.Scope) {
	t.Helper()
	previous := captureScope.Load()
	captureScope.Store(s)
	t.Cleanup(func() { captureScope.Store(previous) })
}

// countingPipeline 装上一条计数的管道，返回经过它的请求数。
func countingPipeline(t *testing.T) *atomic.Int32 {
	t.Helper()
	var n atomic.Int32
	p := pipeline.New(nil, nil)
	p.Register(&flowDecisionHook{onRequest: func(*flow.Flow) flow.Decision {
		n.Add(1)
		return flow.ContinueDecision()
	}})
	previous := activePipeline
	SetPipeline(p)
	t.Cleanup(func() { SetPipeline(previous) })
	return &n
}

func hostsScope(t *testing.T, hosts ...string) *capturescope.Scope {
	t.Helper()
	normalized, err := capturescope.NormalizeHosts(hosts)
	if err != nil {
		t.Fatal(err)
	}
	return capturescope.New(normalized, nil)
}

// CONNECT 目标在白名单外的走盲隧道（应用看到源站证书），在白名单内的照常解密。
func TestCaptureScopeConnect(t *testing.T) {
	restoreScopeGlobals(t)
	resetMITMBypass(t)
	SetDecryptScope(true, "all", nil, nil)
	tunnelUpstream.Store(nil)
	origin := startOrigin(t)
	defer origin.Close()
	proxy := startProxy(t)
	defer proxy.Close()

	withCaptureScope(t, hostsScope(t, "example.com"))
	if issuer, body := connectAndHandshake(t, proxy.Addr().String(), origin.Addr().String(), true); issuer != originCN || body != "TUNNELED" {
		t.Fatalf("白名单外：签发者 %q、响应体 %q，期望源站证书与原样转发", issuer, body)
	}
	captureScope.Store(hostsScope(t, "127.0.0.1"))
	if issuer, _ := connectAndHandshake(t, proxy.Addr().String(), origin.Addr().String(), false); issuer == originCN {
		t.Fatal("白名单内应当解密")
	}
}

// 应用条件在主机命中白名单之后才查，每条连接只查一次；本机发起的连接才查。
func TestCaptureScopeAppCondition(t *testing.T) {
	restoreScopeGlobals(t)
	resetMITMBypass(t)
	SetDecryptScope(true, "all", nil, nil)
	tunnelUpstream.Store(nil)
	origin := startOrigin(t)
	defer origin.Close()
	proxy := startProxy(t)
	defer proxy.Close()

	var calls atomic.Int32
	deny := func(net.Addr, net.Addr) (bool, error) {
		calls.Add(1)
		return false, nil
	}
	withCaptureScope(t, capturescope.New([]string{"example.com"}, deny))
	connectAndHandshake(t, proxy.Addr().String(), origin.Addr().String(), false)
	if calls.Load() != 0 {
		t.Fatal("主机不在白名单时不应查所属进程")
	}
	captureScope.Store(capturescope.New([]string{"127.0.0.1"}, deny))
	if issuer, _ := connectAndHandshake(t, proxy.Addr().String(), origin.Addr().String(), false); issuer != originCN || calls.Load() != 1 {
		t.Fatalf("应用不满足条件：签发者 %q、查了 %d 次，期望盲转发、查 1 次", issuer, calls.Load())
	}

	lan := &transparentConn{local: &net.TCPAddr{IP: net.IPv4(192, 168, 1, 2), Port: 8080}, remote: &net.TCPAddr{IP: net.IPv4(192, 168, 1, 9), Port: 50000}}
	same := &transparentConn{local: &net.TCPAddr{IP: net.IPv4(192, 168, 1, 2), Port: 8080}, remote: &net.TCPAddr{IP: net.IPv4(192, 168, 1, 2), Port: 50000}}
	loop := &transparentConn{local: &net.TCPAddr{IP: net.IPv6loopback, Port: 8080}, remote: &net.TCPAddr{IP: net.IPv6loopback, Port: 50000}}
	if localClient(lan) || !localClient(same) || !localClient(loop) {
		t.Fatal("局域网设备与本机程序的区分不对")
	}
}

// 明文代理请求的主机在白名单外时原样转发、不经管道；在白名单内的经管道。同一连接上的请求按接受时的快照判定。
func TestCaptureScopePlainHTTP(t *testing.T) {
	restoreScopeGlobals(t)
	tunnelUpstream.Store(nil)
	hits := countingPipeline(t)
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "origin:"+r.URL.Path) }))
	defer origin.Close()
	proxy := startProxy(t)
	defer proxy.Close()

	get := func(conn net.Conn, br *bufio.Reader, path string) string {
		t.Helper()
		fmt.Fprintf(conn, "GET %s%s HTTP/1.1\r\nHost: %s\r\n\r\n", origin.URL, path, origin.Listener.Addr())
		resp, err := http.ReadResponse(br, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return string(b)
	}
	dial := func() (net.Conn, *bufio.Reader) {
		conn, err := net.Dial("tcp", proxy.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.Close() })
		_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
		return conn, bufio.NewReader(conn)
	}

	withCaptureScope(t, hostsScope(t, "example.com"))
	out, outReader := dial()
	if body := get(out, outReader, "/a"); body != "origin:/a" || hits.Load() != 0 {
		t.Fatalf("白名单外：响应 %q、经管道 %d 次", body, hits.Load())
	}
	captureScope.Store(nil)
	if body := get(out, outReader, "/b"); body != "origin:/b" || hits.Load() != 0 {
		t.Fatalf("切换后旧连接应沿用接受时的快照：响应 %q、经管道 %d 次", body, hits.Load())
	}
	in, inReader := dial()
	if body := get(in, inReader, "/c"); body != "origin:/c" || hits.Load() != 1 {
		t.Fatalf("新连接按新快照：响应 %q、经管道 %d 次", body, hits.Load())
	}
}

// 白名单外的明文请求与范围内的一样保真转发：头部顺序与大小写不变、不补 User-Agent、逐跳头不外传，也不经管道。
func TestCaptureScopeOutOfScopeFaithful(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	gotHead := make(chan string, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		head, err := readRawHead(bufio.NewReader(c))
		if err != nil {
			return
		}
		gotHead <- head
		_, _ = io.WriteString(c, "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n")
	}()
	addr := ln.Addr().String()

	prevClient, prevStream := sharedHttpClient, sharedStreamClient
	t.Cleanup(func() { sharedHttpClient, sharedStreamClient = prevClient, prevStream })
	SetUpstreamClient(&http.Client{Transport: forward.New(forward.Config{Fallback: &http.Transport{}}), Timeout: 5 * time.Second})
	hits := countingPipeline(t)
	withCaptureScope(t, hostsScope(t, "example.com"))

	mc := newMockConn("GET http://" + addr + "/p?z=1&a=2 HTTP/1.1\r\n" +
		"Host: " + addr + "\r\n" +
		"x-custom-token: ABC\r\n" +
		"Proxy-Connection: keep-alive\r\n" +
		"accept: */*\r\n" +
		"\r\n")
	srv := newMockServer()
	conn := newMockConnection(mc, srv)
	if err := New(conn).(*Processor).handleHttpProtocol(srv, conn.GetReader(), conn.GetWriter()); err != nil {
		t.Fatalf("handleHttpProtocol: %v", err)
	}

	want := "GET /p?z=1&a=2 HTTP/1.1\r\n" +
		"Host: " + addr + "\r\n" +
		"x-custom-token: ABC\r\n" +
		"accept: */*\r\n" +
		"\r\n"
	select {
	case got := <-gotHead:
		if got != want {
			t.Fatalf("上游收到的请求头被改写:\n--- got ---\n%q\n--- want ---\n%q", got, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("上游未在超时内收到请求")
	}
	if !strings.Contains(mc.WrittenData(), "200 OK") || hits.Load() != 0 {
		t.Fatalf("应把上游响应写回且不经管道：写回 %q、经管道 %d 次", mc.WrittenData(), hits.Load())
	}
}

// readRawHead 读出一个请求的头块原文（含结尾空行）。
func readRawHead(br *bufio.Reader) (string, error) {
	var head strings.Builder
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			return "", err
		}
		head.WriteString(line)
		if line == "\r\n" {
			return head.String(), nil
		}
	}
}

// 白名单外的明文 Upgrade 请求拨号后双向中继，不经管道。目标取请求的主机（请求行只写路径时取 Host 头），
// 握手按客户端原样写给源站：头部顺序与大小写不变、不补 User-Agent、代理专属的头不外传。
func TestCaptureScopeUpgradeRelay(t *testing.T) {
	restoreScopeGlobals(t)
	tunnelUpstream.Store(nil)
	hits := countingPipeline(t)
	proxy := startProxy(t)
	defer proxy.Close()
	withCaptureScope(t, hostsScope(t, "example.com"))

	for _, absolute := range []bool{true, false} {
		t.Run(fmt.Sprintf("绝对形式=%v", absolute), func(t *testing.T) {
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			gotHead := make(chan string, 1)
			go func() {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				defer c.Close()
				br := bufio.NewReader(c)
				head, err := readRawHead(br)
				if err != nil {
					return
				}
				gotHead <- head
				_, _ = io.WriteString(c, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n\r\n")
				_, _ = io.Copy(c, br)
			}()

			conn, err := net.Dial("tcp", proxy.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
			target := "/ws"
			if absolute {
				target = "http://" + ln.Addr().String() + "/ws"
			}
			headers := "Host: " + ln.Addr().String() + "\r\n" +
				"upgrade: websocket\r\n" +
				"Connection: Upgrade\r\n" +
				"sec-websocket-key: dGhlIHNhbXBsZSBub25jZQ==\r\n" +
				"Sec-WebSocket-Version: 13\r\n"
			fmt.Fprintf(conn, "GET %s HTTP/1.1\r\n%sProxy-Connection: keep-alive\r\n\r\n", target, headers)
			br := bufio.NewReader(conn)
			resp, err := http.ReadResponse(br, nil)
			if err != nil || resp.StatusCode != http.StatusSwitchingProtocols {
				t.Fatalf("Upgrade 响应 %v, %v", resp, err)
			}
			if got, want := <-gotHead, "GET /ws HTTP/1.1\r\n"+headers+"\r\n"; got != want {
				t.Fatalf("源站收到的握手被改写:\n--- got ---\n%q\n--- want ---\n%q", got, want)
			}
			_, _ = io.WriteString(conn, "ping")
			echo := make([]byte, 4)
			if _, err := io.ReadFull(br, echo); err != nil || string(echo) != "ping" {
				t.Fatalf("中继回显 %q, %v", echo, err)
			}
			if hits.Load() != 0 {
				t.Fatal("范围外的 Upgrade 请求不应经管道")
			}
		})
	}
}

// 发给代理端口自身的范围外 Upgrade 请求回 508，不拨回代理端口：新连接同样在范围外，会无限自转发。
func TestCaptureScopeUpgradeSelfRequest(t *testing.T) {
	restoreScopeGlobals(t)
	tunnelUpstream.Store(nil)
	proxy := startProxy(t)
	defer proxy.Close()
	withCaptureScope(t, hostsScope(t, "example.com"))

	conn, err := net.Dial("tcp", proxy.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	fmt.Fprintf(conn, "GET /ws HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\nSec-WebSocket-Version: 13\r\n\r\n", proxy.Addr())
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil || resp.StatusCode != http.StatusLoopDetected {
		t.Fatalf("应回 508，得 %v, %v", resp, err)
	}
}

// 解密的连接按 CONNECT 目标判定在范围内，其上 Host 与之不符的请求（经 HTTPDNS 连 IP、Host 写域名）沿用连接的判定
// 照常抓取：HTTP/1.1 不做连接合并，回 421 只会让客户端连回同一个 IP、再次被拒。
func TestCaptureScopeDecryptedHostMismatch(t *testing.T) {
	restoreScopeGlobals(t)
	resetMITMBypass(t)
	SetDecryptScope(true, "all", nil, nil)
	tunnelUpstream.Store(nil)
	hits := countingPipeline(t)
	origin := startOrigin(t)
	defer origin.Close()
	proxy := startProxy(t)
	defer proxy.Close()
	withCaptureScope(t, hostsScope(t, "127.0.0.1"))

	raw, err := net.Dial("tcp", proxy.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	_ = raw.SetDeadline(time.Now().Add(10 * time.Second))
	target := origin.Addr().String()
	fmt.Fprintf(raw, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", target, target)
	br := bufio.NewReader(raw)
	if resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect}); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("CONNECT: %v, %v", resp, err)
	}
	tconn := tls.Client(&readerConn{Conn: raw, reader: br}, &tls.Config{InsecureSkipVerify: true, NextProtos: []string{"http/1.1"}})
	_, port, _ := net.SplitHostPort(target)
	fmt.Fprintf(tconn, "GET / HTTP/1.1\r\nHost: localhost:%s\r\n\r\n", port)
	resp, err := http.ReadResponse(bufio.NewReader(tconn), nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode == http.StatusMisdirectedRequest || hits.Load() != 1 {
		t.Fatalf("状态 %d、经管道 %d 次，期望沿用连接的判定经管道 1 次", resp.StatusCode, hits.Load())
	}
}

// 透明 TLS 连接的 SNI 在白名单外时原样转发；认不出主机的连接在带白名单的方案下同样原样转发。
func TestCaptureScopeTransparent(t *testing.T) {
	restoreScopeGlobals(t)
	resetMITMBypass(t)
	SetDecryptScope(true, "all", nil, nil)
	tunnelUpstream.Store(nil)
	withPinnedUpstream(t)
	origin := startOrigin(t)
	defer origin.Close()

	withCaptureScope(t, hostsScope(t, "*.allowed.test"))
	if issuer := originIssuer(t, origin.Addr(), &tls.Config{ServerName: "other.test"}); issuer != originCN {
		t.Fatalf("白名单外的 SNI：签发者 %q，期望源站 %q", issuer, originCN)
	}
	if issuer := originIssuer(t, origin.Addr(), &tls.Config{ServerName: "api.allowed.test"}); issuer == originCN {
		t.Fatal("白名单内的 SNI 应当解密")
	}
}

// 透明明文 HTTP 逐个请求判定：Host 在白名单外的不经管道、发往原始目标，转发期间关掉限速、转发完重新打开；
// 同一连接上后面范围内的请求经管道，照常限速。
func TestCaptureScopeTransparentPlainHTTP(t *testing.T) {
	restoreScopeGlobals(t)
	tunnelUpstream.Store(nil)
	withPinnedUpstream(t)
	previousStream := sharedStreamClient
	sharedStreamClient = StreamClientFrom(sharedHttpClient)
	t.Cleanup(func() { sharedStreamClient = previousStream })
	hits := countingPipeline(t)
	var conn *throttleSwitchConn
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, "%s off=%v", r.Host, conn.off.Load())
	}))
	defer origin.Close()
	withCaptureScope(t, hostsScope(t, "allowed.test"))

	proxySide, app := net.Pipe()
	conn = &throttleSwitchConn{transparentConn: &transparentConn{
		Conn: proxySide, local: origin.Listener.Addr(), remote: &net.TCPAddr{IP: net.IPv4(10, 0, 0, 2), Port: 50000},
	}}
	done := make(chan error, 1)
	go func() {
		defer proxySide.Close()
		done <- ServeTransparent(types.NewConnection(conn, newMockServer()), captureScope.Load())
	}()
	defer func() {
		app.Close()
		<-done
	}()
	_ = app.SetDeadline(time.Now().Add(10 * time.Second))
	br := bufio.NewReader(app)
	get := func(host string) string {
		t.Helper()
		fmt.Fprintf(app, "GET / HTTP/1.1\r\nHost: %s\r\n\r\n", host)
		resp, err := http.ReadResponse(br, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return string(b)
	}

	if got := get("other.test"); got != "other.test off=true" || hits.Load() != 0 {
		t.Fatalf("范围外：响应 %q、经管道 %d 次，期望发往原始目标、不经管道且转发时关闭限速", got, hits.Load())
	}
	// 响应写完客户端就能读到，限速在转发函数返回时才重新打开。
	for deadline := time.Now().Add(5 * time.Second); conn.off.Load(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("范围外的请求转发完后限速应重新打开")
		}
	}
	if got := get("allowed.test"); got != "allowed.test off=false" || hits.Load() != 1 {
		t.Fatalf("范围内：响应 %q、经管道 %d 次，期望经管道且照常限速", got, hits.Load())
	}
}

// HTTP/2 连接合并：按握手主机解密的连接上，:authority 在白名单外的请求回 421。
func TestCaptureScopeHTTP2Coalescing(t *testing.T) {
	restoreScopeGlobals(t)
	resetMITMBypass(t)
	SetDecryptScope(true, "all", nil, nil)
	tunnelUpstream.Store(nil)
	withPinnedUpstream(t)
	hits := countingPipeline(t)
	origin := startOrigin(t)
	defer origin.Close()
	withCaptureScope(t, hostsScope(t, "mitm.test"))

	app, _ := startTransparent(t, origin.Addr())
	conn := tls.Client(app, &tls.Config{ServerName: "mitm.test", RootCAs: sniffyRootPool(t), NextProtos: []string{"h2"}})
	if err := conn.Handshake(); err != nil {
		t.Fatalf("TLS 握手: %v", err)
	}
	clientConn, err := (&http2.Transport{}).NewClientConn(conn)
	if err != nil {
		t.Fatal(err)
	}
	for host, want := range map[string]int{"other.test": http.StatusMisdirectedRequest, "mitm.test": http.StatusOK} {
		request, _ := http.NewRequest(http.MethodGet, "https://"+host+"/", nil)
		resp, err := clientConn.RoundTrip(request)
		if err != nil {
			t.Fatalf("%s: %v", host, err)
		}
		resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("%s: 状态 %d，期望 %d", host, resp.StatusCode, want)
		}
	}
	if hits.Load() != 1 {
		t.Fatalf("经管道 %d 次，期望只有白名单内的 1 次", hits.Load())
	}
}

// HTTP/2 连接按 IP 判定在范围内时（经 HTTPDNS 连 IP），:authority 本就与之不同，请求沿用连接的判定。
func TestCaptureScopeHTTP2ByIP(t *testing.T) {
	restoreScopeGlobals(t)
	resetMITMBypass(t)
	SetDecryptScope(true, "all", nil, nil)
	tunnelUpstream.Store(nil)
	hits := countingPipeline(t)
	origin := startOrigin(t)
	defer origin.Close()
	proxy := startProxy(t)
	defer proxy.Close()
	withCaptureScope(t, hostsScope(t, "127.0.0.1"))

	raw, err := net.Dial("tcp", proxy.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	_ = raw.SetDeadline(time.Now().Add(10 * time.Second))
	target := origin.Addr().String()
	fmt.Fprintf(raw, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", target, target)
	br := bufio.NewReader(raw)
	if resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect}); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("CONNECT: %v, %v", resp, err)
	}
	conn := tls.Client(&readerConn{Conn: raw, reader: br}, &tls.Config{InsecureSkipVerify: true, NextProtos: []string{"h2"}})
	if err := conn.Handshake(); err != nil || conn.ConnectionState().NegotiatedProtocol != "h2" {
		t.Fatalf("TLS 握手: %v，协议 %q", err, conn.ConnectionState().NegotiatedProtocol)
	}
	clientConn, err := (&http2.Transport{}).NewClientConn(conn)
	if err != nil {
		t.Fatal(err)
	}
	request, _ := http.NewRequest(http.MethodGet, "https://api.example.test/", nil)
	resp, err := clientConn.RoundTrip(request)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode == http.StatusMisdirectedRequest || hits.Load() != 1 {
		t.Fatalf("状态 %d、经管道 %d 次，期望沿用连接的判定经管道 1 次", resp.StatusCode, hits.Load())
	}
}

// 白名单外的明文请求体边读边发：超过保真上限的请求体不等客户端发完就开始到达上游。
func TestCaptureScopeOutOfScopeStreamsBody(t *testing.T) {
	restoreScopeGlobals(t)
	tunnelUpstream.Store(nil)
	const size = 3 << 20
	arrived := make(chan struct{})
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		first := make([]byte, 1)
		if _, err := io.ReadFull(r.Body, first); err != nil {
			return
		}
		close(arrived)
		n, _ := io.Copy(io.Discard, r.Body)
		fmt.Fprint(w, n+1)
	}))
	defer origin.Close()
	prevClient, prevStream := sharedHttpClient, sharedStreamClient
	t.Cleanup(func() { sharedHttpClient, sharedStreamClient = prevClient, prevStream })
	SetUpstreamClient(&http.Client{Transport: forward.New(forward.Config{Fallback: &http.Transport{}}), Timeout: 10 * time.Second})
	hits := countingPipeline(t)
	withCaptureScope(t, hostsScope(t, "example.com"))
	proxy := startProxy(t)
	defer proxy.Close()

	conn, err := net.Dial("tcp", proxy.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	head := fmt.Sprintf("POST %s/upload HTTP/1.1\r\nHost: %s\r\nContent-Length: %d\r\n\r\n", origin.URL, origin.Listener.Addr(), size)
	body := strings.Repeat("x", size)
	go func() { _, _ = io.WriteString(conn, head+body[:size-1<<20]) }()
	select {
	case <-arrived:
	case <-time.After(5 * time.Second):
		t.Fatal("上游要等客户端发完请求体才收到数据")
	}
	if _, err := io.WriteString(conn, body[size-1<<20:]); err != nil {
		t.Fatal(err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(got) != fmt.Sprint(size) || hits.Load() != 0 {
		t.Fatalf("上游收到 %s 字节、经管道 %d 次，期望 %d 字节且不经管道", got, hits.Load(), size)
	}
}

// 白名单外的大请求体还没发完，上游就回了不带 Connection: close 的响应：剩余正文还在连接上，
// 不能接着把它当成下一个请求来读，应结束这条连接。
func TestCaptureScopeOutOfScopeEarlyResponseEndsConn(t *testing.T) {
	restoreScopeGlobals(t)
	tunnelUpstream.Store(nil)
	origin, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer origin.Close()
	release := make(chan struct{})
	defer close(release)
	go func() {
		c, err := origin.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		if _, err := http.ReadRequest(bufio.NewReader(c)); err != nil {
			return
		}
		_, _ = io.WriteString(c, "HTTP/1.1 413 Request Entity Too Large\r\nContent-Length: 4\r\n\r\nbig!")
		<-release
	}()
	prevClient, prevStream := sharedHttpClient, sharedStreamClient
	t.Cleanup(func() { sharedHttpClient, sharedStreamClient = prevClient, prevStream })
	SetUpstreamClient(&http.Client{Transport: forward.New(forward.Config{Fallback: &http.Transport{}}), Timeout: 10 * time.Second})
	countingPipeline(t)
	withCaptureScope(t, hostsScope(t, "example.com"))
	proxy := startProxy(t)
	defer proxy.Close()

	conn, err := net.Dial("tcp", proxy.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	// 只发一部分正文后停住：代理若接着读下一个请求，会一直等在这里。
	_, _ = fmt.Fprintf(conn, "POST http://%s/upload HTTP/1.1\r\nHost: %s\r\nContent-Length: %d\r\n\r\n%s",
		origin.Addr(), origin.Addr(), 3<<20, strings.Repeat("x", 2<<20))
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("应转回上游的 413, 实得 %d", resp.StatusCode)
	}
	if n, err := br.Read(make([]byte, 1)); n != 0 || err != io.EOF {
		t.Fatalf("响应后代理应结束连接, 实得 n=%d err=%v", n, err)
	}
}

// throttleSwitchConn 记下连接的限速开关。
type throttleSwitchConn struct {
	*transparentConn
	off atomic.Bool
}

func (c *throttleSwitchConn) SetThrottled(on bool) { c.off.Store(!on) }

// 根证书未信任时透明 TLS 一律直通，方案带白名单时仍先按 SNI 判定：范围外的解除限速，范围内的照常限速。
func TestCaptureScopeTransparentBlindUnthrottles(t *testing.T) {
	restoreScopeGlobals(t)
	resetMITMBypass(t)
	tunnelUpstream.Store(nil)
	withPinnedUpstream(t)
	wasBlind := transparentTLSBlind.Swap(true)
	t.Cleanup(func() { transparentTLSBlind.Store(wasBlind) })
	origin := startOrigin(t)
	defer origin.Close()
	withCaptureScope(t, hostsScope(t, "allowed.test"))

	for sni, want := range map[string]bool{"other.test": true, "allowed.test": false} {
		proxySide, app := net.Pipe()
		conn := &throttleSwitchConn{transparentConn: &transparentConn{
			Conn: proxySide, local: origin.Addr(), remote: &net.TCPAddr{IP: net.IPv4(10, 0, 0, 2), Port: 50000},
		}}
		done := make(chan error, 1)
		go func() {
			defer proxySide.Close()
			done <- ServeTransparent(types.NewConnection(conn, newMockServer()), captureScope.Load())
		}()
		_ = app.SetDeadline(time.Now().Add(10 * time.Second))
		client := tls.Client(app, &tls.Config{ServerName: sni, InsecureSkipVerify: true})
		if err := client.Handshake(); err != nil {
			t.Fatalf("%s: TLS 握手: %v", sni, err)
		}
		if issuer := client.ConnectionState().PeerCertificates[0].Issuer.CommonName; issuer != originCN {
			t.Fatalf("%s: 签发者 %q，期望直通到源站", sni, issuer)
		}
		app.Close()
		<-done
		if conn.off.Load() != want {
			t.Fatalf("%s: 关闭限速 %v，期望 %v", sni, conn.off.Load(), want)
		}
	}
}

// 范围外的非 WebSocket Upgrade 请求（经普通请求路径）中继结束后，请求循环不再读这条连接。
func TestCaptureScopeUpgradeEndsLoop(t *testing.T) {
	restoreScopeGlobals(t)
	tunnelUpstream.Store(nil)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		_, _ = http.ReadRequest(bufio.NewReader(c))
		_, _ = io.WriteString(c, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: custom\r\nConnection: Upgrade\r\n\r\n")
		_ = c.Close()
	}()
	withCaptureScope(t, hostsScope(t, "example.com"))
	raw := fmt.Sprintf("GET http://%s/up HTTP/1.1\r\nHost: %s\r\nUpgrade: custom\r\nConnection: Upgrade\r\n\r\n", ln.Addr(), ln.Addr())
	srv := newMockServer()
	conn := newMockConnection(newMockConn(raw), srv)
	p := New(conn).(*Processor)
	if err := p.handleHttpProtocol(srv, conn.GetReader(), conn.GetWriter()); err != nil {
		t.Fatalf("handleHttpProtocol: %v", err)
	}
	if !p.closeAfterResponse {
		t.Fatal("中继之后请求循环应当结束")
	}
}
