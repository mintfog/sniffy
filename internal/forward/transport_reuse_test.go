// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package forward

import (
	"bufio"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"sync/atomic"
	"testing"
	"time"
)

// serveRaw 逐条接受连接,交给 handle 处理;返回地址与已接受的连接数。
func serveRaw(t *testing.T, ln net.Listener, handle func(c net.Conn, br *bufio.Reader)) (string, *atomic.Int32) {
	t.Helper()
	var accepted atomic.Int32
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			accepted.Add(1)
			go func() {
				defer c.Close()
				handle(c, bufio.NewReader(c))
			}()
		}
	}()
	t.Cleanup(func() { _ = ln.Close() })
	return ln.Addr().String(), &accepted
}

func listenTCP(t *testing.T) net.Listener {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	return ln
}

// readRawRequest 读出一条请求并读尽请求体。
func readRawRequest(br *bufio.Reader) (*http.Request, error) {
	req, err := http.ReadRequest(br)
	if err != nil {
		return nil, err
	}
	_, _ = io.Copy(io.Discard, req.Body)
	return req, nil
}

func roundTripBody(t *testing.T, tr *Transport, method, target string, body []byte) (int, string) {
	t.Helper()
	u := mustURL(t, target)
	ordered := [][2]string{{"Host", u.Host}, {"User-Agent", "x"}}
	resp, err := tr.RoundTrip(mkReq(t, method, target, body, ordered))
	if err != nil {
		t.Fatalf("%s %s: %v", method, target, err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("读响应体: %v", err)
	}
	return resp.StatusCode, string(b)
}

func waitIdleCount(t *testing.T, tr *Transport, key string, want int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		tr.mu.Lock()
		n := len(tr.idle[key])
		tr.mu.Unlock()
		if n == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("空闲连接数应为 %d, 实得 %d", want, n)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// TestIdleConnClosedByPeerNotReused 复现上游 keep-alive 超时短于本端:响应后上游关掉空闲连接,
// 之后的 POST 不能复用这条已死的连接(非幂等请求读响应失败时不重试,会直接报错)。
func TestIdleConnClosedByPeerNotReused(t *testing.T) {
	addr, accepted := serveRaw(t, listenTCP(t), func(c net.Conn, br *bufio.Reader) {
		if _, err := readRawRequest(br); err != nil {
			return
		}
		_, _ = c.Write([]byte("HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nok"))
	})
	tr := New(Config{Fallback: &errRT{}})
	target := "http://" + addr + "/"

	roundTripBody(t, tr, http.MethodGet, target, nil)
	waitIdleCount(t, tr, connKey(mustURL(t, target), nil), 0)

	if status, body := roundTripBody(t, tr, http.MethodPost, target, []byte("a=1")); status != 200 || body != "ok" {
		t.Fatalf("POST 应在新连接上成功, 实得 %d %q", status, body)
	}
	if n := accepted.Load(); n != 2 {
		t.Fatalf("应新建第二条连接, 实得 %d 条", n)
	}
}

// TestIdleConnUnsolicitedBytesNotReused 空闲期间上游发来不请自来的字节,连接状态已不可知,不能复用。
func TestIdleConnUnsolicitedBytesNotReused(t *testing.T) {
	addr, accepted := serveRaw(t, listenTCP(t), func(c net.Conn, br *bufio.Reader) {
		for i := 0; ; i++ {
			if _, err := readRawRequest(br); err != nil {
				return
			}
			_, _ = c.Write([]byte("HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nok"))
			if i == 0 {
				_, _ = c.Write([]byte("HTTP/1.1 200 OK\r\nContent-Length: 5\r\n\r\nstale"))
			}
		}
	})
	tr := New(Config{Fallback: &errRT{}})
	target := "http://" + addr + "/"

	roundTripBody(t, tr, http.MethodGet, target, nil)
	waitIdleCount(t, tr, connKey(mustURL(t, target), nil), 0)

	if _, body := roundTripBody(t, tr, http.MethodGet, target, nil); body != "ok" {
		t.Fatalf("不应读到上一条连接残留的响应, 实得 %q", body)
	}
	if n := accepted.Load(); n != 2 {
		t.Fatalf("应新建第二条连接, 实得 %d 条", n)
	}
}

// TestIdleTLSConnReusedAfterWatch 空闲期的后台读取被打断后,TLS 连接仍可复用(读超时不会让 TLS 状态失效)。
func TestIdleTLSConnReusedAfterWatch(t *testing.T) {
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{
		Certificates: []tls.Certificate{selfSignedCert(t)},
		NextProtos:   []string{"http/1.1"},
	})
	if err != nil {
		t.Fatalf("tls.Listen: %v", err)
	}
	addr, accepted := serveRaw(t, ln, func(c net.Conn, br *bufio.Reader) {
		for {
			req, err := readRawRequest(br)
			if err != nil {
				return
			}
			_, _ = c.Write([]byte("HTTP/1.1 200 OK\r\nContent-Length: " +
				strconv.Itoa(len(req.URL.Path)) + "\r\n\r\n" + req.URL.Path))
		}
	})
	tr := New(Config{Fallback: &errRT{}, TLSClientConfig: &tls.Config{InsecureSkipVerify: true}})

	for _, p := range []string{"/a", "/bb", "/ccc"} {
		if _, body := roundTripBody(t, tr, http.MethodPost, "https://"+addr+p, []byte("x")); body != p {
			t.Fatalf("响应应为 %q, 实得 %q", p, body)
		}
		time.Sleep(20 * time.Millisecond) // 让后台读取进入阻塞,下次复用走打断路径
	}
	if n := accepted.Load(); n != 1 {
		t.Fatalf("三次请求应复用同一条连接, 实得 %d 条", n)
	}
}

// TestInformationalResponsesSkipped 1xx 之后才是最终响应;同一连接上的下一条请求拿到的必须是它自己的响应。
func TestInformationalResponsesSkipped(t *testing.T) {
	addr, accepted := serveRaw(t, listenTCP(t), func(c net.Conn, br *bufio.Reader) {
		for {
			req, err := readRawRequest(br)
			if err != nil {
				return
			}
			if req.Header.Get("Expect") != "" {
				_, _ = c.Write([]byte("HTTP/1.1 100 Continue\r\n\r\n"))
				_, _ = c.Write([]byte("HTTP/1.1 103 Early Hints\r\nLink: </s.css>; rel=preload\r\n\r\n"))
			}
			_, _ = c.Write([]byte("HTTP/1.1 200 OK\r\nContent-Length: " +
				strconv.Itoa(len(req.URL.Path)) + "\r\n\r\n" + req.URL.Path))
		}
	})
	tr := New(Config{Fallback: &errRT{}})

	u := mustURL(t, "http://"+addr+"/a")
	ordered := [][2]string{{"Host", u.Host}, {"Expect", "100-continue"}, {"Content-Length", "1"}}
	req := mkReq(t, http.MethodPost, u.String(), []byte("x"), ordered)
	req.Header.Set("Expect", "100-continue")
	resp, err := tr.RoundTrip(req)
	if err != nil {
		t.Fatalf("POST /a: %v", err)
	}
	b, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != 200 || string(b) != "/a" || resp.Header.Get("Link") != "" {
		t.Fatalf("应返回最终响应, 实得 %d %q Link=%q", resp.StatusCode, b, resp.Header.Get("Link"))
	}

	if _, body := roundTripBody(t, tr, http.MethodGet, "http://"+addr+"/bb", nil); body != "/bb" {
		t.Fatalf("复用连接的下一条请求应拿到自己的响应, 实得 %q", body)
	}
	if n := accepted.Load(); n != 1 {
		t.Fatalf("应复用同一条连接, 实得 %d 条", n)
	}
}

// TestTooManyInformationalResponses 上游无休止地发 1xx 时报错,不无限等下去。
func TestTooManyInformationalResponses(t *testing.T) {
	addr, _ := serveRaw(t, listenTCP(t), func(c net.Conn, br *bufio.Reader) {
		if _, err := readRawRequest(br); err != nil {
			return
		}
		for range max1xxResponses + 1 {
			_, _ = c.Write([]byte("HTTP/1.1 103 Early Hints\r\n\r\n"))
		}
		_, _ = c.Write([]byte("HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n"))
	})
	tr := New(Config{Fallback: &errRT{}})
	u := mustURL(t, "http://"+addr+"/")
	resp, err := tr.RoundTrip(mkReq(t, http.MethodGet, u.String(), nil, [][2]string{{"Host", u.Host}}))
	if resp != nil {
		_ = resp.Body.Close()
	}
	if !errors.Is(err, errTooMany1xx) {
		t.Fatalf("应报 1xx 过多, 实得 %v", err)
	}
}
