// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

// Package ownports 记下 Sniffy 自己在监听的 TCP 端口：代理、管理 API 与 MCP 的本机 HTTP 端点。
// 替 AI 助手发出的请求在拨号时避开它们：发往代理端口会自环，发往管理 API 或 MCP 端点时，
// 以会话为蓝本的请求能带上抓到的 token 去改 MCP 自己的设置。
package ownports

import (
	"context"
	"errors"
	"net"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/mintfog/sniffy/internal/flow"
)

// ErrOwnPort 表示拨号的目标是本机上 Sniffy 自己的监听端口。
var ErrOwnPort = errors.New(flow.ErrTextOwnPort)

// ErrOwnToken 表示请求带着 Sniffy 自己的管理 token。
var ErrOwnToken = errors.New(flow.ErrTextOwnToken)

var (
	mu sync.Mutex
	// ports 是端口到监听器个数的计数：同一端口可能 IPv4、IPv6 各监听一次。
	ports = map[int]int{}
)

// Track 登记 ln 监听的端口，返回的监听器关闭时注销。不是 TCP 的监听器原样返回。
func Track(ln net.Listener) net.Listener {
	addr, ok := ln.Addr().(*net.TCPAddr)
	if !ok {
		return ln
	}
	mu.Lock()
	ports[addr.Port]++
	mu.Unlock()
	return &tracked{Listener: ln, port: addr.Port}
}

type tracked struct {
	net.Listener
	port int
	once sync.Once
}

// SetDeadline 转给底层监听器，让 Accept 的超时照常生效；底层不支持时报 ErrNoDeadline。
func (t *tracked) SetDeadline(tm time.Time) error {
	if d, ok := t.Listener.(interface{ SetDeadline(time.Time) error }); ok {
		return d.SetDeadline(tm)
	}
	return os.ErrNoDeadline
}

func (t *tracked) Close() error {
	t.once.Do(func() {
		mu.Lock()
		defer mu.Unlock()
		if ports[t.port]--; ports[t.port] <= 0 {
			delete(ports, t.port)
		}
	})
	return t.Listener.Close()
}

func owned(port int) bool {
	mu.Lock()
	defer mu.Unlock()
	return ports[port] > 0
}

type guardKey struct{}

// WithGuard 标记 ctx 上发出的请求要避开 Sniffy 自己的端口，拨号器见 Guarded 与 Guard。
func WithGuard(ctx context.Context) context.Context {
	return context.WithValue(ctx, guardKey{}, true)
}

// Guarded 报告 ctx 是否经 WithGuard 标记。
func Guarded(ctx context.Context) bool {
	on, _ := ctx.Value(guardKey{}).(bool)
	return on
}

// Check 拒绝本机地址上 Sniffy 正在监听的端口。address 是解析后的 IP:port，
// 本机地址指回环、未指定地址与本机网卡上的地址，覆盖监听 0.0.0.0 的情形。
func Check(address string) error {
	host, portText, err := net.SplitHostPort(address)
	if err != nil {
		return nil
	}
	port, err := strconv.Atoi(portText)
	if err != nil || !owned(port) {
		return nil
	}
	ip := net.ParseIP(host)
	if ip == nil {
		// 没解析成 IP 的地址按本机处理：拒绝比放过一个可能指向自己的名字更稳妥。
		return ErrOwnPort
	}
	if isLocal(ip) {
		return ErrOwnPort
	}
	return nil
}

func isLocal(ip net.IP) bool {
	if ip.IsLoopback() || ip.IsUnspecified() {
		return true
	}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		// 列不出网卡时无法排除，按本机处理。
		return true
	}
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && n.IP.Equal(ip) {
			return true
		}
	}
	return false
}

