// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package http

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"time"

	"github.com/mintfog/sniffy/capture/types"
	"github.com/mintfog/sniffy/internal/flow"
)

// clientResponder 抽象「把处理后的 Flow 写回客户端」,使同一套 flow 管道既能服务
// HTTP/1.x(经 bufio/conn 写 resp.Write),也能服务 HTTP/2(经 http.ResponseWriter)。
//
// 约定:三个方法都只负责「写」,不负责记录 Flow 完成 —— 完成记录(finishFlow)
// 由 runFlowPipeline 统一负责,从而无论走哪条线缆,生命周期都一致。
//   - writeFlowResponse:写回正常 / mock 响应。
//   - writeAbort:写回阻断响应;StatusOnAbort==0 时由实现决定如何「直接中断」
//     (h1 直接关连接,h2 以 RST_STREAM 中断本流)。
//   - writeBadGateway:上游请求失败时写回 502。
type clientResponder interface {
	writeFlowResponse(f *flow.Flow, req *http.Request) error
	writeAbort(d flow.Decision) error
	writeBadGateway() error
	// streamWriter 返回一个把流式响应增量写回客户端的写入器(h1 chunked / h2 ResponseWriter)。
	// ok=false 表示该 responder 不支持流式(则退回缓冲转发)。
	streamWriter() (streamWriter, bool)
	// bodyStreamer 返回一个把大体积 / 媒体响应增量写回客户端的写入器(保留上游帧头形态)。
	// ok=false 表示该 responder 不支持(则退回缓冲转发)。
	bodyStreamer() (bodyStreamer, bool)
	// disableReuse 声明本次响应之后连接不可再复用(如已宣告 Content-Length 却写不满)。
	// h1 据此在响应后关闭连接;h2 每条 stream 独立,实现为空。
	disableReuse()
	// closeAfterResponse 声明本次响应之后整条客户端连接都要断开,须在写响应之前调用。
	// h1 在响应后关闭连接;h2 发 GOAWAY,在途的 stream 收尾后断开。
	closeAfterResponse()
}

