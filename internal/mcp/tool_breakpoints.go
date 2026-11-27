// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/net/http/httpguts"

	"github.com/mintfog/sniffy/internal/core"
	"github.com/mintfog/sniffy/internal/flow"
	"github.com/mintfog/sniffy/internal/pipeline"
	"github.com/mintfog/sniffy/internal/service"
)

const (
	defaultBreakpointTTLMinutes = 5
	maxBreakpointTTLMinutes     = 30
)

// 断点的阶段参数。
const (
	phaseRequest  = "request"
	phaseResponse = "response"
	phaseBoth     = "both"
)

// 断点的匹配方式参数，pattern 对应管道里的默认方式。
const (
	matchPattern = "pattern"
	matchPath    = "path"
	matchHost    = "host"
)

// 处置暂停的 flow 的动作。
const (
	actionContinue = "continue"
	actionAbort    = "abort"
	actionExtend   = "extend"
)

var errNoBreakpoints = errors.New("breakpoints are not available in this Sniffy")

// breakpointOwners 记着 MCP 建的断点规则与建它的 socket 会话。socket 上的会话结束时删掉它建的规则、
// 放行规则暂停的 flow；无状态 HTTP 的会话随请求结束，等不到它断开，记为 nil，那里建的规则只靠 TTL 删除。
// 规则删掉后，它暂停的 flow 仍凭这里认定是 MCP 的。任一 MCP 会话都能处置这些 flow，不限建规则的那个。
type breakpointOwners struct {
	mu    sync.Mutex
	rules map[string]*sdk.ServerSession
}

// add 记下新规则，顺带清掉规则已删、也没有暂停 flow 引用的旧记录。在锁里查哪些还在用，
// 免得并发的另一次 add 按旧的名单把刚记下的规则清掉。
func (o *breakpointOwners) add(id string, ss *sdk.ServerSession, bp *pipeline.BreakpointManager) {
	o.mu.Lock()
	defer o.mu.Unlock()
	live := liveBreakpoints(bp)
	if o.rules == nil {
		o.rules = map[string]*sdk.ServerSession{}
	}
	maps.DeleteFunc(o.rules, func(id string, _ *sdk.ServerSession) bool { return !live[id] })
	o.rules[id] = ss
}

func (o *breakpointOwners) owns(id string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	_, ok := o.rules[id]
	return id != "" && ok
}

// detach 返回 ss 建的规则并解除它们与会话的关联，记录本身留着认定暂停中的 flow。
func (o *breakpointOwners) detach(ss *sdk.ServerSession) []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	var ids []string
	for id, owner := range o.rules {
		if owner == ss {
			ids = append(ids, id)
			o.rules[id] = nil
		}
	}
	return ids
}

// endSession 删掉一个 socket 会话建的断点规则，并原样放行这些规则暂停的 flow：
// 客户端断开后没人处置它们，留着只会让应用干等到自动放行。
func (s *Server) endSession(ss *sdk.ServerSession) {
	if s.bp == nil {
		return
	}
	ids := s.bpOwners.detach(ss)
	for _, id := range ids {
		s.bp.DeleteRule(id)
	}
	for _, p := range s.bp.List() {
		if slices.Contains(ids, p.RuleID) {
			_ = s.bp.Resume(p.ID, nil)
		}
	}
}

// socketSession 返回 socket 上的持久会话；无状态 HTTP 的会话每个请求一个，不留引用。
func (s *Server) socketSession(ss *sdk.ServerSession) *sdk.ServerSession {
	if _, ok := s.peers.Load(ss); ok {
		return ss
	}
	return nil
}

func (s *Server) breakpoints() (*pipeline.BreakpointManager, error) {
	if s.bp == nil {
		return nil, errNoBreakpoints
	}
	return s.bp, nil
}

type addBreakpointInput struct {
	URL        string `json:"url" jsonschema:"URL to pause on; with match pattern, * is a wildcard over the whole URL and text without * matches anywhere in the URL"`
	Match      string `json:"match,omitempty" jsonschema:"pattern (default); path: same scheme, host and path, query ignored; host: same scheme and host"`
	Phase      string `json:"phase,omitempty" jsonschema:"pause before the request is sent (request, default), after the response arrives (response), or both"`
	Once       *bool  `json:"once,omitempty" jsonschema:"stop after pausing one flow, default true"`
	TTLMinutes int    `json:"ttlMinutes,omitempty" jsonschema:"delete the breakpoint after this many minutes, default 5, at most 30"`
}

