// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package pipeline

import (
	"context"
	"sort"
	"sync"

	"github.com/mintfog/sniffy/internal/flow"
)

// Logger 是 pipeline 需要的最小日志接口。
type Logger interface {
	Debug(msg string, args ...any)
	Error(msg string, args ...any)
}

type nopLogger struct{}

func (nopLogger) Debug(string, ...any) {}
func (nopLogger) Error(string, ...any) {}

// Pipeline 持有所有插件并在 flow 上编排执行,真正应用 Decision。
//
// 钩子分两类:
//   - 插件钩子(reqHooks/...):由 plugin.Manager 注册,热重载时经 Clear() 整体清空再重建。
//   - 核心钩子(coreReq/...):由装配层注册的常驻钩子(如规则引擎),Clear() 不清除,
//     从而不会被插件热重载误删。两类钩子在 snapshot 时按优先级合并。
type Pipeline struct {
	mu          sync.RWMutex
	reqHooks    []RequestHook
	respHooks   []ResponseHook
	wsHooks     []WSHook
	streamHooks []StreamHook
	connHooks   []ConnHook

	coreReq    []RequestHook
	coreResp   []ResponseHook
	coreWS     []WSHook
	coreStream []StreamHook

	bp     *BreakpointManager
	logger Logger
}

// New 创建管道。emit 用于断点/插件事件广播,可为 nil。
func New(emit Emitter, logger Logger) *Pipeline {
	if logger == nil {
		logger = nopLogger{}
	}
	return &Pipeline{
		bp:     NewBreakpointManager(emit),
		logger: logger,
	}
}

// Breakpoints 返回断点管理器。
func (p *Pipeline) Breakpoints() *BreakpointManager { return p.bp }

// Register 把一个插件登记进管道(按其实现的接口分类),并按优先级排序。
func (p *Pipeline) Register(h Hook) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if rh, ok := h.(RequestHook); ok {
		p.reqHooks = append(p.reqHooks, rh)
		sort.SliceStable(p.reqHooks, func(i, j int) bool { return p.reqHooks[i].Priority() < p.reqHooks[j].Priority() })
	}
	if rh, ok := h.(ResponseHook); ok {
		p.respHooks = append(p.respHooks, rh)
		sort.SliceStable(p.respHooks, func(i, j int) bool { return p.respHooks[i].Priority() < p.respHooks[j].Priority() })
	}
	if wh, ok := h.(WSHook); ok {
		p.wsHooks = append(p.wsHooks, wh)
		sort.SliceStable(p.wsHooks, func(i, j int) bool { return p.wsHooks[i].Priority() < p.wsHooks[j].Priority() })
	}
	if sh, ok := h.(StreamHook); ok {
		p.streamHooks = append(p.streamHooks, sh)
		sort.SliceStable(p.streamHooks, func(i, j int) bool { return p.streamHooks[i].Priority() < p.streamHooks[j].Priority() })
	}
	if ch, ok := h.(ConnHook); ok {
		p.connHooks = append(p.connHooks, ch)
		sort.SliceStable(p.connHooks, func(i, j int) bool { return p.connHooks[i].Priority() < p.connHooks[j].Priority() })
	}
}

// RegisterCore 登记一个常驻核心钩子(如规则引擎)。与 Register 不同,
// 核心钩子不受 Clear() 影响,因此插件热重载不会把它清掉。
func (p *Pipeline) RegisterCore(h Hook) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if rh, ok := h.(RequestHook); ok {
		p.coreReq = append(p.coreReq, rh)
	}
	if rh, ok := h.(ResponseHook); ok {
		p.coreResp = append(p.coreResp, rh)
	}
	if wh, ok := h.(WSHook); ok {
		p.coreWS = append(p.coreWS, wh)
	}
	if sh, ok := h.(StreamHook); ok {
		p.coreStream = append(p.coreStream, sh)
	}
}

// Clear 清空所有已注册插件(热重载时使用)。核心钩子(RegisterCore)保留。
func (p *Pipeline) Clear() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.reqHooks = nil
	p.respHooks = nil
	p.wsHooks = nil
	p.streamHooks = nil
	p.connHooks = nil
}

func (p *Pipeline) snapshotReq() []RequestHook {
	p.mu.RLock()
	defer p.mu.RUnlock()
	out := make([]RequestHook, 0, len(p.coreReq)+len(p.reqHooks))
	out = append(out, p.coreReq...)
	out = append(out, p.reqHooks...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].Priority() < out[j].Priority() })
	return out
}

func (p *Pipeline) snapshotResp() []ResponseHook {
	p.mu.RLock()
	defer p.mu.RUnlock()
	out := make([]ResponseHook, 0, len(p.coreResp)+len(p.respHooks))
	out = append(out, p.coreResp...)
	out = append(out, p.respHooks...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].Priority() < out[j].Priority() })
	return out
}

func (p *Pipeline) snapshotWS() []WSHook {
	p.mu.RLock()
	defer p.mu.RUnlock()
	out := make([]WSHook, 0, len(p.coreWS)+len(p.wsHooks))
	out = append(out, p.coreWS...)
	out = append(out, p.wsHooks...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].Priority() < out[j].Priority() })
	return out
}

func (p *Pipeline) snapshotStream() []StreamHook {
	p.mu.RLock()
	defer p.mu.RUnlock()
	out := make([]StreamHook, 0, len(p.coreStream)+len(p.streamHooks))
	out = append(out, p.coreStream...)
	out = append(out, p.streamHooks...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].Priority() < out[j].Priority() })
	return out
}

