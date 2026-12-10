// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package http

import (
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/http2"
)

// h2UploadClient 起一个 MITM h2 监听和一个计算请求体长度的源站，返回连到 MITM 的 h2 ClientConn 与源站地址。
func h2UploadClient(t *testing.T) (*http2.ClientConn, string) {
	t.Helper()
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n, err := io.Copy(io.Discard, r.Body)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		fmt.Fprintf(w, "len=%d", n)
	}))
	t.Cleanup(upstream.Close)

	oldClient, oldSink := sharedHttpClient, flowSink
	t.Cleanup(func() { sharedHttpClient, flowSink = oldClient, oldSink })
	sharedHttpClient = &http.Client{
		Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}},
		Timeout:   10 * time.Second,
	}
	flowSink = &collectingSink{}

	cert, err := currentCA().IssueCert("127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		raw, err := ln.Accept()
		if err != nil {
			return
		}
		tlsConn := tls.Server(raw, &tls.Config{Certificates: []tls.Certificate{*cert}, NextProtos: []string{"h2"}})
		if tlsConn.Handshake() != nil {
			return
		}
		_ = serveHTTP2(newMockServer(), tlsConn, "", "", "", nil, nil)
	}()

	clientTLS, err := tls.Dial("tcp", ln.Addr().String(), &tls.Config{InsecureSkipVerify: true, NextProtos: []string{"h2"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = clientTLS.Close() })
	cc, err := (&http2.Transport{}).NewClientConn(clientTLS)
	if err != nil {
		t.Fatal(err)
	}
	return cc, upstream.Listener.Addr().String()
}

func shortH2ReadTimeout(t *testing.T, d time.Duration) {
	old := h2StreamReadTimeout
	h2StreamReadTimeout = d
	t.Cleanup(func() { h2StreamReadTimeout = old })
}

// 请求体一直在到达时，上传总耗时超过读期限也不能被掐断。
func TestH2SteadyUploadOutlastsReadTimeout(t *testing.T) {
	shortH2ReadTimeout(t, 300*time.Millisecond)
	cc, authority := h2UploadClient(t)

	pr, pw := io.Pipe()
	const chunks = 20
	go func() {
		for range chunks {
			time.Sleep(60 * time.Millisecond)
			if _, err := pw.Write([]byte(strings.Repeat("x", 100))); err != nil {
				return
			}
		}
		_ = pw.Close()
	}()
	req, _ := http.NewRequest(http.MethodPost, "https://"+authority+"/up", pr)
	start := time.Now()
	resp, err := cc.RoundTrip(req)
	if err != nil {
		t.Fatalf("RoundTrip: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || string(body) != fmt.Sprintf("len=%d", chunks*100) {
		t.Fatalf("status=%d body=%q，期望 200 len=%d", resp.StatusCode, body, chunks*100)
	}
	if elapsed := time.Since(start); elapsed < 3*h2StreamReadTimeout {
		t.Fatalf("上传只用了 %v，没覆盖到读期限之后", elapsed)
	}
}

// 请求体停止到达后，stream 仍在一个读期限左右被放弃。
func TestH2StalledUploadStillTimesOut(t *testing.T) {
	shortH2ReadTimeout(t, 300*time.Millisecond)
	cc, authority := h2UploadClient(t)

	pr, pw := io.Pipe()
	defer pw.Close()
	go func() { _, _ = pw.Write([]byte("partial")) }()
	req, _ := http.NewRequest(http.MethodPost, "https://"+authority+"/stall", pr)
	start := time.Now()
	resp, err := cc.RoundTrip(req)
	if err == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			t.Fatalf("停滞的上传得到 200")
		}
	}
	if elapsed := time.Since(start); elapsed > 4*h2StreamReadTimeout {
		t.Fatalf("停滞 %v 后才放弃，期望在读期限左右", elapsed)
	}
}

type deadlineRecorder struct {
	http.ResponseWriter
	calls int
}

func (d *deadlineRecorder) SetReadDeadline(time.Time) error {
	d.calls++
	return nil
}

// handler 返回后 ResponseWriter 已被回收，转发 goroutine 继续读请求体时不能再续期。
func TestH2RequestBodyNoRenewAfterHandler(t *testing.T) {
	rec := &deadlineRecorder{}
	b := &h2RequestBody{
		ReadCloser: io.NopCloser(strings.NewReader("abcdef")),
		w:          rec,
		renewed:    time.Now().Add(-h2StreamReadTimeout),
	}
	buf := make([]byte, 2)
	if _, err := b.Read(buf); err != nil || rec.calls != 1 {
		t.Fatalf("超过半个期限的读取应续期一次: err=%v calls=%d", err, rec.calls)
	}
	if _, _ = b.Read(buf); rec.calls != 1 {
		t.Fatalf("刚续过期限又续了: calls=%d", rec.calls)
	}
	b.handlerDone()
	b.renewed = time.Now().Add(-h2StreamReadTimeout)
	if _, _ = b.Read(buf); rec.calls != 1 {
		t.Fatalf("handler 返回后仍续期: calls=%d", rec.calls)
	}
}
