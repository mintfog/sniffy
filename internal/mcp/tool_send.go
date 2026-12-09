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
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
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
	defaultSendSeconds = 30
	maxSendSeconds     = 60
	// sseShownMessages 是流式响应在结果里列出的消息数，其余的由 get_messages 翻页。
	sseShownMessages = 20
)

var errNoSender = errors.New("sending requests is not available in this Sniffy")

type headerInput struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type sendRequestInput struct {
	FromSession string        `json:"fromSession,omitempty" jsonschema:"captured HTTP session to resend; its method, URL, headers in wire order and body are taken from Sniffy's store with credentials intact, so redacted values never need writing back"`
	Method      string        `json:"method,omitempty" jsonschema:"HTTP method, default GET, or the session's with fromSession"`
	URL         string        `json:"url,omitempty" jsonschema:"absolute http or https URL; with fromSession it replaces the session's URL, and Host follows it unless setHeaders sets Host"`
	Headers     []headerInput `json:"headers,omitempty" jsonschema:"headers in wire order; not with fromSession, which uses setHeaders and removeHeaders instead"`
	Body        *string       `json:"body,omitempty" jsonschema:"body text; with fromSession it replaces the session's body"`

	SetHeaders    map[string]string `json:"setHeaders,omitempty" jsonschema:"headers to set, replacing every value of the same name"`
	RemoveHeaders []string          `json:"removeHeaders,omitempty"`
	SetQuery      map[string]string `json:"setQuery,omitempty" jsonschema:"query parameters to set, replacing every value of the same name; the rest of the query is kept as it is"`
	RemoveQuery   []string          `json:"removeQuery,omitempty"`

	ViaPipeline    *bool `json:"viaPipeline,omitempty" jsonschema:"run Sniffy's rules, plugins and breakpoints on it, default true"`
	TimeoutSeconds int   `json:"timeoutSeconds,omitempty" jsonschema:"wait at most this many seconds for the response, default 30, at most 60"`
	BodyMaxBytes   int   `json:"bodyMaxBytes,omitempty" jsonschema:"response body preview in bytes, default 4096, at most 65536"`
}

var sendRequestTool = &sdk.Tool{
	Name:  "send_request",
	Title: "Send an HTTP request",
	Description: "Send an HTTP request through Sniffy and wait for the response, which is recorded as a new session and shown like get_session. " +
		"Give method, url, headers and body, or resend a captured session with fromSession: its headers and body, credentials included, come from Sniffy's store " +
		"and can be changed with setHeaders, removeHeaders, setQuery, removeQuery, url and body. Redacted values can't be written back. " +
		"Rules, plugins and breakpoints apply unless viaPipeline is false; if a breakpoint set in Sniffy pauses it, the paused flow is returned at once and the user continues or aborts it in Sniffy. " +
		"An event stream is summarized when it ends; one still open at the timeout is closed and summarized with what arrived. " +
		"Requests other than GET, HEAD and OPTIONS ask the user first when the client supports it. " +
		"A session resent to another server always asks first, since its credentials would go there, and isn't sent when the client can't ask. " +
		"Sniffy's own listening ports can't be reached.",
	InputSchema: sendRequestSchema(),
	Annotations: &sdk.ToolAnnotations{DestructiveHint: new(true), OpenWorldHint: new(true)},
	Meta:        sdk.Meta{"anthropic/maxResultSizeChars": maxBodyOutputChars},
}

func sendRequestSchema() *jsonschema.Schema {
	sch := mustSchema[sendRequestInput]()
	sch.Properties["timeoutSeconds"].Minimum = new(0.0)
	sch.Properties["timeoutSeconds"].Maximum = new(float64(maxSendSeconds))
	sch.Properties["bodyMaxBytes"].Minimum = new(0.0)
	sch.Properties["bodyMaxBytes"].Maximum = new(float64(service.AgentBodyMaxBytes))
	return sch
}

