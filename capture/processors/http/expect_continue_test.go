// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package http

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/mintfog/sniffy/internal/pipeline"
)

// readInterim 读一个状态行加头块，返回状态行。
func readInterim(t *testing.T, br *bufio.Reader) string {
	t.Helper()
	status, err := br.ReadString('\n')
	if err != nil {
		t.Fatalf("读状态行: %v", err)
	}
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatalf("读头部: %v", err)
		}
		if line == "\r\n" {
			return strings.TrimSpace(status)
		}
	}
}

// 客户端发完头就等 100 Continue：代理开始读正文时要回 100，之后连接照常复用。
func TestExpectContinueSentBeforeBody(t *testing.T) {
	preserveHTTPGlobals(t)
	flowSink, processResolver = nil, nil
	activePipeline = pipeline.New(nil, nil)
	sharedHttpClient = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		b, err := io.ReadAll(req.Body)
		if err != nil {
			return nil, err
		}
		resp := okResponse(req)
		resp.Body, resp.ContentLength = io.NopCloser(strings.NewReader(string(b))), int64(len(b))
		return resp, nil
	})}
	ln := serveOnce(t)

	c, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	br := bufio.NewReader(c)
	for i := range 2 {
		body := fmt.Sprintf("payload-%d", i)
		fmt.Fprintf(c, "POST http://example.test/up HTTP/1.1\r\nHost: example.test\r\nExpect: 100-continue\r\nContent-Length: %d\r\n\r\n", len(body))
		if status := readInterim(t, br); status != "HTTP/1.1 100 Continue" {
			t.Fatalf("第 %d 个请求应先收到 100 Continue, 实得 %q", i, status)
		}
		_, _ = io.WriteString(c, body)
		resp, err := http.ReadResponse(br, nil)
		if err != nil {
			t.Fatalf("第 %d 个请求读响应: %v", i, err)
		}
		got, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusOK || string(got) != body {
			t.Fatalf("第 %d 个请求: status=%d body=%q", i, resp.StatusCode, got)
		}
	}
}

// 上游不读正文就回最终响应并关连接：代理没读过正文，不回 100，客户端直接收到最终响应、连接随之结束。
func TestExpectContinueNotSentBeforeBodyRead(t *testing.T) {
	up, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = up.Close() })
	go func() {
		c, err := up.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		if _, err := http.ReadRequest(bufio.NewReader(c)); err != nil {
			return
		}
		_, _ = io.WriteString(c, "HTTP/1.1 401 Unauthorized\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
		_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
		_, _ = io.Copy(io.Discard, c)
	}()

	preserveHTTPGlobals(t)
	flowSink, processResolver = nil, nil
	activePipeline = nil
	sharedHttpClient = &http.Client{Transport: &http.Transport{ExpectContinueTimeout: 5 * time.Second}}
	ln := serveOnce(t)

	c, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	target := up.Addr().String()
	fmt.Fprintf(c, "POST http://%s/up HTTP/1.1\r\nHost: %s\r\nExpect: 100-continue\r\nContent-Length: 5\r\n\r\n", target, target)
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	br := bufio.NewReader(c)
	resp, err := http.ReadResponse(br, nil)
	if err != nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("应直接收到上游的 401, 实得 %+v %v", resp, err)
	}
	if b, err := br.ReadByte(); err != io.EOF {
		t.Fatalf("最终响应后连接应结束, 实得 %q %v", b, err)
	}
}

type closeFunc struct {
	io.Reader
	close func()
}

func (c closeFunc) Close() error { c.close(); return nil }

// 转发方在最终响应写出之后才读正文（上游提前应答）：不能再补发 100，否则客户端会把它当成下一个请求的响应。
func TestExpectContinueNotSentAfterFinalResponse(t *testing.T) {
	preserveHTTPGlobals(t)
	flowSink, processResolver = nil, nil
	activePipeline = nil
	sharedHttpClient = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		resp := okResponse(req)
		resp.Body = closeFunc{Reader: strings.NewReader("ok"), close: func() {
			_, _ = req.Body.Read(make([]byte, 1))
		}}
		return resp, nil
	})}
	ln := serveOnce(t)

	c, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	fmt.Fprint(c, "POST http://example.test/up HTTP/1.1\r\nHost: example.test\r\nExpect: 100-continue\r\nContent-Length: 5\r\n\r\n")
	br := bufio.NewReader(c)
	resp, err := http.ReadResponse(br, nil)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("应先收到最终响应, 实得 %+v %v", resp, err)
	}
	if body, _ := io.ReadAll(io.LimitReader(resp.Body, 2)); string(body) != "ok" {
		t.Fatalf("最终响应正文 %q", body)
	}
	_, _ = io.WriteString(c, "hello")
	if b, err := br.ReadByte(); err != io.EOF {
		t.Fatalf("最终响应之后不应再有字节, 实得 %q %v", b, err)
	}
}
