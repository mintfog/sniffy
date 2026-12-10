// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package http

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/mintfog/sniffy/capture/types"
)

// SOCKS5Version 是 SOCKS5 连接的首字节，代理端口据此把连接交给 ServeSOCKS5。
const SOCKS5Version = 0x05

// SOCKS5 协议字段取值，见 RFC 1928（握手与请求）、RFC 1929（用户名/密码认证）。
const (
	socksAuthNone       = 0x00
	socksAuthPassword   = 0x02
	socksAuthNoneUsable = 0xff

	socksPasswordVersion = 0x01

	socksCmdConnect = 0x01

	socksAddrIPv4   = 0x01
	socksAddrDomain = 0x03
	socksAddrIPv6   = 0x04

	socksSucceeded           = 0x00
	socksCommandNotSupported = 0x07
	socksAddrNotSupported    = 0x08
)

// ServeSOCKS5 处理一条以 SOCKS5 握手开头的代理连接，阻塞到连接结束。只支持 CONNECT 命令；监听端开启了
// 代理认证时要求用户名/密码认证，凭据与 HTTP 代理的相同。
//
// 与 HTTP CONNECT 一样，应答成功时还没有连接目标，之后按客户端的首批字节分流，见 serveSOCKSTarget。
func ServeSOCKS5(conn types.Connection) error {
	p := &Processor{conn: conn, scope: captureScope.Load()}
	server, reader, writer := conn.GetServer(), conn.GetReader(), conn.GetWriter()
	p.armReadDeadline(server)
	p.armWriteDeadline(server)
	target, rtt, err := socksHandshake(reader, writer)
	if err != nil {
		return fmt.Errorf("SOCKS5 握手: %w", err)
	}
	if err := writeSOCKSReply(writer, socksSucceeded); err != nil {
		return err
	}
	_ = conn.GetConn().SetDeadline(time.Time{})

	// 隧道里的请求属于已认证的这条连接，与 CONNECT 隧道一样不再要求代理凭据。
	p.proxyTunnel = true
	p.request = &http.Request{Method: http.MethodConnect, Host: target}
	if net.ParseIP(hostOnly(target)) != nil {
		p.dialPin = target
	}
	return p.serveSOCKSTarget(server, reader, rtt)
}

// serveSOCKSTarget 按首批字节分流已应答成功的 SOCKS5 连接：TLS 交给 serveSOCKSTLS，明文 HTTP 进请求循环，
// 其余盲转发到目标。
//
// 要等首批字节到齐才能分流，不能像 CONNECT 隧道那样只看首字节：只支持 SOCKS 的程序常拿它连 SSH、数据库这类
// 服务，其中服务端先说话的协议里客户端不会发首字节，只能靠等待超时认出来。客户端收到应答后才发首批字节，
// 等待时限在 transparentSniffTimeout 之上再加握手时测得的往返时间 rtt，高延迟链路上的 HTTP 才不会被误判。
func (p *Processor) serveSOCKSTarget(server types.Server, reader *bufio.Reader, rtt time.Duration) error {
	target := p.request.Host
	client := p.conn.GetConn()
	_ = client.SetReadDeadline(time.Now().Add(transparentSniffTimeout + rtt))
	first, err := reader.Peek(1)
	switch {
	case errors.Is(err, io.EOF), isTimeout(err):
	case err != nil:
		return err
	case first[0] == TLSHandshakeRecordType && sniffClientHello(reader):
		return p.serveSOCKSTLS(server, reader)
	case sniffHTTPRequest(reader) == sniffedHTTP:
		server.LogDebug("SOCKS5 连接 %s：明文 HTTP", target)
		_ = client.SetReadDeadline(time.Time{})
		return p.handleHttpProtocol(server, reader, p.conn.GetWriter())
	}
	server.LogDebug("SOCKS5 连接 %s：直通转发", target)
	if !p.inScope(server, target) {
		p.setThrottled(false)
	}
	return p.tunnel(target)
}

// serveSOCKSTLS 从 ClientHello 取出域名后决定解密还是盲转发。按 IP 发请求的 SOCKS 客户端（本地解析域名的
// curl --socks5 等）在请求里只给出 IP，抓取与解密范围的判断、签发证书都要用 SNI 里的域名。
func (p *Processor) serveSOCKSTLS(server types.Server, reader *bufio.Reader) error {
	target := p.request.Host
	client := p.conn.GetConn()
	_ = client.SetReadDeadline(time.Now().Add(TLSHandshakeTimeout))
	hello := peekClientHello(client, reader)
	_ = client.SetReadDeadline(time.Time{})

	_, port, _ := net.SplitHostPort(target)
	host := target
	if hello != nil && hello.ServerName != "" {
		host = net.JoinHostPort(strings.ToLower(hello.ServerName), port)
	}
	if !p.inScope(server, host) {
		server.LogDebug("SOCKS5 连接 %s（%s）：不在抓取范围内，直通转发", target, host)
		p.setThrottled(false)
		return p.tunnel(target)
	}
	// 不带 ALPN 的多是 IMAPS、SMTPS、rediss 这类非 HTTP 协议，解密后读不出 HTTP 请求，客户端还未必信任 Sniffy 的
	// 根证书；只在 HTTPS 的默认端口上把它们当作 HTTP 解密。
	httpLike := hello != nil && offersHTTP(hello.SupportedProtos) && (len(hello.SupportedProtos) > 0 || port == "443")
	if !httpLike || !shouldDecrypt(host) {
		server.LogDebug("SOCKS5 连接 %s（%s）：TLS 直通转发", target, host)
		return p.tunnel(target)
	}
	server.LogDebug("SOCKS5 连接 %s（%s）：TLS 解密", target, host)
	p.isHttps = true
	p.request.Host = host
	return p.handleTlsHandshake(server, reader)
}