// auditSummary 只记头名、查询参数名与正文长度，头值按头名脱敏。
func (in sendRequestInput) auditSummary(r *service.AgentRedactor) string {
	m := map[string]any{"fromSession": in.FromSession, "method": in.Method, "url": r.URL(in.URL)}
	maps.DeleteFunc(m, func(_ string, v any) bool { return v == "" })
	if len(in.Headers) > 0 {
		names := make([]string, len(in.Headers))
		for i, h := range in.Headers {
			names[i] = h.Name
		}
		m["headers"] = names
	}
	if len(in.SetHeaders) > 0 {
		shown := make(map[string]string, len(in.SetHeaders))
		for name, v := range in.SetHeaders {
			shown[name] = r.Header(name, v)
		}
		m["setHeaders"] = shown
	}
	if len(in.RemoveHeaders) > 0 {
		m["removeHeaders"] = in.RemoveHeaders
	}
	if in.Body != nil {
		m["bodyBytes"] = len(*in.Body)
	}
	if len(in.SetQuery) > 0 {
		m["setQuery"] = slices.Sorted(maps.Keys(in.SetQuery))
	}
	if len(in.RemoveQuery) > 0 {
		m["removeQuery"] = in.RemoveQuery
	}
	if in.ViaPipeline != nil {
		m["viaPipeline"] = *in.ViaPipeline
	}
	b, _ := json.Marshal(m)
	return string(b)
}

func (s *Server) sendRequest(ctx context.Context, req *sdk.CallToolRequest, in sendRequestInput) (*sdk.CallToolResult, any, error) {
	if s.send == nil {
		return nil, nil, errNoSender
	}
	spec, movedFrom, err := s.requestSpec(in)
	if err != nil {
		return nil, nil, err
	}
	if ask, err := confirmSend(req, spec, movedFrom); ask != nil || err != nil {
		return ask, nil, err
	}
	spec.SentBy = createdBy(req)

	timeout := time.Duration(min(max(in.TimeoutSeconds, 0), maxSendSeconds)) * time.Second
	if in.TimeoutSeconds <= 0 {
		timeout = defaultSendSeconds * time.Second
	}
	// 先订阅再发送，发出后立刻完成的请求也能唤醒等待。
	var events <-chan core.Event
	if bus := s.svc.Bus(); bus != nil {
		ch, cancel := bus.Subscribe()
		defer cancel()
		events = ch
	}
	id, err := s.send(spec)
	if err != nil {
		return nil, nil, fmt.Errorf("sniffy couldn't send the request: %v", err)
	}
	noteObject(ctx, id)
	paused := s.awaitSent(ctx, events, id, timeout)
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	closed := paused == nil && s.closeOpenStream(id)
	limit := maxOutputChars
	if in.BodyMaxBytes > service.AgentBodyDefaultBytes {
		limit = maxBodyOutputChars
	}
	text, err := s.sentText(id, paused, closed, in.BodyMaxBytes, timeout)
	if err != nil {
		return nil, nil, err
	}
	return textResult(fitText(text, limit, "lower bodyMaxBytes, or read the body with read_body")), nil, nil
}

// confirmSend 在发出前问用户：会改服务器数据的方法要问；会话蓝本换到别的源时，抓到的凭据会发给新的源，
// 不论方法都要问，客户端没法确认时不发。movedFrom 是蓝本原来的源，没换时为空。
func confirmSend(req *sdk.CallToolRequest, spec flow.RequestSpec, movedFrom string) (*sdk.CallToolResult, error) {
	target := service.NewAgentRedactor(nil, false).URL(spec.URL)
	if movedFrom != "" {
		msg := fmt.Sprintf("Send %s %s with the credentials captured for %s? They go to a different server than the one they came from.", spec.Method, target, movedFrom)
		if !safeMethod(spec.Method) {
			msg += " It may also change data there."
		}
		return confirmRequired(req, msg, fmt.Errorf("sending the credentials captured for %s to another server needs the user's confirmation, which this client can't show; "+
			"nothing was sent. Resend to the session's own server, or build the request with url and headers", movedFrom))
	}
	if safeMethod(spec.Method) {
		return nil, nil
	}
	return confirm(req, fmt.Sprintf("Send %s %s? It goes to the real server and may change data there.", spec.Method, target))
}