type breakpointRow struct {
	ID      string `json:"id"`
	URL     string `json:"url"`
	Match   string `json:"match"`
	Phase   string `json:"phase"`
	Enabled bool   `json:"enabled"`
	Once    bool   `json:"once,omitempty"`
	// Temporary 的规则只在内存里，到 ExpiresAt 删除。
	Temporary bool      `json:"temporary,omitempty"`
	CreatedBy string    `json:"createdBy,omitempty"`
	ExpiresAt time.Time `json:"expiresAt,omitzero"`
}

type pausedRow struct {
	ID     string `json:"id"`
	Phase  string `json:"phase"`
	Method string `json:"method,omitempty"`
	URL    string `json:"url,omitempty"`
	// BreakpointID 是暂停它的规则，全局开关或插件要求的暂停为空。
	BreakpointID string `json:"breakpointId,omitempty"`
	// ContinuesAt 是没人处置时原样放行的时刻。
	ContinuesAt time.Time `json:"continuesAt"`
}

type addBreakpointOutput struct {
	Breakpoint breakpointRow `json:"breakpoint"`
	Note       string        `json:"note"`
}

type deleteBreakpointInput struct {
	ID string `json:"id" jsonschema:"breakpoint id from add_breakpoint or list_breakpoints"`
}

type deleteBreakpointOutput struct {
	Deleted breakpointRow `json:"deleted"`
}

type listBreakpointsOutput struct {
	Breakpoints []breakpointRow `json:"breakpoints"`
	Paused      []pausedRow     `json:"paused"`
	// PauseAllRequests 与 PauseAllResponses 是用户在 Sniffy 里开的全局开关，不经 MCP 改。
	PauseAllRequests  bool `json:"pauseAllRequests,omitempty"`
	PauseAllResponses bool `json:"pauseAllResponses,omitempty"`
}

type waitBreakpointInput struct {
	BreakpointID   string `json:"breakpointId,omitempty" jsonschema:"only flows paused by this breakpoint"`
	URL            string `json:"url,omitempty" jsonschema:"only flows whose URL contains this text"`
	TimeoutSeconds int    `json:"timeoutSeconds,omitempty" jsonschema:"give up after this many seconds, default 30, at most 120"`
	BodyMaxBytes   int    `json:"bodyMaxBytes,omitempty" jsonschema:"body preview per side in bytes, default 4096, at most 65536"`
}

type requestEditInput struct {
	Method        string            `json:"method,omitempty"`
	URL           string            `json:"url,omitempty" jsonschema:"new URL; Host follows it unless setHeaders sets Host to a different value"`
	SetHeaders    map[string]string `json:"setHeaders,omitempty" jsonschema:"headers to set, replacing every value of the same name"`
	RemoveHeaders []string          `json:"removeHeaders,omitempty"`
	Body          *string           `json:"body,omitempty" jsonschema:"new body text, replacing the whole body"`
}

type responseEditInput struct {
	Status        int               `json:"status,omitempty"`
	SetHeaders    map[string]string `json:"setHeaders,omitempty" jsonschema:"headers to set, replacing every value of the same name"`
	RemoveHeaders []string          `json:"removeHeaders,omitempty"`
	Body          *string           `json:"body,omitempty" jsonschema:"new body text, replacing the whole body"`
}

type resolveBreakpointInput struct {
	ID       string             `json:"id" jsonschema:"paused flow id from wait_for_breakpoint or list_breakpoints"`
	Action   string             `json:"action" jsonschema:"continue sends the flow on, with the edits if given; abort fails it; extend only postpones the automatic continue"`
	Request  *requestEditInput  `json:"request,omitempty" jsonschema:"edits for a flow paused before its request was sent"`
	Response *responseEditInput `json:"response,omitempty" jsonschema:"edits for a flow paused after its response arrived"`
}

type resolveBreakpointOutput struct {
	ID     string `json:"id"`
	Action string `json:"action"`
	// Edited 表示放行时带了编辑。
	Edited bool `json:"edited,omitempty"`
	// ContinuesAt 是续期后原样放行的新时刻。
	ContinuesAt time.Time `json:"continuesAt,omitzero"`
}

