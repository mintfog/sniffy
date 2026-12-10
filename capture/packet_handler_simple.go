// Copyright 2025 The f-dong Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package capture

import (
	"errors"
	"fmt"
	"log"
	"net"
	"time"

	httpproc "github.com/mintfog/sniffy/capture/processors/http"
	"github.com/mintfog/sniffy/capture/types"
)

// SimplePacketHandler 新的简化数据包处理器
type SimplePacketHandler struct {
	config types.Config
	logger types.Logger
}

// NewDefaultPacketHandler 创建新的简化数据包处理器
func NewDefaultPacketHandler(config types.Config) *SimplePacketHandler {
	return &SimplePacketHandler{
		config: config,
	}
}

// SetLogger 设置日志器
func (h *SimplePacketHandler) SetLogger(logger types.Logger) {
	h.logger = logger
}

// 实现 types.Server 接口
func (h *SimplePacketHandler) GetConfig() types.Config {
	return h.config
}

func (h *SimplePacketHandler) LogInfo(format string, args ...any) {
	if h.logger != nil {
		h.logger.Info(format, args...)
	} else {
		log.Output(2, fmt.Sprintf("[INFO] "+format, args...))
	}
}

func (h *SimplePacketHandler) LogError(format string, args ...any) {
	if h.logger != nil {
		h.logger.Error(format, args...)
	} else {
		log.Output(2, fmt.Sprintf("[ERROR] "+format, args...))
	}
}

func (h *SimplePacketHandler) LogDebug(format string, args ...any) {
	if h.logger != nil {
		h.logger.Debug(format, args...)
	} else {
		log.Output(2, fmt.Sprintf("[DEBUG] "+format, args...))
	}
}

func (h *SimplePacketHandler) FormatDataPreview(data []byte) string {
	maxLen := 64
	if len(data) > maxLen {
		return fmt.Sprintf("%x... (truncated, total: %d bytes)", data[:maxLen], len(data))
	}
	return fmt.Sprintf("%x", data)
}

// 实现 types.PacketHandler 接口
func (h *SimplePacketHandler) HandleConnection(conn net.Conn, info *types.ConnectionInfo) {
	defer conn.Close()

	// 创建连接抽象
	connection := types.NewConnection(conn, h)
	defer connection.Close()

	// 每连接日志属于热路径,降为 Debug,避免高并发时日志写入拖慢连接处理。
	h.LogDebug("处理新连接: %s -> %s", info.RemoteAddr, info.LocalAddr)

	// 同一端口兼作 HTTP 代理与 SOCKS5 代理，按首字节分流：SOCKS5 的是版本号 5，HTTP 的是方法名的首字母。
	// 两者都不是的连接直接关闭，不必等到读超时。
	first, err := connection.GetReader().Peek(1)
	if err != nil {
		h.LogDebug("连接 %s 未发出数据: %v", info.RemoteAddr, err)
		return
	}
	switch c := first[0]; {
	case c == httpproc.SOCKS5Version:
		err = httpproc.ServeSOCKS5(connection)
	case 'A' <= c && c <= 'Z':
		err = httpproc.New(connection).Process()
	default:
		h.LogDebug("连接 %s 不是 HTTP 或 SOCKS5 代理请求，首字节 0x%02x", info.RemoteAddr, c)
		return
	}
	if err != nil {
		h.LogError("协议处理失败: %v", err)
	}
}

// HandleTransparent 处理一条透明连接，地址约定见 TCPListener.ServeTransparent。接受时取抓取范围快照：满足
// 应用条件的连接与代理入站连接一样套上限速后进抓包链路，嗅探出主机后再按白名单判定；不满足的由
// httpproc.RelayTransparent 原样转发到原始目标，不解密、不记录、不限速。
func (h *SimplePacketHandler) HandleTransparent(conn net.Conn) {
	scope := httpproc.LoadCaptureScope()
	capture, err := scope.AppAllows(conn.RemoteAddr(), conn.LocalAddr())
	if err != nil {
		h.LogDebug("透明连接 %s：查找所属进程: %v", conn.LocalAddr(), err)
	}
	serve := func(c types.Connection) error { return httpproc.ServeTransparent(c, scope) }
	if capture {
		conn = wrapThrottleConn(conn)
	} else {
		h.LogDebug("透明连接 %s：所属应用不在抓取范围内，直通转发", conn.LocalAddr())
		serve = httpproc.RelayTransparent
	}
	connection := types.NewConnection(conn, h)
	defer connection.Close()

	h.LogDebug("处理透明连接: %s -> %s", conn.RemoteAddr(), conn.LocalAddr())
	err = serve(connection)
	var dialErr *httpproc.TunnelDialError
	switch {
	case err == nil:
	case errors.As(err, &dialErr):
		h.LogDebug("透明连接处理失败: %v", err)
	default:
		h.LogError("透明连接处理失败: %v", err)
	}
}

func (h *SimplePacketHandler) HandleError(err error, context string) {
	h.LogError("错误 [%s]: %v", context, err)
}

func (h *SimplePacketHandler) OnConnectionStart(conn net.Conn) error {
	h.LogDebug("连接开始: %s", conn.RemoteAddr())
	return nil
}

func (h *SimplePacketHandler) OnConnectionEnd(conn net.Conn, duration time.Duration) {
	h.LogDebug("连接结束: %s (持续时间: %v)", conn.RemoteAddr(), duration)
}