func safeMethod(m string) bool {
	return m == http.MethodGet || m == http.MethodHead || m == http.MethodOptions
}

// requestSpec 把参数换成构造器的请求。以会话为蓝本时头部与正文取存储里的原文，覆盖项叠加在上面；
// url 把它换到别的源时，movedFrom 是原来的源。
func (s *Server) requestSpec(in sendRequestInput) (spec flow.RequestSpec, movedFrom string, err error) {
	spec = flow.RequestSpec{Method: http.MethodGet, ViaPipeline: in.ViaPipeline == nil || *in.ViaPipeline}
	var headers [][2]string
	var blueprint string
	if in.FromSession != "" {
		if len(in.Headers) > 0 {
			return spec, "", errors.New("headers can't be combined with fromSession; change the session's headers with setHeaders and removeHeaders")
		}
		f, r, ok := s.svc.SessionRequest(in.FromSession)
		if !ok {
			return spec, "", fmt.Errorf("HTTP session %q not found; it may have been evicted, and search_sessions lists the current ones", in.FromSession)
		}
		if r.BodyStreamed() && in.Body == nil {
			return spec, "", errors.New("this session's request body was streamed through without being kept, so it can't be resent as captured; " +
				"give body to send a replacement")
		}
		spec.FromID = f.ID
		spec.Method, spec.URL, spec.Body = r.Method, r.URL, string(r.Body)
		blueprint = r.URL
		headers = flow.OrderedRequestHeaders(r)
	}
	for _, h := range in.Headers {
		if err := checkHeader(h.Name, h.Value); err != nil {
			return spec, "", err
		}
		headers = append(headers, [2]string{h.Name, h.Value})
	}
	if in.Method != "" {
		if !methodToken.MatchString(in.Method) {
			return spec, "", fmt.Errorf("method %q is not a valid HTTP method", in.Method)
		}
		spec.Method = strings.ToUpper(in.Method)
	}
	if in.URL != "" {
		spec.URL = in.URL
	}
	if spec.URL == "" {
		return spec, "", errors.New("give url, or fromSession to resend a captured session")
	}
	u, err := sendURL(spec.URL, in.SetQuery, in.RemoveQuery)
	if err != nil {
		return spec, "", err
	}
	spec.URL = u.String()
	if edited, err := editHeaders(headers, in.SetHeaders, in.RemoveHeaders); err != nil {
		return spec, "", err
	} else if edited != nil {
		headers = edited
	}
	// 自己给出的头部原样发；会话蓝本里的 Host 是原目标的，换了 URL 就跟着换。
	if in.FromSession != "" && in.URL != "" && !hasHeader(in.SetHeaders, "host") {
		headers = setHost(headers, u.Host)
	}
	if in.FromSession != "" && in.URL != "" {
		if was, _ := url.Parse(blueprint); was == nil || origin(was) != origin(u) {
			movedFrom = service.NewAgentRedactor(nil, false).URL(originURL(was))
		}
	}
	spec.Headers = headers
	if in.Body != nil {
		body, err := checkEditBody(in.Body)
		if err != nil {
			return spec, "", err
		}
		spec.Body = *body
	}
	return spec, movedFrom, nil
}

// sendURL 校验目标并改动查询参数。
func sendURL(raw string, set map[string]string, remove []string) (*url.URL, error) {
	if err := checkEditURL(raw); err != nil {
		return nil, err
	}
	u, _ := url.Parse(raw)
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("url scheme %q isn't supported; send_request sends http and https", u.Scheme)
	}
	query, err := editQuery(u.RawQuery, set, remove)
	if err != nil {
		return nil, err
	}
	u.RawQuery = query
	return u, nil
}

