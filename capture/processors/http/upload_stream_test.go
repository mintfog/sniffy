// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package http

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mintfog/sniffy/capture/types"
	"github.com/mintfog/sniffy/internal/flow"
	"github.com/mintfog/sniffy/internal/pipeline"
)

// uploadSource 按偏移生成确定的字节，记录客户端这一侧已被读走多少。
type uploadSource struct {
	size int64
	off  atomic.Int64
}

func (s *uploadSource) Read(p []byte) (int, error) {
	off := s.off.Load()
	if off >= s.size {
		return 0, io.EOF
	}
	n := int(min(int64(len(p)), s.size-off))
	for i := range n {
		p[i] = byte((off + int64(i)) % 251)
	}
	s.off.Add(int64(n))
	return n, nil
}

func (s *uploadSource) Close() error { return nil }

// checkUpload 读尽出线正文，校验逐字节与客户端发出的一致；每读一段调用一次 progress。
func checkUpload(body io.Reader, progress func(n int64)) (int64, error) {
	buf := make([]byte, 64<<10)
	var n int64
	for {
		m, err := body.Read(buf)
		for i := range m {
			if buf[i] != byte((n+int64(i))%251) {
				return n, errors.New("出线字节与客户端发出的不一致")
			}
		}
		n += int64(m)
		progress(n)
		if err == io.EOF {
			return n, nil
		}
		if err != nil {
			return n, err
		}
	}
}

const uploadSize = 64 << 20

func newUpload(t *testing.T, src *uploadSource) *http.Request {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, "http://example.test/upload", src)
	if err != nil {
		t.Fatal(err)
	}
	req.ContentLength = src.size
	return req
}

func okResponse(req *http.Request) *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK, Status: "200 OK", Header: http.Header{},
		Body: io.NopCloser(strings.NewReader("ok")), ContentLength: 2, Request: req,
	}
}

func TestOversizedUploadStreamsToUpstream(t *testing.T) {
	preserveHTTPGlobals(t)
	sink := &collectingSink{}
	flowSink, processResolver = sink, nil
	p := pipeline.New(nil, nil)
	p.Register(&flowDecisionHook{onRequest: func(f *flow.Flow) flow.Decision {
		f.Request.Header["X-Plugin"] = []string{"1"}
		return flow.ContinueDecision()
	}})
	activePipeline = p

	src := &uploadSource{size: uploadSize}
	sharedHttpClient = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Error("边读边发的上传不应使用带总超时的客户端")
		return nil, errors.New("wrong client")
	})}
	var forwarded int64
	var readAheadOfClient bool
	sharedStreamClient = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.ContentLength != uploadSize || req.Header.Get("X-Plugin") != "1" {
			t.Errorf("出线长度或插件改的头不对: cl=%d header=%v", req.ContentLength, req.Header)
		}
		var err error
		forwarded, err = checkUpload(req.Body, func(n int64) {
			// 上游已读过缓冲上限，客户端却还没发完：正文是边读边发的。
			if n > 17<<20 && src.off.Load() < src.size {
				readAheadOfClient = true
			}
		})
		if err != nil {
			return nil, err
		}
		return okResponse(req), nil
	})}

	r := &branchResponder{}
	if err := runFlowPipeline(silentServer{}, newUpload(t, src), flow.ProtoHTTP, nil, nil, r); err != nil {
		t.Fatalf("runFlowPipeline: %v", err)
	}
	if forwarded != uploadSize || !readAheadOfClient {
		t.Fatalf("应边读边发完整正文: forwarded=%d readAhead=%v", forwarded, readAheadOfClient)
	}
	f := sink.last()
	if f == nil || len(f.Request.Body) != 0 || f.Request.BodyLen() != uploadSize || f.State != flow.StateCompleted {
		t.Fatalf("会话不应保存正文、应记录已转发字节数: %+v", f)
	}
}

func TestOversizedUploadMockedDrainsBody(t *testing.T) {
	preserveHTTPGlobals(t)
	flowSink, processResolver = nil, nil
	p := pipeline.New(nil, nil)
	p.Register(&flowDecisionHook{onRequest: func(f *flow.Flow) flow.Decision {
		f.Response = &flow.Response{Status: http.StatusCreated, Header: map[string][]string{}}
		return flow.MockDecision("fixture")
	}})
	activePipeline = p
	sharedStreamClient = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Error("mock 不应转发")
		return nil, errors.New("unexpected")
	})}

	src := &uploadSource{size: uploadSize}
	r := &branchResponder{}
	if err := runFlowPipeline(silentServer{}, newUpload(t, src), flow.ProtoHTTP, nil, nil, r); err != nil {
		t.Fatalf("runFlowPipeline: %v", err)
	}
	if src.off.Load() != src.size || r.written == nil {
		t.Fatalf("mock 前应读尽请求体: read=%d", src.off.Load())
	}
}