var addBreakpointTool = &sdk.Tool{
	Name:  "add_breakpoint",
	Title: "Pause matching traffic at a breakpoint",
	Description: "Add a temporary breakpoint that pauses matching flows so they can be inspected and changed before they go on. " +
		"Call wait_for_breakpoint, trigger the request, then resolve_breakpoint. By default the breakpoint stops after pausing one flow (once) " +
		"and is deleted after 5 minutes; it is never saved, and when this client is connected through the relay it is also deleted when the client disconnects. With phase both, a once breakpoint pauses only the request. " +
		"A paused flow makes the app wait, so prefer rules or plugins for changes that should happen automatically.",
	InputSchema: addBreakpointSchema(),
	Annotations: &sdk.ToolAnnotations{DestructiveHint: new(false), OpenWorldHint: new(false)},
}

var deleteBreakpointTool = &sdk.Tool{
	Name:        "delete_breakpoint",
	Title:       "Delete a breakpoint",
	Description: "Delete a breakpoint that was added through MCP; flows it already paused stay paused. Breakpoints the user set in Sniffy are read-only unless the user allowed MCP to manage all rules and plugins, which covers breakpoints too.",
	InputSchema: mustSchema[deleteBreakpointInput](),
	Annotations: &sdk.ToolAnnotations{DestructiveHint: new(true), IdempotentHint: true, OpenWorldHint: new(false)},
}

var listBreakpointsTool = &sdk.Tool{
	Name:        "list_breakpoints",
	Title:       "List breakpoints and paused flows",
	Description: "List Sniffy's breakpoints, including those the user set, and the flows paused right now with when each continues unedited on its own.",
	InputSchema: mustSchema[struct{}](),
	Annotations: readOnly(),
}

var waitForBreakpointTool = &sdk.Tool{
	Name:  "wait_for_breakpoint",
	Title: "Wait for a flow to pause",
	Description: "Wait until a flow is paused by a breakpoint, or the timeout passes, and show it like get_session with headers in wire order, body previews " +
		"and the time it continues unedited on its own. A flow that is already paused counts. Filter by breakpointId or by text in the URL. " +
		"The app that sent the request is waiting meanwhile and may time out on its own, so resolve it promptly; extend only postpones Sniffy's automatic continue.",
	InputSchema: waitBreakpointSchema(),
	Annotations: readOnly(),
	Meta:        sdk.Meta{"anthropic/maxResultSizeChars": maxBodyOutputChars},
}

var resolveBreakpointTool = &sdk.Tool{
	Name:  "resolve_breakpoint",
	Title: "Continue, abort or extend a paused flow",
	Description: "Decide what happens to a paused flow. continue sends it on, optionally edited: at the request phase the method, URL, headers and body; " +
		"at the response phase the status, headers and body. Headers keep their wire order; setHeaders replaces values and adds new headers at the end. " +
		"Redacted values can't be written back; leave them out to keep the original. abort fails the request, after the user confirms when the client supports it. " +
		"extend postpones the automatic continue by another full period. Flows paused by the user's own breakpoints are read-only unless the user allowed MCP to manage all rules and plugins, which covers breakpoints too.",
	InputSchema: resolveBreakpointSchema(),
	Annotations: &sdk.ToolAnnotations{DestructiveHint: new(true), OpenWorldHint: new(false)},
}

func addBreakpointSchema() *jsonschema.Schema {
	sch := mustSchema[addBreakpointInput]()
	setEnum(sch, "match", matchPattern, matchPath, matchHost)
	setEnum(sch, "phase", phaseRequest, phaseResponse, phaseBoth)
	sch.Properties["ttlMinutes"].Minimum = new(0.0)
	sch.Properties["ttlMinutes"].Maximum = new(float64(maxBreakpointTTLMinutes))
	return sch
}

func waitBreakpointSchema() *jsonschema.Schema {
	sch := mustSchema[waitBreakpointInput]()
	sch.Properties["timeoutSeconds"].Minimum = new(0.0)
	sch.Properties["timeoutSeconds"].Maximum = new(float64(maxWaitSeconds))
	sch.Properties["bodyMaxBytes"].Minimum = new(0.0)
	sch.Properties["bodyMaxBytes"].Maximum = new(float64(service.AgentBodyMaxBytes))
	return sch
}

func resolveBreakpointSchema() *jsonschema.Schema {
	sch := mustSchema[resolveBreakpointInput]()
	setEnum(sch, "action", actionContinue, actionAbort, actionExtend)
	sch.Properties["response"].Properties["status"].Minimum = new(100.0)
	sch.Properties["response"].Properties["status"].Maximum = new(599.0)
	return sch
}

func (in addBreakpointInput) auditSummary(r *service.AgentRedactor) string {
	b, _ := json.Marshal(map[string]any{"url": r.URL(in.URL), "match": in.Match, "phase": in.Phase, "once": in.Once == nil || *in.Once, "ttlMinutes": in.TTLMinutes})
	return string(b)
}