// editQuery 按原文改查询串，没改到的参数保持原来的顺序与编码，签名之类依赖原文的参数不受影响。
// 设置的参数替换同名的第一个位置，同名的其余几个删去，原来没有的按名称排序加在末尾。
func editQuery(raw string, set map[string]string, remove []string) (string, error) {
	if len(set) == 0 && len(remove) == 0 {
		return raw, nil
	}
	for name, v := range set {
		if service.HasRedactedValue(name) || service.HasRedactedValue(v) {
			return "", errRedactedValue("query parameter " + name)
		}
	}
	removes := make(map[string]bool, len(remove))
	for _, name := range remove {
		if _, both := set[name]; both {
			return "", fmt.Errorf("query parameter %s is both set and removed", name)
		}
		removes[name] = true
	}
	var parts []string
	placed := map[string]bool{}
	for _, part := range strings.Split(raw, "&") {
		if part == "" {
			continue
		}
		key, _, _ := strings.Cut(part, "=")
		if k, err := url.QueryUnescape(key); err == nil {
			key = k
		}
		v, isSet := set[key]
		switch {
		case removes[key] || isSet && placed[key]:
		case isSet:
			parts = append(parts, url.QueryEscape(key)+"="+url.QueryEscape(v))
			placed[key] = true
		default:
			parts = append(parts, part)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(set)) {
		if !placed[name] {
			parts = append(parts, url.QueryEscape(name)+"="+url.QueryEscape(set[name]))
		}
	}
	return strings.Join(parts, "&"), nil
}

func hasHeader(set map[string]string, lowerName string) bool {
	for name := range set {
		if strings.EqualFold(name, lowerName) {
			return true
		}
	}
	return false
}

// origin 是浏览器意义上的源：协议、主机与端口，省略的默认端口补上。
func origin(u *url.URL) string {
	port := u.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[u.Scheme]
	}
	return u.Scheme + "://" + strings.ToLower(u.Hostname()) + ":" + port
}

// originURL 是只含协议与主机的 URL，用来在确认文字里指出源。
func originURL(u *url.URL) string {
	if u == nil {
		return "an unparsable URL"
	}
	return (&url.URL{Scheme: u.Scheme, Host: u.Host}).String()
}

// setHost 让已有的 Host 行跟着新目标；没有 Host 行时构造器按 URL 补。
func setHost(headers [][2]string, host string) [][2]string {
	headers = slices.Clone(headers)
	for i, kv := range headers {
		if strings.EqualFold(kv[0], "host") {
			headers[i][1] = host
		}
	}
	return headers
}

// waitRescan 是等待期间的定时补扫间隔：事件总线对慢订阅者会丢事件，事件只用来提前唤醒。
var waitRescan = 500 * time.Millisecond

// awaitSent 等请求结束或在断点处暂停，暂停时返回暂停的 flow。事件与定时补扫都只是唤醒信号，见 waitRescan。
func (s *Server) awaitSent(ctx context.Context, events <-chan core.Event, id string, timeout time.Duration) *pipeline.BreakpointFlow {
	rescan := time.NewTicker(waitRescan)
	defer rescan.Stop()
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for {
		if p := s.pausedFlow(id); p != nil {
			return p
		}
		if f, ok := s.svc.RawFlow(id); ok && finished(f.State) {
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-deadline.C:
			return nil
		case <-rescan.C:
		case <-events:
			drain(events)
		}
	}
}

