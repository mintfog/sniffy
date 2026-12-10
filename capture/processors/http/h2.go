// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package http

import (
	"io"
	"net"
	"net/http"
	"sync"
	"time"

	"golang.org/x/net/http2"

	"github.com/mintfog/sniffy/ca"
	"github.com/mintfog/sniffy/capture/types"
	"github.com/mintfog/sniffy/internal/capturescope"
	"github.com/mintfog/sniffy/internal/flow"
)

// serveHTTP2 在一条已经过 ALPN 协商为 "h2" 的 TLS 连接上驱动 HTTP/2 服务端。
//
// http2.Server.ServeConn 内部完成连接前导(preface)、帧解析、HPACK、流多路复用与
// 流控,并把每个 stream 以普通的 *http.Request / http.ResponseWriter 呈现给 handler,
// 从而复用与 HTTP/1.x 完全相同的 flow 管道(见 flow_pipeline.go)。
//
// 每个 h2 stream 即一条独立 Flow,多个 stream 共享同一连接、由 ServeConn 并发驱动;
// 管道以 RWMutex 快照实现且 Flow 互不共享,故并发安全。ServeConn 阻塞到连接结束才返回。
//
// originalDst 非空表示这是透明连接，值为应用要连的原始目标；dialPin 见 Processor.dialPin；host 是握手时所用的 host:port，
// firstRequest 是从这条连接的读方向解析出的首个请求（见 peekedTLSConn）。
//
// scope 是连接的抓取范围快照：这条连接按握手主机判定在范围内。握手主机是域名时，其上 :authority 在范围外的
// 请求（连接合并）回 421，客户端会为它另开连接、按新的 SNI 判定；握手主机是 IP 时（经 HTTPDNS 连 IP），:authority
// 本就与之不同，请求沿用连接的判定，回 421 只会让客户端连回同一个 IP、再次被拒。
func serveHTTP2(server types.Server, conn net.Conn, originalDst, dialPin, host string, firstRequest *h2FirstRequest, scope *capturescope.Scope) error {
	srv := &http2.Server{
		// h2 是长连接:整连接空闲到点回收以防 goroutine / 连接泄漏(活跃 stream 会刷新该计时)。
		IdleTimeout: TLSConnectionTimeout,
		// 慢速 / 失联的读端会让响应写阻塞在流控窗口上;无法写出时回收连接。
		WriteByteTimeout: TLSConnectionTimeout,
	}
	srv.ServeConn(conn, &http2.ServeConnOpts{
		Handler: &h2Handler{
			server: server, conn: conn, originalDst: originalDst, dialPin: dialPin, host: host, firstRequest: firstRequest,
			scope: scope, byName: net.ParseIP(hostOnly(host)) == nil,
		},
		// h2 分流时清掉了连接级绝对超时(tls.go),这里用 ReadTimeout 给每条流的请求体读取设界,
		// 防止停滞的流(slowloris / 永不半关的客户端流式请求)无限占用 goroutine 与连接。
		// 它从收到请求头起算,读取期间由 h2RequestBody 续期。
		BaseConfig: &http.Server{ReadTimeout: h2StreamReadTimeout},
	})
	return nil
}

// h2Handler 把单个 h2 stream 适配进共享的 flow 管道。
type h2Handler struct {
	server       types.Server
	conn         net.Conn
	originalDst  string
	dialPin      string
	host         string
	firstRequest *h2FirstRequest
	scope        *capturescope.Scope
	// byName 报告 host 是域名，见 serveHTTP2。
	byName bool
}