func (in resolveBreakpointInput) auditSummary(r *service.AgentRedactor) string {
	m := map[string]any{"id": in.ID, "action": in.Action}
	if q := in.Request; q != nil {
		m["request"] = editSummary(r, map[string]any{"method": q.Method, "url": r.URL(q.URL)}, q.SetHeaders, q.RemoveHeaders, q.Body)
	}
	if p := in.Response; p != nil {
		m["response"] = editSummary(r, map[string]any{"status": p.Status}, p.SetHeaders, p.RemoveHeaders, p.Body)
	}
	b, _ := json.Marshal(m)
	return string(b)
}

// editSummary 是审计里的一侧编辑：头值按头名脱敏，正文只记长度。
func editSummary(r *service.AgentRedactor, fields map[string]any, set map[string]string, remove []string, body *string) map[string]any {
	maps.DeleteFunc(fields, func(_ string, v any) bool { return v == "" || v == 0 })
	if len(set) > 0 {
		shown := make(map[string]string, len(set))
		for name, v := range set {
			shown[name] = r.Header(name, v)
		}
		fields["setHeaders"] = shown
	}
	if len(remove) > 0 {
		fields["removeHeaders"] = remove
	}
	if body != nil {
		fields["bodyBytes"] = len(*body)
	}
	return fields
}

func (s *Server) addBreakpoint(ctx context.Context, req *sdk.CallToolRequest, in addBreakpointInput) (*sdk.CallToolResult, addBreakpointOutput, error) {
	bp, err := s.breakpoints()
	if err != nil {
		return nil, addBreakpointOutput{}, err
	}
	t, err := in.tempRule()
	if err != nil {
		return nil, addBreakpointOutput{}, err
	}
	t.CreatedBy = createdBy(req)
	rule, err := bp.AddTempRule(t)
	if err != nil {
		return nil, addBreakpointOutput{}, err
	}
	s.bpOwners.add(rule.ID, s.socketSession(req.Session), bp)
	noteObject(ctx, rule.ID)
	note := fmt.Sprintf("Call wait_for_breakpoint with breakpointId %s, then trigger the request. A paused flow continues unedited after %s unless it is resolved or extended.",
		rule.ID, durationWords(bp.Timeout()))
	return nil, addBreakpointOutput{Breakpoint: breakpointRowOf(rule, service.NewAgentRedactor(nil, false)), Note: note}, nil
}

func (in addBreakpointInput) tempRule() (pipeline.TempRule, error) {
	if strings.TrimSpace(in.URL) == "" {
		return pipeline.TempRule{}, errors.New("url is required")
	}
	t := pipeline.TempRule{URL: in.URL, Once: in.Once == nil || *in.Once}
	switch in.Match {
	case "", matchPattern:
	case matchPath:
		t.Match = pipeline.BreakMatchPath
	case matchHost:
		t.Match = pipeline.BreakMatchHost
	default:
		return pipeline.TempRule{}, fmt.Errorf("unknown match %q; use pattern, path or host", in.Match)
	}
	switch in.Phase {
	case "", phaseRequest:
		t.OnRequest = true
	case phaseResponse:
		t.OnResponse = true
	case phaseBoth:
		t.OnRequest, t.OnResponse = true, true
	default:
		return pipeline.TempRule{}, fmt.Errorf("unknown phase %q; use request, response or both", in.Phase)
	}
	minutes := in.TTLMinutes
	if minutes <= 0 {
		minutes = defaultBreakpointTTLMinutes
	}
	if minutes > maxBreakpointTTLMinutes {
		return pipeline.TempRule{}, fmt.Errorf("ttlMinutes is at most %d", maxBreakpointTTLMinutes)
	}
	t.TTL = time.Duration(minutes) * time.Minute
	return t, nil
}

// liveBreakpoints 是仍然存在的规则与暂停中的 flow 引用的规则。
func liveBreakpoints(bp *pipeline.BreakpointManager) map[string]bool {
	live := map[string]bool{}
	for _, r := range bp.ListRules() {
		live[r.ID] = true
	}
	for _, p := range bp.List() {
		live[p.RuleID] = true
	}
	return live
}

