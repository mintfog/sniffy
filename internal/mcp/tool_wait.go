// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package mcp

import (
	"context"
	"fmt"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mintfog/sniffy/internal/core"
	"github.com/mintfog/sniffy/internal/service"
)

const (
	defaultWaitSeconds = 30
	maxWaitSeconds     = 120
	maxWaitCount       = 100
)

// waitRescan 是等待期间的定时补扫间隔：事件总线对慢订阅者会丢事件，事件只用来提前唤醒。
var waitRescan = 500 * time.Millisecond

type waitInput struct {
	filterInput
	Count          int  `json:"count,omitempty" jsonschema:"new matching sessions to wait for, default 1, at most 100"`
	TimeoutSeconds int  `json:"timeoutSeconds,omitempty" jsonschema:"give up after this many seconds, default 30, at most 120"`
	IncludePending bool `json:"includePending,omitempty" jsonschema:"also count sessions still in progress; by default a session counts once it has finished"`
}

type waitOutput struct {
	Sessions    []service.SessionRow        `json:"sessions,omitzero"`
	Connections []service.MessageSessionRow `json:"connections,omitzero"`
	// TimedOut 表示超时时还没等到 count 条。
	TimedOut bool   `json:"timedOut,omitempty"`
	Note     string `json:"note,omitempty"`
}

var waitForSessionsTool = &sdk.Tool{
	Name:  "wait_for_sessions",
	Title: "Wait for new captured sessions",
	Description: "Wait until count new sessions that match the conditions and filters have been captured, or the timeout passes, and return them as search_sessions rows. " +
		"Only sessions that appear after the call starts count, and by default only once they have finished. " +
		"Call it, then run the command or trigger the action in the app, to see what it sent; it returns early with what it has on timeout.",
	InputSchema: waitInputSchema(),
	Annotations: readOnly(),
}

func waitInputSchema() *jsonschema.Schema {
	sch := mustSchema[waitInput]()
	setFilterSchema(sch)
	sch.Properties["count"].Minimum = new(0.0)
	sch.Properties["count"].Maximum = new(float64(maxWaitCount))
	sch.Properties["timeoutSeconds"].Minimum = new(0.0)
	sch.Properties["timeoutSeconds"].Maximum = new(float64(maxWaitSeconds))
	return sch
}

func (s *Server) waitForSessions(ctx context.Context, req *sdk.CallToolRequest, in waitInput) (*sdk.CallToolResult, waitOutput, error) {
	if err := in.resolveWS(); err != nil {
		return nil, waitOutput{}, err
	}
	q, err := in.query()
	if err != nil {
		return nil, waitOutput{}, err
	}
	count := min(max(in.Count, 1), maxWaitCount)
	timeout := time.Duration(min(max(in.TimeoutSeconds, 0), maxWaitSeconds)) * time.Second
	if in.TimeoutSeconds <= 0 {
		timeout = defaultWaitSeconds * time.Second
	}
	watch, err := s.svc.WatchSessions(in.Kind, q, in.IncludePending)
	if err != nil {
		return nil, waitOutput{}, err
	}
	w := &waiter{watch: watch, count: count, progress: progressReporter(ctx, req, count)}
	if searchesBodies(q) {
		w.heavy = s.acquireHeavy
	}
	w.run(ctx, s.svc.Bus(), timeout)
	if err := ctx.Err(); err != nil {
		return nil, waitOutput{}, err
	}
	return nil, w.output(), nil
}

// waiter 在等待期间累计新会话。
type waiter struct {
	watch    *service.SessionWatch
	count    int
	progress func(found int)
	// heavy 不为空时每次扫描先占一个重型名额：条件里有正文搜索。
	heavy func(context.Context) (release func(), err error)
	out   waitOutput
}

func (w *waiter) found() int { return len(w.out.Sessions) + len(w.out.Connections) }

// run 只在等待期间订阅事件总线。事件与定时补扫都只是唤醒信号，醒来后扫描开始等待之后才出现的会话。
// 到时限后再扫最后一次，等重型名额最多一个补扫间隔。
func (w *waiter) run(ctx context.Context, bus *core.EventBus, timeout time.Duration) {
	var events <-chan core.Event
	if bus != nil {
		ch, cancel := bus.Subscribe()
		defer cancel()
		events = ch
	}
	rescan := time.NewTicker(waitRescan)
	defer rescan.Stop()
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	for !w.poll(waitCtx) {
		select {
		case <-ctx.Done():
			return
		case <-waitCtx.Done():
			lastCtx, cancel := context.WithTimeout(ctx, waitRescan)
			defer cancel()
			w.out.TimedOut = !w.poll(lastCtx)
			return
		case <-rescan.C:
		case <-events:
			drain(events)
		}
	}
}

// drain 取走已经排队的事件，一批事件只触发一次扫描。
func drain(events <-chan core.Event) {
	for {
		select {
		case _, ok := <-events:
			if !ok {
				return
			}
		default:
			return
		}
	}
}

// poll 扫描一次新会话，返回是否已经等够。ctx 结束前没等到重型名额时跳过这次扫描。
func (w *waiter) poll(ctx context.Context) bool {
	if w.heavy != nil {
		release, err := w.heavy(ctx)
		if err != nil {
			return false
		}
		defer release()
	}
	sessions, conns := w.watch.Poll()
	if len(sessions)+len(conns) == 0 {
		return w.found() >= w.count
	}
	w.out.Sessions = append(w.out.Sessions, sessions...)
	w.out.Connections = append(w.out.Connections, conns...)
	w.progress(w.found())
	return w.found() >= w.count
}

func (w *waiter) output() waitOutput {
	out := w.out
	r := service.NewAgentRedactor(nil, false)
	for i := range out.Sessions {
		clipSessionRow(&out.Sessions[i], r)
	}
	for i := range out.Connections {
		clipMessageRow(&out.Connections[i], r)
	}
	if n := rowsWithin(out.Sessions, maxOutputChars-pageOverhead); n < len(out.Sessions) {
		out.Note = fmt.Sprintf("showing %d of %d new sessions to stay within the output limit; search_sessions lists the rest", n, len(out.Sessions))
		out.Sessions = out.Sessions[:n]
	}
	if n := rowsWithin(out.Connections, maxOutputChars-pageOverhead); n < len(out.Connections) {
		out.Note = fmt.Sprintf("showing %d of %d new connections to stay within the output limit; search_sessions lists the rest", n, len(out.Connections))
		out.Connections = out.Connections[:n]
	}
	return out
}

// progressReporter 在客户端带了 progressToken 时，每等到一条会话发一次进度通知。
func progressReporter(ctx context.Context, req *sdk.CallToolRequest, total int) func(int) {
	if req == nil || req.Session == nil || req.Params == nil || req.Params.GetProgressToken() == nil {
		return func(int) {}
	}
	token := req.Params.GetProgressToken()
	return func(found int) {
		req.Session.NotifyProgress(ctx, &sdk.ProgressNotificationParams{
			ProgressToken: token, Progress: float64(found), Total: float64(total),
			Message: fmt.Sprintf("%d of %d new sessions", found, total),
		})
	}
}