// 阻断时剩余正文留在连接上，连接须随响应结束：剩余字节里恰好有一条完整请求时，也不能把它当成下一个请求。
func TestAbortedUploadEndsConn(t *testing.T) {
	preserveHTTPGlobals(t)
	flowSink, processResolver = nil, nil
	p := pipeline.New(nil, nil)
	p.Register(&flowDecisionHook{onRequest: func(*flow.Flow) flow.Decision {
		return flow.AbortDecision(http.StatusForbidden, "fixture")
	}})
	activePipeline = p
	ln := serveOnce(t)

	c, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	// 阻断前读走的正好是缓冲上限加一个字节，下一个请求会从这里开始解析。
	smuggled := "GET http://example.test/next HTTP/1.1\r\nHost: example.test\r\n\r\n"
	body := strings.Repeat("x", 16<<20+1) + smuggled
	go func() {
		_, _ = fmt.Fprintf(c, "POST http://example.test/up HTTP/1.1\r\nHost: example.test\r\nContent-Length: %d\r\n\r\n%s", len(body), body)
	}()
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	br := bufio.NewReader(c)
	resp, err := http.ReadResponse(br, nil)
	if err != nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("应收到阻断响应: %v", err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	if b, err := br.ReadByte(); err != io.EOF {
		t.Fatalf("阻断后连接应结束, 实得 %q %v", b, err)
	}
}

// serveOnce 用代理处理一条连接。须在 preserveHTTPGlobals 之后调用：清理时先等处理 goroutine 退出，再恢复全局状态。
func serveOnce(t *testing.T) net.Listener {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var served sync.WaitGroup
	served.Go(func() {
		pc, err := ln.Accept()
		if err != nil {
			return
		}
		defer pc.Close()
		srv := newMockServer()
		conn := types.NewConnection(pc, srv)
		_ = New(conn).(*Processor).handleHttpProtocol(srv, conn.GetReader(), conn.GetWriter())
	})
	t.Cleanup(func() { _ = ln.Close(); served.Wait() })
	return ln
}

// 上游没读完超大上传就回 413，客户端还在发正文：响应要在关连接前完整送达（见 lingerClose）。
// 响应体大、客户端晚一点才读，关连接时响应必然还没发完。
func TestEarlyResponseToUploadDeliveredBeforeClose(t *testing.T) {
	const respSize = 8 << 20
	up, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = up.Close() })
	go func() {
		for {
			c, err := up.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				br := bufio.NewReader(c)
				if _, err := http.ReadRequest(br); err != nil {
					return
				}
				fmt.Fprintf(c, "HTTP/1.1 413 Request Entity Too Large\r\nContent-Length: %d\r\nConnection: close\r\n\r\n", respSize)
				_, _ = c.Write(make([]byte, respSize))
				_ = c.(*net.TCPConn).CloseWrite()
				_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
				_, _ = io.Copy(io.Discard, br)
			}(c)
		}
	}()

	preserveHTTPGlobals(t)
	flowSink, processResolver = nil, nil
	activePipeline = pipeline.New(nil, nil)
	sharedStreamClient = &http.Client{Transport: &http.Transport{}}
	ln := serveOnce(t)

	c, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	target := up.Addr().String()
	// 声明的长度大于实际发出的字节：上游照读正文，回环上整段上传可能在响应写完前就传完，
	// 连接随之按长连接留下，测的就不再是上传途中的应答。
	fmt.Fprintf(c, "POST http://%s/up HTTP/1.1\r\nHost: %s\r\nContent-Length: %d\r\n\r\n", target, target, 2*uploadSize)
	go func() {
		buf := make([]byte, 64<<10)
		for sent := 0; sent < uploadSize; sent += len(buf) {
			if _, err := c.Write(buf); err != nil {
				return
			}
		}
	}()

	time.Sleep(lingerDuration * 3 / 5)
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	br := bufio.NewReader(c)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		t.Fatalf("客户端应收到上游的 413: %v", err)
	}
	n, err := io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != http.StatusRequestEntityTooLarge || n != respSize || err != nil {
		t.Fatalf("应完整收到 413 响应: status=%d body=%d err=%v", resp.StatusCode, n, err)
	}
	if _, err := io.Copy(io.Discard, br); err != nil {
		t.Fatalf("响应后应读到连接正常结束: %v", err)
	}
}