func (s *Server) deleteBreakpoint(ctx context.Context, _ *sdk.CallToolRequest, in deleteBreakpointInput) (*sdk.CallToolResult, deleteBreakpointOutput, error) {
	bp, err := s.breakpoints()
	if err != nil {
		return nil, deleteBreakpointOutput{}, err
	}
	rule, ok := bp.RuleByID(in.ID)
	if !ok {
		return nil, deleteBreakpointOutput{}, fmt.Errorf("breakpoint %q not found; it may have expired, and list_breakpoints shows the current ones", in.ID)
	}
	if !s.Access().ManageAll && !service.IsAgentSource(rule.CreatedBy) {
		return nil, deleteBreakpointOutput{}, fmt.Errorf("breakpoint %q was set by the user in Sniffy and is read-only to MCP; the user can allow MCP to manage all rules and plugins in Sniffy's settings, which covers breakpoints too", in.ID)
	}
	if !bp.DeleteRule(in.ID) {
		return nil, deleteBreakpointOutput{}, fmt.Errorf("breakpoint %q not found; it may have expired", in.ID)
	}
	noteObject(ctx, in.ID)
	return nil, deleteBreakpointOutput{Deleted: breakpointRowOf(rule, service.NewAgentRedactor(nil, false))}, nil
}

func (s *Server) listBreakpoints(context.Context, *sdk.CallToolRequest, struct{}) (*sdk.CallToolResult, listBreakpointsOutput, error) {
	bp, err := s.breakpoints()
	if err != nil {
		return nil, listBreakpointsOutput{}, err
	}
	r := service.NewAgentRedactor(nil, false)
	out := listBreakpointsOutput{Breakpoints: []breakpointRow{}, Paused: []pausedRow{}}
	for _, rule := range bp.ListRules() {
		out.Breakpoints = append(out.Breakpoints, breakpointRowOf(rule, r))
	}
	for _, p := range bp.List() {
		out.Paused = append(out.Paused, pausedRowOf(p, r))
	}
	out.PauseAllRequests, out.PauseAllResponses = bp.GlobalBreak()
	return nil, out, nil
}

func breakpointRowOf(rule *pipeline.BreakRule, r *service.AgentRedactor) breakpointRow {
	row := breakpointRow{
		ID: rule.ID, URL: truncate(r.URL(rule.URL), maxURLChars), Match: rule.Match, Enabled: rule.Enabled,
		Once: rule.Once, Temporary: rule.Ephemeral, CreatedBy: rule.CreatedBy, ExpiresAt: rule.ExpiresAt,
	}
	if row.Match == "" {
		row.Match = matchPattern
	}
	switch {
	case rule.OnRequest && rule.OnResponse:
		row.Phase = phaseBoth
	case rule.OnResponse:
		row.Phase = phaseResponse
	default:
		row.Phase = phaseRequest
	}
	return row
}

func pausedRowOf(p *pipeline.BreakpointFlow, r *service.AgentRedactor) pausedRow {
	row := pausedRow{ID: p.ID, Phase: string(p.PausedAt), BreakpointID: p.RuleID, ContinuesAt: p.PausedUntil}
	if q := p.Request; q != nil {
		row.Method, row.URL = truncate(q.Method, maxFieldChars), truncate(r.URL(q.URL), maxURLChars)
	}
	return row
}

func (s *Server) waitForBreakpoint(ctx context.Context, _ *sdk.CallToolRequest, in waitBreakpointInput) (*sdk.CallToolResult, any, error) {
	bp, err := s.breakpoints()
	if err != nil {
		return nil, nil, err
	}
	if in.BreakpointID != "" && !liveBreakpoints(bp)[in.BreakpointID] {
		return nil, nil, fmt.Errorf("breakpoint %q not found; it may have expired, and list_breakpoints shows the current ones", in.BreakpointID)
	}
	timeout := time.Duration(min(max(in.TimeoutSeconds, 0), maxWaitSeconds)) * time.Second
	if in.TimeoutSeconds <= 0 {
		timeout = defaultWaitSeconds * time.Second
	}
	// URL 过滤看的是脱敏后的 URL，与输出一致，凭据不能经它逐字试出来。
	r := service.NewAgentRedactor(nil, false)
	match := func(p *pipeline.BreakpointFlow) bool {
		if in.BreakpointID != "" && p.RuleID != in.BreakpointID {
			return false
		}
		return in.URL == "" || p.Request != nil && strings.Contains(r.URL(p.Request.URL), in.URL)
	}
	p, more := awaitPaused(ctx, s.svc.Bus(), bp, match, timeout)
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if p == nil {
		return textResult(notPausedText(bp, in.BreakpointID, timeout)), nil, nil
	}
	d := s.svc.AgentFlow(p.Flow, service.AgentDetailOptions{BodyMaxBytes: in.BodyMaxBytes})
	limit := maxOutputChars
	if in.BodyMaxBytes > service.AgentBodyDefaultBytes {
		limit = maxBodyOutputChars
	}
	text := renderPaused(p, d, more, time.Now())
	return textResult(fitText(text, limit, "lower bodyMaxBytes")), nil, nil
}