// Guard 返回 d 的副本，在连接前按 Check 检查实际要连的地址，域名解析结果在别处检查之后变了也绕不过去。
// d 原有的 Control 或 ControlContext 照常执行。
func Guard(d *net.Dialer) *net.Dialer {
	g := *d
	if prev := d.ControlContext; prev != nil {
		g.ControlContext = func(ctx context.Context, network, address string, c syscall.RawConn) error {
			if err := Check(address); err != nil {
				return err
			}
			return prev(ctx, network, address, c)
		}
		return &g
	}
	prev := d.Control
	g.Control = func(network, address string, c syscall.RawConn) error {
		if err := Check(address); err != nil {
			return err
		}
		if prev != nil {
			return prev(network, address, c)
		}
		return nil
	}
	return &g
}

// lookupIPAddr 是 CheckURL 解析域名用的。
var lookupIPAddr = net.DefaultResolver.LookupIPAddr

// SwapLookup 换掉 CheckURL 解析域名的方法，返回换回去的函数。只给测试用：模拟检查之后解析结果变了，
// 看拨号时的检查能不能拦住。
func SwapLookup(lookup func(ctx context.Context, host string) ([]net.IPAddr, error)) (restore func()) {
	prev := lookupIPAddr
	lookupIPAddr = lookup
	return func() { lookupIPAddr = prev }
}

// CheckURL 在发出前检查 URL 的主机与端口，域名按当前解析结果逐个查。拨号时的 Guard 管不到两种情形：
// 复用连接池里已有的连接，以及经上游代理转发。这里补查一次也只按发出前的解析结果，并不完整，
// 防的是带着 token 去提权的那条路由 CheckToken 兜住。解析失败时不拦，交给拨号或上游代理处理。
func CheckURL(ctx context.Context, rawURL string) error {
	u, err := url.Parse(rawURL)
	if err != nil || u.Hostname() == "" {
		return nil
	}
	port := u.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[u.Scheme]
	}
	host := u.Hostname()
	if net.ParseIP(host) != nil {
		return Check(net.JoinHostPort(host, port))
	}
	ips, err := lookupIPAddr(ctx, host)
	if err != nil {
		return nil
	}
	for _, ip := range ips {
		if err := Check(net.JoinHostPort(ip.IP.String(), port)); err != nil {
			return err
		}
	}
	return nil
}

// minSubstringToken 是按子串查 token 的最短长度。用户自己设的短 token 按子串查会误伤普通请求，
// 只查它能用来认证的两处：Authorization 头与 token 查询参数。
const minSubstringToken = 16

// CheckToken 拒绝带着 token 的请求：在 URL（也按解码后的查）、头部或正文里出现都算。端口检查管不到
// 连接池里已有的连接、上游代理与把域名解析成假地址的代理软件；管理 API 与 MCP 端点不带 token 就什么也做不了，
// 不让 token 发出去，经哪条路到了自身端口都无从提权。token 为空时不查。
func CheckToken(token string, r *flow.Request) error {
	if token == "" || r == nil {
		return nil
	}
	if len(token) < minSubstringToken {
		return checkShortToken(token, r)
	}
	parts := []string{r.URL, string(r.Body)}
	if decoded, err := url.QueryUnescape(r.URL); err == nil {
		parts = append(parts, decoded)
	}
	for _, kv := range r.RawHeaders {
		parts = append(parts, kv[1])
	}
	for _, values := range r.Header {
		parts = append(parts, values...)
	}
	for _, p := range parts {
		if strings.Contains(p, token) {
			return ErrOwnToken
		}
	}
	return nil
}

func checkShortToken(token string, r *flow.Request) error {
	bearer := func(v string) bool {
		scheme, value, ok := strings.Cut(strings.TrimSpace(v), " ")
		return ok && strings.EqualFold(scheme, "bearer") && strings.TrimSpace(value) == token
	}
	for _, kv := range r.RawHeaders {
		if strings.EqualFold(kv[0], "authorization") && bearer(kv[1]) {
			return ErrOwnToken
		}
	}
	for name, values := range r.Header {
		if strings.EqualFold(name, "authorization") && slices.ContainsFunc(values, bearer) {
			return ErrOwnToken
		}
	}
	if u, err := url.Parse(r.URL); err == nil && slices.Contains(u.Query()["token"], token) {
		return ErrOwnToken
	}
	return nil
}
