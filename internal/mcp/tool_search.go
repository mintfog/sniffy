// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/google/jsonschema-go/jsonschema"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mintfog/sniffy/internal/service"
)

// filterInput 是搜索、汇总与等待共用的条件与快捷筛选。
type filterInput struct {
	Kind       string                   `json:"kind,omitempty" jsonschema:"http (default), websocket or stream"`
	Conditions []service.QueryCondition `json:"conditions,omitempty" jsonschema:"case-insensitive conditions; regex uses RE2 syntax"`
	Logic      string                   `json:"logic,omitempty" jsonschema:"how conditions combine: and (default) or or"`

	Protocol    string `json:"protocol,omitempty" jsonschema:"ws selects WebSocket connections, the same as kind websocket"`
	HTTPVersion string `json:"httpVersion,omitempty"`
	Content     string `json:"content,omitempty" jsonschema:"response content class"`
	Status      string `json:"status,omitempty" jsonschema:"status class; error means the request failed without a response"`
	BizFailed   bool   `json:"bizFailed,omitempty" jsonschema:"only sessions whose business status code marks a failure"`
	Since       string `json:"since,omitempty" jsonschema:"RFC3339 time or a duration ago such as 15m or 2h"`
	Until       string `json:"until,omitempty" jsonschema:"RFC3339 time or a duration ago such as 15m or 2h"`
	Process     string `json:"process,omitempty" jsonschema:"originating process name, whole name, case-insensitive, .exe optional; for part of a name use the condition process contains"`
	Modified    bool   `json:"modified,omitempty" jsonschema:"only sessions changed by a rule, plugin or breakpoint"`
	Blocked     bool   `json:"blocked,omitempty"`
	Mocked      bool   `json:"mocked,omitempty"`
	Pending     bool   `json:"pending,omitempty" jsonschema:"only sessions still in progress"`
}

type searchInput struct {
	filterInput
	Sort   string `json:"sort,omitempty" jsonschema:"newest (default), oldest, slowest or largest; slowest and largest skip unfinished sessions"`
	Limit  int    `json:"limit,omitempty" jsonschema:"rows per page, default 20, at most 200"`
	Cursor string `json:"cursor,omitempty" jsonschema:"nextCursor from the previous page; keep the other arguments unchanged"`
}

type searchOutput struct {
	// Sessions 是 HTTP 会话，Connections 是 WebSocket 与流式会话，按 kind 只出现其中一个。
	Sessions    []service.SessionRow        `json:"sessions,omitzero"`
	Connections []service.MessageSessionRow `json:"connections,omitzero"`
	NextCursor  string                      `json:"nextCursor,omitempty"`
	Scanned     int                         `json:"scanned"`
	// Incomplete 表示扫描预算用完，带着 nextCursor 续查即可。
	Incomplete    bool   `json:"incomplete,omitempty"`
	PartialBodies int    `json:"partialBodies,omitempty"`
	Note          string `json:"note,omitempty"`
}

var searchSessionsTool = &sdk.Tool{
	Name:  "search_sessions",
	Title: "Search captured sessions",
	Description: "Find captured HTTP, WebSocket or streaming sessions by conditions and quick filters, newest first by default. " +
		"Rows give id, time, method, redacted URL (cut at 200 characters), status, duration, size, MIME, process, flags and the rules or plugins that ran. " +
		"Conditions match sessions as you are shown them: credentials only in their redacted form. " +
		"Pass nextCursor back as cursor for the next page. Body conditions scan at most 256 KiB per body and 64 MiB or 2 seconds per call; " +
		"incomplete means the budget ran out and the cursor continues the scan. WebSocket and stream sessions support the url, host, path, method, status, process and all fields " +
		"and the since, until, process and pending filters.",
	InputSchema: searchInputSchema(),
	Annotations: readOnly(),
}

func searchInputSchema() *jsonschema.Schema {
	sch := mustSchema[searchInput]()
	setFilterSchema(sch)
	setEnum(sch, "sort", service.SortNewest, service.SortOldest, service.SortSlowest, service.SortLargest)
	sch.Properties["limit"].Minimum = new(0.0)
	sch.Properties["limit"].Maximum = new(200.0)
	return sch
}

// setFilterSchema 补上 filterInput 各字段的取值范围。
func setFilterSchema(sch *jsonschema.Schema) {
	setEnum(sch, "kind", service.QueryKindHTTP, service.QueryKindWebSocket, service.QueryKindStream)
	setEnum(sch, "logic", "and", "or")
	setEnum(sch, "protocol", service.ProtocolFilters...)
	setEnum(sch, "httpVersion", service.VersionFilters...)
	setEnum(sch, "content", service.ContentFilters...)
	setEnum(sch, "status", service.StatusFilters...)
	cond := sch.Properties["conditions"].Items
	cond.Required = []string{"field", "op", "value"}
	setEnum(cond, "field", service.SearchFields...)
	setEnum(cond, "op", service.SearchOps...)
	cond.Properties["field"].Description = "all covers URL, host, method, status, business code and message, process, content types and headers, but not bodies"
}

// bodyFields 是要读正文的条件字段，带这类条件的查询算重型操作。
var bodyFields = []string{"reqBody", "resBody"}