// awaitPaused 等第一个符合条件的暂停 flow，返回它与另外还有几个符合的。只在等待期间订阅事件总线，
// 事件与定时补扫都只是唤醒信号，见 waitRescan。
func awaitPaused(ctx context.Context, bus *core.EventBus, bp *pipeline.BreakpointManager, match func(*pipeline.BreakpointFlow) bool, timeout time.Duration) (*pipeline.BreakpointFlow, int) {
	var events <-chan core.Event
	if bus != nil {
		ch, cancel := bus.Subscribe()
		defer cancel()
		events = ch
	}
	rescan := time.NewTicker(waitRescan)
	defer rescan.Stop()
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for {
		if p, more := firstPaused(bp.List(), match); p != nil {
			return p, more
		}
		select {
		case <-ctx.Done():
			return nil, 0
		case <-deadline.C:
			return nil, 0
		case <-rescan.C:
		case <-events:
			drain(events)
		}
	}
}

// firstPaused 取最早暂停的一个符合条件的 flow。
func firstPaused(list []*pipeline.BreakpointFlow, match func(*pipeline.BreakpointFlow) bool) (*pipeline.BreakpointFlow, int) {
	var first *pipeline.BreakpointFlow
	n := 0
	for _, p := range list {
		if match(p) {
			if first == nil {
				first = p
			}
			n++
		}
	}
	return first, max(n-1, 0)
}

// notPausedText 说明超时时为什么没等到，规则已停用时点明它已用过一次。
func notPausedText(bp *pipeline.BreakpointManager, id string, timeout time.Duration) string {
	text := fmt.Sprintf("No matching flow paused within %s.", durationWords(timeout))
	if rule, ok := bp.RuleByID(id); ok && !rule.Enabled {
		return text + fmt.Sprintf(" Breakpoint %s is disabled: a once breakpoint stops after pausing one flow, and that flow is no longer paused. add_breakpoint adds a new one.", id)
	}
	return text + " Make sure the request goes through Sniffy and matches the breakpoint, then call wait_for_breakpoint again."
}

// renderPaused 写出暂停的阶段、来源与自动放行的时刻，后面是与 get_session 一样的会话详情。
func renderPaused(p *pipeline.BreakpointFlow, d *service.AgentSession, more int, now time.Time) string {
	var b strings.Builder
	where := "before its request was sent"
	if p.PausedAt == flow.PhaseResponse {
		where = "after its response arrived, before the app received it"
	}
	by := "the pause-all switch or a plugin"
	if p.RuleID != "" {
		by = "breakpoint " + p.RuleID
	}
	fmt.Fprintf(&b, "Paused flow %s %s, by %s.\n", p.ID, where, by)
	fmt.Fprintf(&b, "It continues unedited at %s (in %s) unless resolve_breakpoint continues, aborts or extends it.\n",
		p.PausedUntil.UTC().Format(time.RFC3339), durationWords(p.PausedUntil.Sub(now)))
	if more > 0 {
		fmt.Fprintf(&b, "%d more matching flows are paused; list_breakpoints shows them.\n", more)
	}
	b.WriteString("\n")
	b.WriteString(renderSession(d, bodiesInFlight))
	return b.String()
}

// durationWords 把时长写成 4m30s 这样的整秒。
func durationWords(d time.Duration) string {
	return max(d, 0).Round(time.Second).String()
}

