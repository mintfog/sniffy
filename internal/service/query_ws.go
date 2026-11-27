// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package service

import (
	"net/url"
	"strconv"
	"time"

	"github.com/mintfog/sniffy/internal/flow"
)

// MessageSessionRow 是 WebSocket 或流式会话的一行查询结果。URL 未脱敏，由出口统一处理。
type MessageSessionRow struct {
	ID string `json:"id"`
	// Kind 是 websocket，或流的类型 sse / grpc / chunk。
	Kind       string     `json:"kind"`
	Method     string     `json:"method,omitempty"`
	URL        string     `json:"url"`
	StatusCode int        `json:"statusCode,omitempty"`
	Status     string     `json:"status"`
	Messages   int        `json:"messages"`
	TotalSize  int64      `json:"totalSize"`
	Start      time.Time  `json:"start"`
	End        *time.Time `json:"end,omitempty"`
	Process    string     `json:"process,omitempty"`
}

// messageView 是 WebSocket 与流式会话共用的匹配视图。存储里的会话是录制端发布的快照，可直接读。
// url 与 path 是脱敏后的，与 Agent 读到的一致。
type messageView struct {
	row       MessageSessionRow
	host      string
	url, path string
}

func (v *messageView) itemID() string       { return v.row.ID }
func (v *messageView) requestAt() time.Time { return v.row.Start }
func (v *messageView) inProgress() bool     { return v.row.Status == "open" }
func (v *messageView) sortKey(sort string) int64 {
	if sort == SortLargest {
		return v.row.TotalSize
	}
	if v.row.End == nil {
		return 0
	}
	return v.row.End.Sub(v.row.Start).Milliseconds()
}

func newMessageView(r MessageSessionRow) *messageView {
	red := NewAgentRedactor(nil, false)
	v := &messageView{row: r, url: red.URL(r.URL), path: "/"}
	if u, err := url.Parse(r.URL); err == nil {
		v.host = u.Host
		if p := u.EscapedPath(); p != "" {
			v.path = p
		}
		if u.RawQuery != "" {
			v.path += "?" + u.RawQuery
		}
	}
	v.path = red.URL(v.path)
	return v
}

func processName(p *flow.ProcessInfo) string {
	if p == nil {
		return ""
	}
	return p.Name
}

func wsRow(ws *flow.WSSession) MessageSessionRow {
	return MessageSessionRow{
		ID: ws.ID, Kind: QueryKindWebSocket, URL: ws.URL, Status: ws.Status,
		Messages: ws.MessageCount, TotalSize: ws.TotalSize, Start: ws.StartTime, End: ws.EndTime,
		Process: processName(ws.Process),
	}
}

func streamRow(ss *flow.StreamSession) MessageSessionRow {
	return MessageSessionRow{
		ID: ss.ID, Kind: ss.Kind, Method: ss.Method, URL: ss.URL, StatusCode: ss.StatusCode, Status: ss.Status,
		Messages: ss.MessageCount, TotalSize: ss.TotalSize, Start: ss.StartTime, End: ss.EndTime,
		Process: processName(ss.Process),
	}
}

func (v *messageView) method() string {
	if v.row.Kind == QueryKindWebSocket {
		return "WS"
	}
	return v.row.Method
}

func (v *messageView) statusCode() string {
	if v.row.StatusCode == 0 {
		return ""
	}
	return strconv.Itoa(v.row.StatusCode)
}

// messageFields 与界面的 WebSocket 行一致：「全部」覆盖 URL、主机、方法与进程。
var messageFields = map[string]fieldMatcher[*messageView]{
	"all": func(v *messageView, m *textMatcher, _ *scanState) bool {
		return hitText(v.url, m) || hitText(v.host, m) || hitText(v.method(), m) ||
			hitText(v.statusCode(), m) || hitText(v.row.Process, m)
	},
	"url":     func(v *messageView, m *textMatcher, _ *scanState) bool { return hitText(v.url, m) },
	"host":    func(v *messageView, m *textMatcher, _ *scanState) bool { return hitText(v.host, m) },
	"path":    func(v *messageView, m *textMatcher, _ *scanState) bool { return hitText(v.path, m) },
	"method":  func(v *messageView, m *textMatcher, _ *scanState) bool { return hitText(v.method(), m) },
	"status":  func(v *messageView, m *textMatcher, _ *scanState) bool { return hitText(v.statusCode(), m) },
	"process": func(v *messageView, m *textMatcher, _ *scanState) bool { return hitText(v.row.Process, m) },
}

func validateMessageFilters(q QuickFilters) error {
	if q.Protocol != "" || q.HTTPVersion != "" || q.Content != "" || q.Status != "" || q.BizFailed ||
		q.Modified || q.Blocked || q.Mocked {
		return queryErrorf("websocket and stream sessions only support the since, until, process and pending filters")
	}
	return nil
}

func queryMessageSessions(kind string, ids []string, load func(string) (MessageSessionRow, bool), q SessionQuery) (QueryResult[MessageSessionRow], error) {
	src, q, err := messageQuery(kind, ids, load, q)
	if err != nil {
		return QueryResult[MessageSessionRow]{}, err
	}
	return runQuery(src, q)
}

// messageQuery 校验查询并给出 WebSocket 或流式会话的查询入口，q 里的相对时间已换算。
func messageQuery(kind string, ids []string, load func(string) (MessageSessionRow, bool), q SessionQuery) (querySource[*messageView, MessageSessionRow], SessionQuery, error) {
	q, err := q.resolveTimes()
	if err != nil {
		return querySource[*messageView, MessageSessionRow]{}, q, err
	}
	if err := validateMessageFilters(q.Filters); err != nil {
		return querySource[*messageView, MessageSessionRow]{}, q, err
	}
	pred, err := compileConditions(q.Conditions, q.Or, messageFields)
	if err != nil {
		return querySource[*messageView, MessageSessionRow]{}, q, err
	}
	loadView := func(id string) (*messageView, bool) {
		r, ok := load(id)
		if !ok {
			return nil, false
		}
		return newMessageView(r), true
	}
	match := func(v *messageView, st *scanState) bool {
		f := q.Filters
		if !inTimeRange(v.row.Start, f) || !processMatches(v.row.Process, f.Process) || f.Pending && v.row.Status != "open" {
			return false
		}
		return pred == nil || pred(v, st)
	}
	toRow := func(v *messageView) MessageSessionRow { return v.row }
	return querySource[*messageView, MessageSessionRow]{kind: kind, ids: ids, load: loadView, match: match, toRow: toRow}, q, nil
}

// QueryWSSessions 查询 WebSocket 会话，条件只支持 URL、主机、路径、方法与进程类字段。
func (s *Service) QueryWSSessions(q SessionQuery) (QueryResult[MessageSessionRow], error) {
	return queryMessageSessions(QueryKindWebSocket, s.ws.ids(), s.wsRowByID, q)
}

// QueryStreamSessions 查询流式会话（SSE / gRPC / 分块流）。
func (s *Service) QueryStreamSessions(q SessionQuery) (QueryResult[MessageSessionRow], error) {
	return queryMessageSessions(QueryKindStream, s.stream.ids(), s.streamRowByID, q)
}

func (s *Service) wsRowByID(id string) (MessageSessionRow, bool) {
	ws, ok := s.ws.get(id)
	if !ok {
		return MessageSessionRow{}, false
	}
	return wsRow(ws), true
}

func (s *Service) streamRowByID(id string) (MessageSessionRow, bool) {
	ss, ok := s.stream.get(id)
	if !ok {
		return MessageSessionRow{}, false
	}
	return streamRow(ss), true
}
