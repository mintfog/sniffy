// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package flow

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"strconv"
	"testing"
)

func newUploadRequest(t *testing.T, body []byte, encoding string) *http.Request {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, "http://example.test/upload", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("Content-Length", strconv.Itoa(len(body)))
	if encoding != "" {
		req.Header.Set("Content-Encoding", encoding)
	}
	return req
}

func TestBuildRequestFlowStreamsOversizedBody(t *testing.T) {
	body := bytes.Repeat([]byte("0123456789abcdef"), (int(maxBufferedBodyBytes)/16)+1)
	req := newUploadRequest(t, body, "")

	f, err := BuildRequestFlow(req, ProtoHTTP)
	if err != nil {
		t.Fatal(err)
	}
	r := f.Request
	if len(r.Body) != 0 || !r.BodyUnbuffered || f.Metadata[metaRequestPassthrough] != true {
		t.Fatalf("超限正文不应进 Flow: body=%d unbuffered=%v meta=%v", len(r.Body), r.BodyUnbuffered, f.Metadata)
	}
	// 转发前（或被阻断、一个字节都没转发）大小就是客户端声明的长度。
	if !r.BodyStreamed() || r.BodyLen() != int64(len(body)) {
		t.Fatalf("转发前大小应取声明长度: streamed=%v len=%d", r.BodyStreamed(), r.BodyLen())
	}

	// 插件改正文、改编码头都不影响出线：正文与长度沿用客户端的线上字节。
	r.Body = []byte("plugin edit")
	r.Header["X-Plugin"] = []string{"1"}
	out := ApplyRequestToHTTP(f, req)
	if out.ContentLength != int64(len(body)) || out.Header.Get("X-Plugin") != "1" {
		t.Fatalf("出线长度或头部不对: cl=%d header=%v", out.ContentLength, out.Header)
	}
	got, err := io.ReadAll(out.Body)
	if err != nil || !bytes.Equal(got, body) {
		t.Fatalf("出线正文应与客户端发来的一致: len=%d err=%v", len(got), err)
	}
}

// 没有声明长度（chunked）时，大小取实际转发的字节数。
func TestStreamedBodyLenWithoutContentLength(t *testing.T) {
	body := make([]byte, maxBufferedBodyBytes+1)
	req := newUploadRequest(t, body, "")
	req.ContentLength = -1
	req.Header.Del("Content-Length")

	f, err := BuildRequestFlow(req, ProtoHTTP)
	if err != nil {
		t.Fatal(err)
	}
	if n := f.Request.BodyLen(); n != 0 {
		t.Fatalf("转发前大小应为 0, 实得 %d", n)
	}
	if _, err := io.Copy(io.Discard, ApplyRequestToHTTP(f, req).Body); err != nil {
		t.Fatal(err)
	}
	if n := f.Request.BodyLen(); n != int64(len(body)) {
		t.Fatalf("应记录转发的字节数, 实得 %d", n)
	}
}

func TestBuildRequestFlowStreamsOversizedDecodedBody(t *testing.T) {
	var wire bytes.Buffer
	zw := gzip.NewWriter(&wire)
	_, _ = zw.Write(make([]byte, maxBufferedBodyBytes+1))
	_ = zw.Close()
	req := newUploadRequest(t, wire.Bytes(), "gzip")

	f, err := BuildRequestFlow(req, ProtoHTTP)
	if err != nil {
		t.Fatal(err)
	}
	if !f.Request.BodyUnbuffered || len(f.Request.Body) != 0 {
		t.Fatalf("解压结果超限也应改为边读边发: unbuffered=%v body=%d", f.Request.BodyUnbuffered, len(f.Request.Body))
	}
	f.Request.Header["Content-Encoding"] = []string{"identity"}
	out := ApplyRequestToHTTP(f, req)
	if out.Header.Get("Content-Encoding") != "gzip" {
		t.Fatalf("线上字节是 gzip,编码头必须保持: %q", out.Header.Get("Content-Encoding"))
	}
	got, _ := io.ReadAll(out.Body)
	if !bytes.Equal(got, wire.Bytes()) {
		t.Fatalf("应原样转发压缩字节: got %d want %d", len(got), wire.Len())
	}
}

func TestBuildRequestFlowBuffersBodyWithinLimit(t *testing.T) {
	body := bytes.Repeat([]byte("x"), int(maxBufferedBodyBytes))
	f, err := BuildRequestFlow(newUploadRequest(t, body, ""), ProtoHTTP)
	if err != nil {
		t.Fatal(err)
	}
	r := f.Request
	if r.BodyUnbuffered || r.BodyStreamed() || !bytes.Equal(r.Body, body) || r.BodyLen() != int64(len(body)) {
		t.Fatalf("上限内的正文应整段缓冲: unbuffered=%v len=%d", r.BodyUnbuffered, len(r.Body))
	}
}