// runFlowPipeline 是协议无关的请求处理核心:构造 Flow → 请求插件 →
// 转发 / mock / abort / 断点 → 响应插件 → 经 responder 写回客户端。
//
// 它被 HTTP/1.x 处理器(connResponder)与 HTTP/2 处理器(h2Responder)共用:
// HTTP/2 下每个 stream 都是一次独立调用,共享同一连接但各自一条 Flow,
// 由 http2.Server 的多路复用并发驱动 —— 管道(pipeline.go)以 RWMutex 快照
// 实现,Flow 互不共享,故并发安全。
//
// activePipeline 为 nil(独立测试 / 未装配管道)时按 Continue 处理,退化为纯转发。
func runFlowPipeline(server types.Server, request *http.Request, protocol string, clientAddr, proxyAddr net.Addr, r clientResponder) error {
	// gRPC 双向流:在读取请求体之前接管(否则 BuildRequestFlow 的 io.ReadAll(req.Body)
	// 会在双向/客户端流上死锁)。仅限 h2 —— 双向/客户端流只存在于 h2,且 h2 无原始头序列
	// 可保真,自建出站请求不损失保真度;h1 的 gRPC-web(单向)仍走原有保真转发(经
	// OrderedHeaders 按客户端原始头序列/大小写写线),其服务端流式响应由响应侧中继处理。
	if grpcRequest(request.Header) && request.ProtoMajor == 2 {
		if sw, ok := r.streamWriter(); ok {
			return runGRPCStream(server, request, protocol, clientAddr, proxyAddr, r, sw)
		}
	}

	f, bodyErr := flow.BuildRequestFlow(request, protocol)
	if clientAddr != nil {
		f.Request.ClientIP = clientAddr.String()
	}

	ctx := context.Background()
	if flowSink != nil {
		flowSink.RecordFlowStarted(f)
	}
	asyncResolveProcess(f, clientAddr, proxyAddr)

	// 请求体没读全:转发出去会按截断长度重算 Content-Length,上游将把残缺请求当成完整
	// 请求接受。回 400 并断开 —— 连接的读指针已停在 body 中间,再复用只会把剩余 body
	// 字节当成下一个请求解析。
	if bodyErr != nil {
		server.LogError("读取请求体失败,拒绝转发: %v", bodyErr)
		f.State = flow.StateErrored
		f.Error = flow.ErrTextReadRequestBody + bodyErr.Error()
		finishFlow(f)
		r.disableReuse()
		return r.writeAbort(flow.AbortDecision(http.StatusBadRequest, "incomplete request body"))
	}

	// 请求阶段插件。
	originalURL := f.Request.URL
	reqDecision := flow.ContinueDecision()
	if activePipeline != nil {
		reqDecision = activePipeline.OnRequest(ctx, f)
	}
	switch reqDecision.Kind {
	case flow.Abort:
		f.State = flow.StateBlocked
		finishFlow(f) // 先记录:h2 的 writeAbort 可能以 panic(ErrAbortHandler) 中断本流
		return r.writeAbort(reqDecision)
	case flow.Mock:
		// 客户端发完请求体才读响应，与整段缓冲时的时序一致；连接也因此能接着复用。
		if f.Request.BodyStreamed() {
			_, _ = io.Copy(io.Discard, request.Body)
		}
		f.State = flow.StateMocked
		f.Timing.DurationMs = time.Since(f.Timing.RequestAt).Milliseconds()
		if activePipeline != nil {
			activePipeline.OnResponse(ctx, f) // 让插件 / 抓包看到 mock 响应
		}
		err := r.writeFlowResponse(f, request)
		finishFlow(f)
		return err
	}

	// 继续:把(可能被插件改过的)Flow 应用回 request,修正长度 / 编码,转发上游。
	// 返回值携带「保真头序列」ctx,务必改用它转发。
	request = flow.ApplyRequestToHTTP(f, request)

	// 流式意图(gRPC / Accept: text/event-stream)或大体积意图(Range / Accept 媒体)改用
	// 无总超时的客户端,避免长流与大文件被 10min 总超时强杀。
	client := sharedHttpClient
	budget := client.Timeout
	// 边读边发的请求体在 client.Do 里才从客户端读完，大文件上传可能远超总超时，同样改用无总超时的客户端。
	streamedUpload := f.Request.BodyStreamed()
	var cancelUpstream context.CancelFunc
	var readDeadline time.Time
	if streamingIntent(request) || largeBodyIntent(request) || streamedUpload {
		if budget > 0 && !streamedUpload {
			// 豁免掉的那个总超时,普通响应上还要补回来(见下);从发出请求起算,等响应头的时间也计入。
			readDeadline = time.Now().Add(budget)
		}
		client = sharedStreamClient
		var uctx context.Context
		uctx, cancelUpstream = context.WithCancel(request.Context())
		defer cancelUpstream()
		request = request.WithContext(uctx)
	}
	var resp *http.Response
	// 仅为未改写的入口 URL 返回指南，避免把插件改写后的自转发请求当作入口。
	if protocol == flow.ProtoHTTP && f.Request.URL == originalURL {
		resp = proxyPortalResponse(server, request, proxyAddr, clientAddr, client)
	}
	if resp == nil && isSelfRequest(request, proxyAddr, protocol == flow.ProtoHTTPS) && clientRoutesDirectly(client, request) {
		f.State = flow.StateBlocked
		f.Error = selfRequestReason
		finishFlow(f)
		r.disableReuse()
		return r.writeAbort(flow.AbortDecision(http.StatusLoopDetected, selfRequestReason))
	}
	f.State = flow.StateAwaitingResponse
	var err error
	if resp == nil {
		resp, err = client.Do(request)
	}
	if err != nil {
		server.LogError("请求失败: %v", err)
		f.State = flow.StateErrored
		f.Error = err.Error()
		finishFlow(f)
		noteOriginRejection(server, request, err, r)
		return r.writeBadGateway()
	}
	defer resp.Body.Close()
	// 上传耗时不计入响应的读取预算，从拿到响应头起算。
	if streamedUpload && budget > 0 {
		readDeadline = time.Now().Add(budget)
	}

	// 流式响应(SSE / gRPC 服务端流 / NDJSON 等):改走增量中继,不缓冲 body。
	if kind := detectResponseStream(resp); kind != "" {
		if sw, ok := r.streamWriter(); ok {
			return runResponseStream(server, f, kind, resp, request, r, sw)
		}
		// 检测到流但 responder 不支持流式写回(异常,如裸连接缺失):勿用 io.ReadAll 去缓冲
		// 一个可能无界的流(此处用的是无总超时客户端,会永久阻塞),直接回 502。
		server.LogError("流式响应但无法流式写回 (%s),放弃缓冲并返回 502", kind)
		f.State = flow.StateErrored
		f.Error = "streaming response but responder cannot stream"
		finishFlow(f)
		return r.writeBadGateway()
	}

	// 大体积 / 媒体响应(视频等):边收边发,不把整块 body 读进内存(见 passthrough.go)。
	if shouldPassthroughResponse(request, resp) {
		if bw, ok := r.bodyStreamer(); ok {
			return runPassthroughResponse(server, f, resp, request, r, bw)
		}
	}

	// 走到这里说明上游回的既不是流也不走旁路,body 要整块读进内存。豁免总超时是为了不腰斩
	// 长流与大文件,普通响应不在此列:补回同一份预算,否则一个迟迟不结束的响应会把本
	// goroutine 连同已读的字节永久挂住(无总超时的客户端不会再管它)。
	var bufferBudget *time.Timer
	if !readDeadline.IsZero() {
		bufferBudget = time.AfterFunc(time.Until(readDeadline), cancelUpstream)
		defer bufferBudget.Stop()
	}

	f.Timing.ResponseAt = time.Now()
	readErr := flow.CaptureResponseToFlow(f, resp)
	f.Timing.DurationMs = time.Since(f.Timing.RequestAt).Milliseconds()
	f.State = flow.StateCompleted
	// 超出缓冲上限的响应改走透传，与大文件一样不受读取预算约束；resp.Body 已复位为完整的线上字节，
	// 写不了流式正文时只能整块缓冲。
	if errors.Is(readErr, flow.ErrBodyTooLarge) {
		if bw, ok := r.bodyStreamer(); ok {
			if bufferBudget != nil {
				bufferBudget.Stop()
			}
			return runPassthroughResponse(server, f, resp, request, r, bw)
		}
		readErr = flow.CaptureResponseToFlowLimit(f, resp, 0)
	}
	if readErr != nil {
		// 上游响应体读到一半断了。截断的 body 照发,但绝不能发成一份自洽的完整响应:
		// CaptureResponseToFlow 已标记截断,写回时沿用上游宣告的 Content-Length,让客户端按短读察觉,
		// 并把读错误一路交回 —— h1 据此关连接,h2 复位本 stream(上游是 chunked / h2、
		// 根本没宣告长度时,那是客户端唯一能察觉的信号)。
		f.State = flow.StateErrored
		f.Error = flow.ErrTextResponseIncomplete + readErr.Error()
		r.disableReuse()
		server.LogDebug("响应体读取未尽: %v", readErr)
	}

	// 响应阶段插件。
	respDecision := flow.ContinueDecision()
	if activePipeline != nil {
		respDecision = activePipeline.OnResponse(ctx, f)
	}
	if respDecision.Kind == flow.Abort {
		f.State = flow.StateBlocked
		finishFlow(f)
		return r.writeAbort(respDecision)
	}

	err = r.writeFlowResponse(f, request)
	if err == nil {
		err = readErr
	}
	finishFlow(f)
	return err
}