func (s *Server) resolveBreakpoint(ctx context.Context, req *sdk.CallToolRequest, in resolveBreakpointInput) (*sdk.CallToolResult, resolveBreakpointOutput, error) {
	bp, err := s.breakpoints()
	if err != nil {
		return nil, resolveBreakpointOutput{}, err
	}
	list := bp.List()
	i := slices.IndexFunc(list, func(p *pipeline.BreakpointFlow) bool { return p.ID == in.ID })
	if i < 0 {
		return nil, resolveBreakpointOutput{}, errNotPaused(in.ID)
	}
	p := list[i]
	if !s.Access().ManageAll && !s.bpOwners.owns(p.RuleID) {
		return nil, resolveBreakpointOutput{}, fmt.Errorf("flow %q was paused by the user's own breakpoint and is read-only to MCP; the user can allow MCP to manage all rules and plugins in Sniffy's settings, which covers breakpoints too", in.ID)
	}
	if in.Action != actionContinue && (in.Request != nil || in.Response != nil) {
		return nil, resolveBreakpointOutput{}, errors.New("edits apply only with action continue")
	}
	out := resolveBreakpointOutput{ID: in.ID, Action: in.Action}
	switch in.Action {
	case actionExtend:
		until, ok := bp.Extend(in.ID)
		if !ok {
			return nil, resolveBreakpointOutput{}, errNotPaused(in.ID)
		}
		out.ContinuesAt = until
	case actionAbort:
		row := pausedRowOf(p, service.NewAgentRedactor(nil, false))
		ask, err := confirm(req, fmt.Sprintf("Abort the paused request %s %s? The app that sent it gets an error.", row.Method, row.URL))
		if ask != nil || err != nil {
			return ask, resolveBreakpointOutput{}, err
		}
		if err := bp.Abort(in.ID); err != nil {
			return nil, resolveBreakpointOutput{}, errNotPaused(in.ID)
		}
	case actionContinue:
		edit, err := in.edit(p)
		if err != nil {
			return nil, resolveBreakpointOutput{}, err
		}
		if err := bp.Resume(in.ID, edit); err != nil {
			if errors.Is(err, pipeline.ErrBreakpointNotFound) {
				return nil, resolveBreakpointOutput{}, errNotPaused(in.ID)
			}
			if errors.Is(err, pipeline.ErrBodylessRelayedStatus) {
				return nil, resolveBreakpointOutput{}, errors.New("this response body is streamed or relayed as is, so its status can't become one without a body (1xx, 204 or 304)")
			}
			return nil, resolveBreakpointOutput{}, fmt.Errorf("sniffy rejected the edit: %v", err)
		}
		out.Edited = edit != nil
	default:
		return nil, resolveBreakpointOutput{}, fmt.Errorf("unknown action %q; use continue, abort or extend", in.Action)
	}
	noteObject(ctx, in.ID)
	return nil, out, nil
}

func errNotPaused(id string) error {
	return fmt.Errorf("flow %q is not paused; it was resolved or continued on its own, and list_breakpoints shows the paused flows", id)
}

// edit 把参数换成管道的编辑。头部按暂停时的线上顺序整份给出：BreakpointEdit 的头部列表会整体替换原有的头。
// 这里先按模型能看懂的英文报错校验一遍，管道的 Validate 之后还会再查。
func (in resolveBreakpointInput) edit(p *pipeline.BreakpointFlow) (*pipeline.BreakpointEdit, error) {
	if in.Request == nil && in.Response == nil {
		return nil, nil
	}
	e := &pipeline.BreakpointEdit{}
	if in.Request != nil {
		if p.PausedAt != flow.PhaseRequest {
			return nil, errors.New("the request was already sent; request edits apply only to flows paused before the request was sent")
		}
		var err error
		if e.Request, err = in.Request.edit(p.RequestHeaders); err != nil {
			return nil, fmt.Errorf("request: %w", err)
		}
	}
	if in.Response != nil {
		if p.PausedAt != flow.PhaseResponse || p.Response == nil {
			return nil, errors.New("the response hasn't arrived; response edits need a breakpoint with phase response or both")
		}
		var err error
		if e.Response, err = in.Response.edit(p.ResponseHeaders); err != nil {
			return nil, fmt.Errorf("response: %w", err)
		}
	}
	return e, nil
}

// methodToken 是 RFC 9110 的 token。
var methodToken = regexp.MustCompile("^[!#$%&'*+.^_`|~0-9A-Za-z-]+$")

func (in *requestEditInput) edit(current [][2]string) (*pipeline.RequestEdit, error) {
	e := &pipeline.RequestEdit{}
	if in.Method != "" {
		if !methodToken.MatchString(in.Method) {
			return nil, fmt.Errorf("method %q is not a valid HTTP method", in.Method)
		}
		e.Method = &in.Method
	}
	if in.URL != "" {
		if err := checkEditURL(in.URL); err != nil {
			return nil, err
		}
		e.URL = &in.URL
	}
	headers, err := editHeaders(current, in.SetHeaders, in.RemoveHeaders)
	if err != nil {
		return nil, err
	}
	e.Headers = headers
	if e.Body, err = checkEditBody(in.Body); err != nil {
		return nil, err
	}
	return e, nil
}