// socksHandshake 完成方法协商、认证与请求，返回 CONNECT 的目标 host:port，以及从最后一次应答到收到请求头
// 的时长，即客户端的往返时间。请求不被接受时已向客户端写出失败应答。
func socksHandshake(reader *bufio.Reader, writer *bufio.Writer) (target string, rtt time.Duration, err error) {
	var greeting [2]byte // VER NMETHODS，VER 已由调用方按首字节确认
	if _, err := io.ReadFull(reader, greeting[:]); err != nil {
		return "", 0, err
	}
	methods := make([]byte, greeting[1])
	if _, err := io.ReadFull(reader, methods); err != nil {
		return "", 0, err
	}
	auth := listenerProxyAuth.Load()
	method := chooseSOCKSMethod(methods, auth.enabled)
	if _, err := writer.Write([]byte{SOCKS5Version, method}); err != nil {
		return "", 0, err
	}
	if err := writer.Flush(); err != nil {
		return "", 0, err
	}
	switch method {
	case socksAuthNoneUsable:
		return "", 0, fmt.Errorf("客户端提供的认证方式 %v 均不可用", methods)
	case socksAuthPassword:
		if err := socksPasswordAuth(reader, writer, auth); err != nil {
			return "", 0, err
		}
	}
	replied := time.Now()

	var head [4]byte // VER CMD RSV ATYP
	if _, err := io.ReadFull(reader, head[:]); err != nil {
		return "", 0, err
	}
	rtt = time.Since(replied)
	host, err := readSOCKSAddr(reader, head[3])
	if err != nil {
		if errors.Is(err, errSOCKSAddrType) {
			_ = writeSOCKSReply(writer, socksAddrNotSupported)
		}
		return "", 0, err
	}
	var port [2]byte
	if _, err := io.ReadFull(reader, port[:]); err != nil {
		return "", 0, err
	}
	if head[1] != socksCmdConnect {
		_ = writeSOCKSReply(writer, socksCommandNotSupported)
		return "", 0, fmt.Errorf("不支持的命令 %d", head[1])
	}
	return net.JoinHostPort(host, strconv.Itoa(int(binary.BigEndian.Uint16(port[:])))), rtt, nil
}

// chooseSOCKSMethod 从客户端提供的认证方式里选一个。要求认证时只接受用户名/密码；不要求时优先免认证，
// 只提供了用户名/密码的客户端也接纳，凭据不做校验，与 HTTP 代理忽略多余的 Proxy-Authorization 一致。
func chooseSOCKSMethod(offered []byte, authRequired bool) byte {
	var hasNone, hasPassword bool
	for _, m := range offered {
		hasNone = hasNone || m == socksAuthNone
		hasPassword = hasPassword || m == socksAuthPassword
	}
	switch {
	case authRequired && hasPassword:
		return socksAuthPassword
	case authRequired:
		return socksAuthNoneUsable
	case hasNone:
		return socksAuthNone
	case hasPassword:
		return socksAuthPassword
	}
	return socksAuthNoneUsable
}

// socksPasswordAuth 读取 RFC 1929 的用户名与密码并应答。监听端没开认证时一律通过。
func socksPasswordAuth(reader *bufio.Reader, writer *bufio.Writer, auth *proxyAuthConfig) error {
	if _, err := reader.ReadByte(); err != nil { // VER
		return err
	}
	username, err := readSOCKSString(reader)
	if err != nil {
		return err
	}
	password, err := readSOCKSString(reader)
	if err != nil {
		return err
	}
	ok := !auth.enabled || auth.matches(username, password)
	status := byte(0x00)
	if !ok {
		status = 0x01
	}
	if _, err := writer.Write([]byte{socksPasswordVersion, status}); err != nil {
		return err
	}
	if err := writer.Flush(); err != nil {
		return err
	}
	if !ok {
		return errors.New("代理认证失败")
	}
	return nil
}

var errSOCKSAddrType = errors.New("不支持的地址类型")

// readSOCKSAddr 读出请求里的目标地址（不含端口）。
func readSOCKSAddr(reader *bufio.Reader, addrType byte) (string, error) {
	switch addrType {
	case socksAddrIPv4, socksAddrIPv6:
		size := net.IPv4len
		if addrType == socksAddrIPv6 {
			size = net.IPv6len
		}
		ip := make(net.IP, size)
		if _, err := io.ReadFull(reader, ip); err != nil {
			return "", err
		}
		return ip.String(), nil
	case socksAddrDomain:
		return readSOCKSString(reader)
	}
	return "", fmt.Errorf("%w %d", errSOCKSAddrType, addrType)
}

// readSOCKSString 读出一字节长度前缀的字符串。
func readSOCKSString(reader *bufio.Reader) (string, error) {
	n, err := reader.ReadByte()
	if err != nil {
		return "", err
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(reader, buf); err != nil {
		return "", err
	}
	return string(buf), nil
}

// writeSOCKSReply 写出请求的应答。BND.ADDR 与 BND.PORT 填零：应答时还没有连接目标，CONNECT 的客户端也
// 用不到它们。
func writeSOCKSReply(writer *bufio.Writer, reply byte) error {
	if _, err := writer.Write([]byte{SOCKS5Version, reply, 0x00, socksAddrIPv4, 0, 0, 0, 0, 0, 0}); err != nil {
		return err
	}
	return writer.Flush()
}