// finishFlow 记录 flow 完成(容忍 flowSink 为 nil 的独立测试场景)。
func finishFlow(f *flow.Flow) {
	if f.Timing.CompletedAt.IsZero() {
		f.Timing.CompletedAt = time.Now()
	}
	if flowSink != nil {
		flowSink.RecordFlowCompleted(f)
	}
}

// asyncResolveProcess 异步补全进程信息，成功时经 RecordFlowUpdated 推送到 UI，失败时静默跳过。
func asyncResolveProcess(f *flow.Flow, clientAddr, proxyAddr net.Addr) {
	// 异步任务持有派发时的依赖，避免后续重置影响在途解析与更新。
	resolver, sink := processResolver, flowSink
	if resolver == nil || sink == nil || clientAddr == nil {
		return
	}
	go func() {
		if pi := resolver.Resolve(clientAddr, proxyAddr); pi != nil {
			f.SetProcess(pi)
			sink.RecordFlowUpdated(f)
		}
	}()
}

// connResponder 是 HTTP/1.x 的 responder:经处理器持有的 bufio / 裸连接写回。
type connResponder struct {
	p      *Processor
	server types.Server
}

func (c *connResponder) writeFlowResponse(f *flow.Flow, req *http.Request) error {
	return c.p.writeFlowResponse(c.server, f, req)
}

func (c *connResponder) writeAbort(d flow.Decision) error { return c.p.writeAbort(c.server, d) }

func (c *connResponder) writeBadGateway() error {
	c.p.armWriteDeadline(c.server)
	writer := c.p.conn.GetWriter()
	_, _ = writer.WriteString(BadGatewayResponse)
	return writer.Flush()
}

func (c *connResponder) disableReuse() { c.p.closeAfterResponse = true }

func (c *connResponder) closeAfterResponse() { c.p.closeAfterResponse = true }

func (c *connResponder) streamWriter() (streamWriter, bool) {
	conn := c.p.conn.GetConn()
	if conn == nil {
		return nil, false
	}
	return newConnStreamWriter(conn, writeTimeoutOf(c.server)), true
}

func (c *connResponder) bodyStreamer() (bodyStreamer, bool) {
	conn := c.p.conn.GetConn()
	if conn == nil {
		return nil, false
	}
	return newConnBodyStreamer(conn, writeTimeoutOf(c.server)), true
}