func (in *responseEditInput) edit(current [][2]string) (*pipeline.ResponseEdit, error) {
	e := &pipeline.ResponseEdit{}
	if in.Status != 0 {
		if in.Status < 100 || in.Status > 599 {
			return nil, fmt.Errorf("status %d is outside 100-599", in.Status)
		}
		e.Status = &in.Status
	}
	headers, err := editHeaders(current, in.SetHeaders, in.RemoveHeaders)
	if err != nil {
		return nil, err
	}
	e.Headers = headers
	if e.Body, err = checkEditBody(in.Body); err != nil {
		return nil, err
	}
	return e, nil
}

func checkEditURL(raw string) error {
	if service.HasRedactedValue(raw) {
		return errRedactedValue("url")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return fmt.Errorf("url %q is not an absolute URL with a scheme and a host", truncate(raw, maxFieldChars))
	}
	return nil
}

func checkEditBody(body *string) (*string, error) {
	if body == nil {
		return nil, nil
	}
	if service.HasRedactedValue(*body) {
		return nil, errRedactedValue("body")
	}
	if len(*body) > flow.MaxComposeBodyBytes {
		return nil, fmt.Errorf("body is %s, more than the %s Sniffy accepts", sizeText(int64(len(*body))), sizeText(flow.MaxComposeBodyBytes))
	}
	return body, nil
}

// checkWriteBack 拒绝写回只为展示而改写过的值：脱敏占位、扣下或截断的正文。规则与插件设置整份替换，
// 照抄读到的内容会把这些文字存下，原值就丢了。
func checkWriteBack(what string, values ...any) error {
	for _, v := range values {
		b, err := json.Marshal(v)
		if err == nil && service.HasShownOnlyValue(string(b)) {
			return fmt.Errorf("%s contains a value that Sniffy showed redacted, withheld or cut, which would be stored as that text; give the full value, or leave the field out to keep the original", what)
		}
	}
	return nil
}

func errRedactedValue(what string) error {
	return fmt.Errorf("%s contains a redacted value, which would be sent as the placeholder text; leave the field out to keep the original", what)
}

// editHeaders 在暂停时的头部上设置与删除，返回整份新头部；都没给时返回 nil，保持原样。
// 设置的头替换同名的第一个位置，同名的其余几条删去，原来没有的按名称排序加在末尾。
func editHeaders(current [][2]string, set map[string]string, remove []string) ([][2]string, error) {
	if len(set) == 0 && len(remove) == 0 {
		return nil, nil
	}
	sets := make(map[string]string, len(set))
	for name, v := range set {
		if err := checkHeader(name, v); err != nil {
			return nil, err
		}
		if _, dup := sets[strings.ToLower(name)]; dup {
			return nil, fmt.Errorf("setHeaders names %s twice", name)
		}
		sets[strings.ToLower(name)] = v
	}
	removes := make(map[string]bool, len(remove))
	for _, name := range remove {
		key := strings.ToLower(name)
		switch {
		case !httpguts.ValidHeaderFieldName(name):
			return nil, fmt.Errorf("header name %q is not valid", name)
		case key == "host":
			return nil, errors.New("host can't be removed; change url to send the request elsewhere")
		case hasKey(sets, key):
			return nil, fmt.Errorf("header %s is both set and removed", name)
		}
		removes[key] = true
	}
	out := make([][2]string, 0, len(current)+len(set))
	placed := map[string]bool{}
	for _, kv := range current {
		key := strings.ToLower(kv[0])
		v, isSet := sets[key]
		switch {
		case removes[key] || isSet && placed[key]:
		case isSet:
			out = append(out, [2]string{kv[0], v})
			placed[key] = true
		default:
			out = append(out, kv)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(set)) {
		if !placed[strings.ToLower(name)] {
			out = append(out, [2]string{name, set[name]})
		}
	}
	return out, nil
}

func hasKey(m map[string]string, key string) bool {
	_, ok := m[key]
	return ok
}

func checkHeader(name, value string) error {
	switch {
	case !httpguts.ValidHeaderFieldName(name):
		return fmt.Errorf("header name %q is not valid", name)
	case !httpguts.ValidHeaderFieldValue(value):
		return fmt.Errorf("the value of header %s contains characters HTTP doesn't allow, such as a line break", name)
	case service.HasRedactedValue(value):
		return errRedactedValue("header " + name)
	}
	return nil
}
