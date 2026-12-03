// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package http

import (
	"fmt"
	"net"
	"net/http"
	"sync/atomic"

	"github.com/mintfog/sniffy/capture/processors/http/websocket"
	"github.com/mintfog/sniffy/capture/types"
	"github.com/mintfog/sniffy/internal/capturescope"
	"github.com/mintfog/sniffy/internal/flow"
)

// captureScope 是当前抓取范围方案的判定快照，nil 为不限范围。每条连接在处理器创建时取一次，切换方案因此只
// 影响此后的新连接。
var captureScope atomic.Pointer[capturescope.Scope]

// SetCaptureScope 下发抓取范围方案的判定快照，nil 表示不限范围。并发安全，只影响此后的新连接。
func SetCaptureScope(s *capturescope.Scope) { captureScope.Store(s) }

// LoadCaptureScope 返回当前的判定快照。
func LoadCaptureScope() *capturescope.Scope { return captureScope.Load() }

// appVerdict 缓存一条连接的应用条件判定结果：所属进程在连接的生命期里不变，查一次就够。
type appVerdict uint8

const (
	appUnknown appVerdict = iota
	appAllowed
	appDenied
)

// inScope 报告这条连接上发往 host 的流量是否在抓取范围内。先比主机白名单，命中了才查应用条件：查所属进程
// 要扫描名单里进程打开的文件，远比字符串比较贵。
func (p *Processor) inScope(server types.Server, host string) bool {
	if p.scope == nil {
		return true
	}
	return p.scope.HostAllows(host) && p.appAllows(server)
}

func (p *Processor) appAllows(server types.Server) bool {
	switch p.app {
	case appAllowed:
		return true
	case appDenied:
		return false
	}
	allowed := true
	if conn := p.conn.GetConn(); conn != nil && p.scope.HasApp() && localClient(conn) {
		var err error
		allowed, err = p.scope.AppAllows(conn.RemoteAddr(), conn.LocalAddr())
		if err != nil {
			server.LogDebug("连接 %s：查找所属进程: %v", conn.RemoteAddr(), err)
		}
	}
	p.app = appDenied
	if allowed {
		p.app = appAllowed
	}
	return allowed
}

// localClient 报告连接是否由本机程序发起。局域网设备查不到所属进程，不受应用条件约束。同机程序连本机任一
// 地址时，内核以目标地址作源地址，故比较连接两端的 IP 即可，不必枚举网卡。
func localClient(conn net.Conn) bool {
	local, ok := conn.LocalAddr().(*net.TCPAddr)
	return ok && portalLocalClient(local, conn.RemoteAddr())
}

// requestInScope 报告 HTTP/1.x 连接上的一个请求是否在抓取范围内。解密连接上的请求沿用连接的判定：解密前已按
// CONNECT 目标或 SNI 判定在范围内，HTTP/1.1 又不做连接合并，Host 与之不符（如经 HTTPDNS 连 IP、Host 写域名）
// 也属于这条连接。其余按请求的主机判定：绝对形式的代理请求取 URL 里的，其余取 Host 头。
func (p *Processor) requestInScope(server types.Server, request *http.Request) bool {
	if p.isHttps {
		return true
	}
	host := request.Host
	if request.URL != nil && request.URL.Host != "" {
		host = request.URL.Host
	}
	return p.inScope(server, host)
}

// setThrottled 打开或关闭客户端连接的网络限速；范围外的流量不限速，与虚拟网卡上不抓的应用一致。
func (p *Processor) setThrottled(on bool) {
	if c, ok := p.conn.GetConn().(interface{ SetThrottled(bool) }); ok {
		c.SetThrottled(on)
	}
}

// serveOutOfScope 原样转发范围外的明文请求：不经插件管道、不记录，也不受网络限速。Upgrade 请求拨号后双向中继，接管整条
// 连接；其余经上游客户端转发，用不设总超时的那个，长轮询与流式响应照常送完。出站请求经 PassthroughRequest
// 整理，走保真转发：头部顺序与大小写不变、不补 User-Agent、逐跳头不外传。请求体不超过保真上限（默认 1 MiB）
// 时先整段读入再发出，超出的部分边读边发（见 forward.Transport）；因此不足上限、要等服务端回话才接着发的
// 请求体会卡住。
func (p *Processor) serveOutOfScope(server types.Server, request *http.Request) error {
	if request.Header.Get("Upgrade") != "" {
		return p.relayUpgrade(server, request)
	}
	p.normalizeRequestURL(request)
	// 同一连接上的请求逐个处理，转发期间关掉限速不会放过后面范围内的请求。
	p.setThrottled(false)
	defer p.setThrottled(true)
	return p.forwardDirect(server, flow.PassthroughRequest(request), sharedStreamClient)
}

// relayUpgrade 把范围外的 Upgrade 请求原样发给目标，再在两端之间双向中继。目标是透明连接的原始目标，
// 否则是请求的主机。请求体不经解析，留在读缓冲里随中继原样送出。
func (p *Processor) relayUpgrade(server types.Server, request *http.Request) error {
	p.normalizeRequestURL(request)
	target := p.originalDst
	if target == "" {
		target = request.URL.Host
		if request.URL.Port() == "" {
			target = net.JoinHostPort(request.URL.Hostname(), "80")
		}
		// 与盲隧道一样只在直连时检查：发给代理端口自身的请求拨回来仍在范围外，会无限自转发。
		if conn := p.conn.GetConn(); conn != nil && tunnelUpstream.Load().For(false) == nil && isSelfRequest(request, conn.LocalAddr(), p.isHttps) {
			p.closeAfterResponse = true
			return p.writeAbort(server, flow.AbortDecision(http.StatusLoopDetected, selfRequestReason))
		}
	}
	origin, err := dialTunnelTarget(target, p.originalDst != "")
	if err != nil {
		return fmt.Errorf("范围外的 Upgrade 请求建立连接失败 %s: %w", target, err)
	}
	if err := websocket.WriteFaithfulHandshake(origin, request); err != nil {
		_ = origin.Close()
		return err
	}
	p.setThrottled(false)
	relay(p.conn.GetConn(), p.conn.GetReader(), origin, origin, halfClosedIdleTimeout)
	types.ReleaseReader(p.conn)
	// 中继接管并关闭了整条连接，读缓冲也已交还：请求循环不能再读下一个请求。
	p.closeAfterResponse = true
	return nil
}