// OnRequest 依次执行所有请求插件,合并处置;遇到 Abort/Mock 立即短路。
// 断点单独记 pause 不并入 Merge —— 并入会被优先级更高的 Mock 静默吃掉。
func (p *Pipeline) OnRequest(ctx context.Context, f *flow.Flow) flow.Decision {
	decision := flow.ContinueDecision()
	pause := false
	url := ""
	if f.Request != nil {
		url = f.Request.URL
	}
	for _, h := range p.snapshotReq() {
		if !h.Enabled() || !h.Match(url) {
			continue
		}
		d := p.safeReq(ctx, h, f)
		if d.Kind == flow.Breakpoint {
			pause = true
			continue
		}
		decision = flow.Merge(decision, d)
		if decision.Kind == flow.Abort || decision.Kind == flow.Mock {
			break
		}
	}
	return p.maybePause(f, flow.PhaseRequest, url, decision, pause)
}

// OnResponse 同 OnRequest,作用于响应阶段。不短路 Mock:调用方只判 Abort,
// 响应阶段的 mock 靠就地改写 f.Response 实现。
//
// 原样回放的 mock(f.FinalResponse)已是客户端当初收到的结果,跳过钩子,否则改写会叠加;
// 响应断点照常生效。
func (p *Pipeline) OnResponse(ctx context.Context, f *flow.Flow) flow.Decision {
	decision := flow.ContinueDecision()
	pause := false
	url := ""
	if f.Request != nil {
		url = f.Request.URL
	}
	if f.FinalResponse() {
		return p.maybePause(f, flow.PhaseResponse, url, decision, false)
	}
	for _, h := range p.snapshotResp() {
		if !h.Enabled() || !h.Match(url) {
			continue
		}
		d := p.safeResp(ctx, h, f)
		if d.Kind == flow.Breakpoint {
			pause = true
			continue
		}
		decision = flow.Merge(decision, d)
		if decision.Kind == flow.Abort {
			break
		}
	}
	return p.maybePause(f, flow.PhaseResponse, url, decision, pause)
}

// maybePause 在钩子请求断点或断点开关/规则命中时同步挂起 flow(调用方即处理器 goroutine),
// 放行后原样交回 decision,UI 阻断则返回 Abort。Abort 不暂停,以免为注定丢弃的 flow 占用名额。
func (p *Pipeline) maybePause(f *flow.Flow, phase flow.Phase, url string, decision flow.Decision, pause bool) flow.Decision {
	if decision.Kind == flow.Abort {
		return decision
	}
	ruleID := ""
	if !pause {
		var hit bool
		if ruleID, hit = p.bp.breakFor(url, phase); !hit {
			return decision
		}
	}
	if p.bp.pause(f, phase, ruleID) {
		return flow.AbortDecision(0, "aborted at breakpoint")
	}
	return decision
}

// OnWebSocketMessage 依次执行 WS 插件,允许就地修改 m.Data。
func (p *Pipeline) OnWebSocketMessage(ctx context.Context, m *flow.WSMessage) flow.Decision {
	decision := flow.ContinueDecision()
	for _, h := range p.snapshotWS() {
		if !h.Enabled() || !h.Match(m.URL) {
			continue
		}
		func() {
			defer func() {
				if r := recover(); r != nil {
					p.logger.Error("ws 插件 %s panic: %v", h.Name(), r)
				}
			}()
			decision = flow.Merge(decision, h.OnWebSocketMessage(ctx, m))
		}()
		if decision.Kind == flow.Abort {
			return decision
		}
	}
	return decision
}

// OnStreamMessage 依次执行流插件,允许就地修改 m.Data;遇到 Abort 立即短路(终止流)。
func (p *Pipeline) OnStreamMessage(ctx context.Context, m *flow.StreamMessage) flow.Decision {
	decision := flow.ContinueDecision()
	for _, h := range p.snapshotStream() {
		if !h.Enabled() || !h.Match(m.URL) {
			continue
		}
		func() {
			defer func() {
				if r := recover(); r != nil {
					p.logger.Error("stream 插件 %s panic: %v", h.Name(), r)
				}
			}()
			decision = flow.Merge(decision, h.OnStreamMessage(ctx, m))
		}()
		if decision.Kind == flow.Abort {
			return decision
		}
	}
	return decision
}

// safeReq / safeResp 包裹插件调用,recover panic,失败开放为 Continue。
func (p *Pipeline) safeReq(ctx context.Context, h RequestHook, f *flow.Flow) (d flow.Decision) {
	d = flow.ContinueDecision()
	defer func() {
		if r := recover(); r != nil {
			p.logger.Error("请求插件 %s panic: %v", h.Name(), r)
			d = flow.ContinueDecision()
		}
	}()
	recordPluginExecution(h, f, flow.PhaseRequest)
	return h.OnRequest(ctx, f)
}

func (p *Pipeline) safeResp(ctx context.Context, h ResponseHook, f *flow.Flow) (d flow.Decision) {
	d = flow.ContinueDecision()
	defer func() {
		if r := recover(); r != nil {
			p.logger.Error("响应插件 %s panic: %v", h.Name(), r)
			d = flow.ContinueDecision()
		}
	}()
	recordPluginExecution(h, f, flow.PhaseResponse)
	return h.OnResponse(ctx, f)
}

func recordPluginExecution(h Hook, f *flow.Flow, phase flow.Phase) {
	if _, ok := h.(ExecutionRecorder); ok {
		return
	}
	name := h.Name()
	f.Executions = append(f.Executions, flow.Execution{Kind: "plugin", ID: name, Name: name, Phase: phase})
}