// ServeHTTP 处理一个 h2 stream:补全 URL 后交给 runFlowPipeline,响应经 h2Responder 写回。
func (h *h2Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// h2 的伪头 :authority/:path 已由 http2 映射到 r.Host / r.URL.Path;
	// 补全 scheme/host 供转发与 UI 展示,并清空 RequestURI(出站请求要求)。
	if r.URL.Scheme == "" {
		r.URL.Scheme = "https"
	}
	if r.URL.Host == "" {
		r.URL.Host = r.Host
	}
	r.RequestURI = ""
	if h.originalDst != "" {
		// 原始目标是应用自己配置的 HTTPS 代理时，发来的是 CONNECT，或者（访问 http:// 网址时）
		// :scheme 不是 https、:authority 也不是握手主机的普通请求。:authority 就是握手主机的
		// 仍发给源站：自己做 TLS 的 gRPC 客户端会带着 :scheme http 直连源站。
		// handler 拿不到 :scheme，取连接上首个请求的；:authority 即 r.Host，逐个请求比较。
		scheme, ok := h.firstRequest.scheme()
		plainViaProxy := ok && scheme != "https" && hostOnly(r.Host) != hostOnly(h.host)
		if r.Method == http.MethodConnect || plainViaProxy {
			// 替应用转发会绕过那台代理。h2 连接没法中途改成原样中继：把主机记入直通名单并
			// 断开，应用重连后即为盲转发。
			h.server.LogDebug("透明连接 %s（%s）：原始目标是 HTTPS 代理，转为盲转发", h.originalDst, h.host)
			mitmBypass.add(h.host, bypassHTTPSProxy, mitmBypassStrikes)
			_ = h.conn.Close()
			return
		}
		r = withOriginalDst(r, true, h.originalDst)
	} else if h.dialPin != "" {
		r = withDialPin(r, true, h.dialPin)
	}

	// iOS 证书魔法域名:与 HTTP/1.x 路径一致地直接返回 .mobileconfig。
	if isCertDomain(r.Host) {
		serveIOSProfileH2(h.server, w)
		return
	}
	if h.byName && !h.scope.HostAllows(r.Host) {
		w.WriteHeader(http.StatusMisdirectedRequest)
		return
	}

	// x/net 的 Body 恒非 nil，有无正文只能看 ContentLength：没有正文时为 0，未声明长度时为 -1。
	if r.ContentLength != 0 {
		body := &h2RequestBody{ReadCloser: r.Body, w: w, renewed: time.Now()}
		defer body.handlerDone()
		r.Body = body
	}

	resp := &h2Responder{w: w}
	if err := runFlowPipeline(h.server, r, flow.ProtoHTTPS, h.conn.RemoteAddr(), h.conn.LocalAddr(), resp); err != nil {
		// 响应头可能已经发出，不能再写错误响应。让 http2 框架只复位当前 stream，
		// 避免把截断的流当作正常 END_STREAM，也不影响同连接上的其它 stream。
		panic(http.ErrAbortHandler)
	}
}

// h2StreamReadTimeout 是 h2 stream 的读期限，续期方式见 h2RequestBody。
var h2StreamReadTimeout = TLSConnectionTimeout

// h2RequestBody 读请求体时续期 stream 的读期限。x/net 的读期限是到点关闭请求体的计时器，不续期就是读完整个
// 请求体的总时限；超出缓冲上限的请求体按上游速度边读边发，慢速的大文件上传会被掐断。
// 续期要经 serve goroutine 中转，故隔半个期限才续一次：两次读取间隔（含客户端停发）超过 (T/2, T] 即放弃 stream。
type h2RequestBody struct {
	io.ReadCloser
	w       http.ResponseWriter
	renewed time.Time

	// 上游提前响应时，转发 goroutine 在 handler 返回后可能还在读请求体；x/net 此时已把 ResponseWriter 的内部状态
	// 置 nil 并放回池，再续期会在转发 goroutine 里空指针 panic，整个进程退出。
	mu   sync.Mutex
	done bool
}

func (b *h2RequestBody) Read(p []byte) (int, error) {
	if now := time.Now(); now.Sub(b.renewed) >= h2StreamReadTimeout/2 {
		b.renewed = now
		b.mu.Lock()
		if !b.done {
			_ = http.NewResponseController(b.w).SetReadDeadline(now.Add(h2StreamReadTimeout))
		}
		b.mu.Unlock()
	}
	return b.ReadCloser.Read(p)
}