// closeOpenStream 关掉超时后仍开着的事件流，报告是否关了。开着的流占着构造器有限的并发名额，
// 而 MCP 没有关它的工具；已收到的消息都留在会话里。
func (s *Server) closeOpenStream(id string) bool {
	f, ok := s.svc.RawFlow(id)
	if !ok || finished(f.State) || f.Metadata["stream"] != flow.StreamSSE || s.stopStream == nil {
		return false
	}
	return s.stopStream(id)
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

func (s *Server) pausedFlow(id string) *pipeline.BreakpointFlow {
	if s.bp == nil {
		return nil
	}
	for _, p := range s.bp.List() {
		if p.ID == id {
			return p
		}
	}
	return nil
}

func finished(st flow.FlowState) bool {
	switch st {
	case flow.StateCompleted, flow.StateBlocked, flow.StateMocked, flow.StateErrored:
		return true
	}
	return false
}

// sentText 写出发送的结果：暂停时是暂停的阶段与暂停中的快照，否则是新会话的详情，流式响应另附消息。
// closed 表示超时后由 closeOpenStream 关掉了事件流。
func (s *Server) sentText(id string, paused *pipeline.BreakpointFlow, closed bool, bodyMaxBytes int, timeout time.Duration) (string, error) {
	opts := service.AgentDetailOptions{BodyMaxBytes: bodyMaxBytes}
	if paused != nil {
		return renderPaused(paused, s.svc.AgentFlow(paused.Flow, opts)), nil
	}
	d, err := s.svc.AgentSession(id, opts)
	if err != nil {
		return "", err
	}
	f, _ := s.svc.RawFlow(id)
	stream := f != nil && f.Metadata["stream"] == flow.StreamSSE
	var b strings.Builder
	switch {
	case closed:
		fmt.Fprintf(&b, "Sent as session %s. The event stream was still open after %s, so Sniffy closed it; the messages received until then are below.\n\n", id, durationWords(timeout))
	case f != nil && finished(f.State):
		fmt.Fprintf(&b, "Sent as session %s.\n\n", id)
	case stream:
		fmt.Fprintf(&b, "Sent as session %s. The event stream is still open after %s; get_messages reads the messages that arrive later.\n\n", id, durationWords(timeout))
	default:
		fmt.Fprintf(&b, "Sent as session %s. No response within %s; it is still waiting, and get_session shows it later.\n\n", id, durationWords(timeout))
	}
	b.WriteString(renderSession(d, bodiesStored))
	if stream {
		res, err := s.svc.AgentMessages(service.MessagesQuery{ID: id, Kind: service.QueryKindStream, Limit: sseShownMessages, Assemble: true})
		if err == nil {
			b.WriteString("\n")
			b.WriteString(renderMessages(res, 0, maxOutputChars/2))
		}
	}
	return b.String(), nil
}

// renderPaused 写出请求停在哪个阶段、何时自动放行，后面是与 get_session 一样的会话详情。
func renderPaused(p *pipeline.BreakpointFlow, d *service.AgentSession) string {
	var b strings.Builder
	where := "before its request was sent"
	if p.PausedAt == flow.PhaseResponse {
		where = "after its response arrived"
	}
	fmt.Fprintf(&b, "Sent as session %s; a breakpoint in Sniffy paused it %s.\n", p.ID, where)
	fmt.Fprintf(&b, "It waits for the user to continue or abort it in Sniffy, and continues unedited on its own at %s (in %s).\n\n",
		p.PausedUntil.UTC().Format(time.RFC3339), durationWords(time.Until(p.PausedUntil)))
	b.WriteString(renderSession(d, bodiesInFlight))
	return b.String()
}

// durationWords 把时长写成 4m30s 这样的整秒。
func durationWords(d time.Duration) string {
	return max(d, 0).Round(time.Second).String()
}

// methodToken 是 RFC 9110 的 token。
var methodToken = regexp.MustCompile("^[!#$%&'*+.^_`|~0-9A-Za-z-]+$")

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

func errRedactedValue(what string) error {
	return fmt.Errorf("%s contains a redacted value, which would be sent as the placeholder text; leave the field out to keep the original", what)
}

// editHeaders 在有序头部上设置与删除，返回整份新头部；都没给时返回 nil，保持原样。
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
