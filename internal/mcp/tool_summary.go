// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package mcp

import (
	"context"
	"fmt"

	"github.com/google/jsonschema-go/jsonschema"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mintfog/sniffy/internal/service"
)

type summaryInput struct {
	filterInput
	GroupBy string `json:"groupBy,omitempty" jsonschema:"endpoint (default: method, host and path template), host, status or process"`
	Sort    string `json:"sort,omitempty" jsonschema:"count (default), slowest (by p95) or errors"`
	Limit   int    `json:"limit,omitempty" jsonschema:"groups to return, default 20, at most 100"`
}

type summaryOutput struct {
	Groups      []service.SummaryGroup `json:"groups"`
	TotalGroups int                    `json:"totalGroups"`
	Matched     int                    `json:"matched"`
	Scanned     int                    `json:"scanned"`
	// Incomplete 表示扫描预算用完，只统计了最新的 scanned 条会话。
	Incomplete    bool   `json:"incomplete,omitempty"`
	PartialBodies int    `json:"partialBodies,omitempty"`
	Note          string `json:"note,omitempty"`
}

var summarizeTrafficTool = &sdk.Tool{
	Name:  "summarize_traffic",
	Title: "Summarize captured HTTP traffic",
	Description: "Group matching HTTP sessions and count them, scanning from the newest; groups are sorted by count unless sort says otherwise. The default grouping is method + host + path template, where IDs in the path " +
		"(numbers, UUIDs, long hex and long mixed-case base64) become {id} and the query string is dropped; groupBy host, status or process groups otherwise. " +
		"Each group gives count, errors (failed, blocked or 4xx/5xx), status counts, p50/p95 duration of finished sessions in ms, average response size in bytes, " +
		"top MIME types, first and last time and two sample session ids. Conditions and filters work as in search_sessions; HTTP sessions only. " +
		"Use it to map an API or find the slowest or most failing endpoints before reading single sessions.",
	InputSchema: summaryInputSchema(),
	Annotations: readOnly(),
}

func summaryInputSchema() *jsonschema.Schema {
	sch := mustSchema[summaryInput]()
	setFilterSchema(sch)
	delete(sch.Properties, "kind")
	setEnum(sch, "groupBy", service.SummaryGroupBys...)
	setEnum(sch, "sort", service.SummarySorts...)
	sch.Properties["limit"].Minimum = new(0.0)
	sch.Properties["limit"].Maximum = new(100.0)
	return sch
}

func (s *Server) summarizeTraffic(ctx context.Context, _ *sdk.CallToolRequest, in summaryInput) (*sdk.CallToolResult, summaryOutput, error) {
	if in.Protocol == "ws" {
		return nil, summaryOutput{}, fmt.Errorf("summarize_traffic covers HTTP sessions only; use search_sessions with kind websocket for WebSocket connections")
	}
	q, err := in.query()
	if err != nil {
		return nil, summaryOutput{}, err
	}
	release, err := s.acquireHeavy(ctx)
	if err != nil {
		return nil, summaryOutput{}, err
	}
	defer release()
	res, err := s.svc.SummarizeSessions(service.SummaryQuery{Query: q, GroupBy: in.GroupBy, Sort: in.Sort, Limit: in.Limit})
	if err != nil {
		return nil, summaryOutput{}, err
	}
	for i := range res.Groups {
		clipGroup(&res.Groups[i])
	}
	out := summaryOutput{TotalGroups: res.TotalGroups, Matched: res.Matched, Scanned: res.Scanned, Incomplete: res.Incomplete, PartialBodies: res.PartialBodies}
	keep := rowsWithin(res.Groups, maxOutputChars-pageOverhead)
	out.Groups = res.Groups[:keep]
	if keep < len(res.Groups) {
		out.Note = fmt.Sprintf("showing %d of %d groups to stay within the output limit; narrow the conditions or lower limit", keep, len(res.Groups))
	}
	return nil, out, nil
}

// clipGroup 截短分组里抓到的文本。分组键不含查询串与 URL 里的用户信息，没有要按 URL 脱敏的部分。
func clipGroup(g *service.SummaryGroup) {
	g.Method = truncate(g.Method, maxFieldChars)
	g.Host = truncate(g.Host, maxFieldChars)
	g.Path = truncate(g.Path, maxURLChars)
	g.Key = truncate(g.Key, maxURLChars)
	for i, m := range g.MIMEs {
		g.MIMEs[i] = truncate(m, maxFieldChars)
	}
}