func searchesBodies(q service.SessionQuery) bool {
	return slices.ContainsFunc(q.Conditions, func(c service.QueryCondition) bool { return slices.Contains(bodyFields, c.Field) })
}

// pageOverhead 是一页输出里行以外部分的预留长度。
const pageOverhead = 1024

func (s *Server) searchSessions(ctx context.Context, _ *sdk.CallToolRequest, in searchInput) (*sdk.CallToolResult, searchOutput, error) {
	if err := in.resolveWS(); err != nil {
		return nil, searchOutput{}, err
	}
	q, err := in.query()
	if err != nil {
		return nil, searchOutput{}, err
	}
	if searchesBodies(q) {
		release, err := s.acquireHeavy(ctx)
		if err != nil {
			return nil, searchOutput{}, err
		}
		defer release()
	}
	r := service.NewAgentRedactor(nil, false)
	if in.Kind == service.QueryKindWebSocket || in.Kind == service.QueryKindStream {
		query := s.svc.QueryWSSessions
		if in.Kind == service.QueryKindStream {
			query = s.svc.QueryStreamSessions
		}
		res, err := query(q)
		if err != nil {
			return nil, searchOutput{}, err
		}
		for i := range res.Rows {
			clipMessageRow(&res.Rows[i], r)
		}
		rows, out := fitPage(res)
		out.Connections = rows
		return nil, out, nil
	}
	res, err := s.svc.QuerySessions(q)
	if err != nil {
		return nil, searchOutput{}, err
	}
	for i := range res.Rows {
		clipSessionRow(&res.Rows[i], r)
	}
	rows, out := fitPage(res)
	out.Sessions = rows
	return nil, out, nil
}

// clipSessionRow 脱敏并截短结果行的文本字段。
func clipSessionRow(row *service.SessionRow, r *service.AgentRedactor) {
	row.URL = truncate(r.URL(row.URL), maxURLChars)
	row.Method = truncate(row.Method, maxFieldChars)
	row.MIME = truncate(row.MIME, maxFieldChars)
	row.Process = truncate(row.Process, maxFieldChars)
	for i, name := range row.Executions {
		row.Executions[i] = truncate(name, maxFieldChars)
	}
}

func clipMessageRow(row *service.MessageSessionRow, r *service.AgentRedactor) {
	row.URL = truncate(r.URL(row.URL), maxURLChars)
	row.Method = truncate(row.Method, maxFieldChars)
	row.Process = truncate(row.Process, maxFieldChars)
}

// resolveWS 把与界面芯片同名的 protocol=ws 换成 kind=websocket：WebSocket 连接不在 HTTP 会话里，要按 kind 查询。
func (in *filterInput) resolveWS() error {
	if in.Protocol != "ws" {
		return nil
	}
	if in.Kind != "" && in.Kind != service.QueryKindWebSocket {
		return fmt.Errorf("protocol ws selects WebSocket connections, which kind %s doesn't include; use kind websocket", in.Kind)
	}
	in.Kind, in.Protocol = service.QueryKindWebSocket, ""
	return nil
}

func (in searchInput) query() (service.SessionQuery, error) {
	q, err := in.filterInput.query()
	q.Sort, q.Limit, q.Cursor = in.Sort, in.Limit, in.Cursor
	return q, err
}

func (in filterInput) query() (service.SessionQuery, error) {
	if in.Logic != "" && in.Logic != "and" && in.Logic != "or" {
		return service.SessionQuery{}, fmt.Errorf("unknown logic %q; use and or or", in.Logic)
	}
	return service.SessionQuery{
		Conditions: in.Conditions,
		Or:         in.Logic == "or",
		Filters: service.QuickFilters{
			Protocol: in.Protocol, HTTPVersion: in.HTTPVersion, Content: in.Content, Status: in.Status, BizFailed: in.BizFailed,
			Process:  in.Process,
			Modified: in.Modified, Blocked: in.Blocked, Mocked: in.Mocked, Pending: in.Pending,
		},
		SinceText: in.Since, UntilText: in.Until,
	}, nil
}

// fitPage 在一页的行超出输出上限时只给前几行，游标改为从最后一行之后接着查。
func fitPage[R any](res service.QueryResult[R]) ([]R, searchOutput) {
	out := searchOutput{NextCursor: res.NextCursor, Scanned: res.Scanned, Incomplete: res.Incomplete, PartialBodies: res.PartialBodies}
	keep := rowsWithin(res.Rows, maxOutputChars-pageOverhead)
	if keep < len(res.Rows) {
		out.NextCursor, out.Incomplete = res.CursorAfter(keep-1), false
		out.Note = fmt.Sprintf("showing %d of %d matching rows to stay within the output limit; pass nextCursor to continue", keep, len(res.Rows))
	}
	return res.Rows[:keep], out
}

// rowsWithin 返回 JSON 总长不超过 budget 的前几行的行数，至少一行。
func rowsWithin[R any](rows []R, budget int) int {
	used := 0
	for i, row := range rows {
		b, _ := json.Marshal(row)
		used += len(b) + 1
		if used > budget && i > 0 {
			return i
		}
	}
	return len(rows)
}