func (b *h2RequestBody) handlerDone() {
	b.mu.Lock()
	b.done = true
	b.mu.Unlock()
}

// h2Responder 是 HTTP/2 的 responder:经 stream 的 http.ResponseWriter 写回。
type h2Responder struct {
	w http.ResponseWriter
}

// writeFlowResponse 复用 BuildHTTPResponse 的头部规整(剔除逐跳头 / Content-Encoding、
// 按 identity 重算 Content-Length),但走 ResponseWriter 而非 resp.Write —— 实际线缆
// 协议由 h2 框架决定。响应尾部(gRPC 的 grpc-status 等)在 body 之后以 TrailerPrefix 写出。
func (h *h2Responder) writeFlowResponse(f *flow.Flow, req *http.Request) error {
	resp := flow.BuildHTTPResponse(f, req)

	dst := h.w.Header()
	for k, vs := range resp.Header {
		dst[k] = append([]string(nil), vs...)
	}
	h.w.WriteHeader(resp.StatusCode)

	var err error
	if resp.Body != nil {
		_, err = io.Copy(h.w, resp.Body)
		_ = resp.Body.Close()
	}

	// 写回响应尾部。必须在 body 之后,用 http.TrailerPrefix 让 h2 框架把它们作为
	// 尾部 HEADERS 帧发出,无需在响应头里预先声明 Trailer。
	if f.Response != nil {
		for k, vs := range f.Response.Trailer {
			for _, v := range vs {
				dst.Add(http.TrailerPrefix+k, v)
			}
		}
	}
	return err
}

// writeAbort 写回阻断响应。StatusOnAbort==0 表示「直接中断」:h2 无逐流关连接语义,
// 以 panic(http.ErrAbortHandler) 让 http2 框架对本 stream 发 RST_STREAM。
func (h *h2Responder) writeAbort(d flow.Decision) error {
	if d.StatusOnAbort == 0 {
		panic(http.ErrAbortHandler)
	}
	http.Error(h.w, d.Reason, d.StatusOnAbort)
	return http.NewResponseController(h.w).Flush()
}

func (h *h2Responder) writeBadGateway() error {
	http.Error(h.w, "502 Bad Gateway", http.StatusBadGateway)
	return http.NewResponseController(h.w).Flush()
}

// disableReuse 对 h2 无意义:每条 stream 独立,截断由框架以 RST_STREAM 告知客户端,
// 不牵连同一连接上的其它 stream。
func (h *h2Responder) disableReuse() {}

// closeAfterResponse 借 http2 服务端对响应头 Connection: close 的约定触发 GOAWAY,这个头不会
// 写上线。
func (h *h2Responder) closeAfterResponse() { h.w.Header().Set("Connection", "close") }

func (h *h2Responder) streamWriter() (streamWriter, bool) {
	return newH2StreamWriter(h.w), true
}

func (h *h2Responder) bodyStreamer() (bodyStreamer, bool) {
	return newH2BodyStreamer(h.w), true
}

// serveIOSProfileH2 经 ResponseWriter 返回 iOS 证书描述文件(.mobileconfig)。
func serveIOSProfileH2(server types.Server, w http.ResponseWriter) {
	server.LogDebug("拦截 %s(h2),返回 iOS 证书描述文件", certMagicDomain)
	c := currentCA()
	if c == nil || c.GetCA() == nil {
		http.Error(w, "", http.StatusServiceUnavailable)
		return
	}
	profile := ca.Mobileconfig(c.GetCA())
	w.Header().Set("Content-Type", "application/x-apple-aspen-config")
	w.Header().Set("Content-Disposition", "attachment; filename=sniffy.mobileconfig")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(profile)
}
