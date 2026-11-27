// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package service

import (
	"cmp"
	"regexp"
	"slices"
	"strings"
	"time"
)

// 汇总的分组方式。
const (
	GroupByEndpoint = "endpoint"
	GroupByHost     = "host"
	GroupByStatus   = "status"
	GroupByProcess  = "process"
)

// 汇总的排序方式。
const (
	SummarySortCount   = "count"
	SummarySortSlowest = "slowest"
	SummarySortErrors  = "errors"
)

// SummaryGroupBys 与 SummarySorts 是汇总的可选值。
var (
	SummaryGroupBys = []string{GroupByEndpoint, GroupByHost, GroupByStatus, GroupByProcess}
	SummarySorts    = []string{SummarySortCount, SummarySortSlowest, SummarySortErrors}
)

const (
	defaultSummaryLimit = 20
	maxSummaryLimit     = 100
	summarySamples      = 2
	summaryMIMEs        = 3
)

// SummaryQuery 描述一次流量汇总。Query 的条件、快捷筛选、时间范围与扫描预算同会话查询，排序、条数与游标不用。
type SummaryQuery struct {
	Query   SessionQuery
	GroupBy string
	Sort    string
	Limit   int
}

// SummaryGroup 是一组会话的统计。
type SummaryGroup struct {
	// Key 是分组键；按接口分组时是「方法 主机路径模板」，同时拆成 Method、Host、Path。
	Key    string `json:"key"`
	Method string `json:"method,omitempty"`
	Host   string `json:"host,omitempty"`
	Path   string `json:"path,omitempty"`
	Count  int    `json:"count"`
	// Errors 与 status 筛选的 error 同义：失败、被拦截或 4xx / 5xx。
	Errors int `json:"errors"`
	// Statuses 按状态码计数，没有响应的会话记为 pending 或 error。
	Statuses map[string]int `json:"statuses"`
	// P50Ms 与 P95Ms 只统计已结束的会话，没有已结束的会话时为空。
	P50Ms   *int64    `json:"p50Ms,omitempty"`
	P95Ms   *int64    `json:"p95Ms,omitempty"`
	AvgSize int64     `json:"avgSize"`
	MIMEs   []string  `json:"mimes,omitempty"`
	First   time.Time `json:"first"`
	Last    time.Time `json:"last"`
	Samples []string  `json:"samples"`
}

// TrafficSummary 是汇总的结果，Groups 按排序方式取前 Limit 组。
type TrafficSummary struct {
	Groups      []SummaryGroup `json:"groups"`
	TotalGroups int            `json:"totalGroups"`
	Matched     int            `json:"matched"`
	Scanned     int            `json:"scanned"`
	// Incomplete 表示扫描预算耗尽，只统计了最新的 Scanned 条会话。
	Incomplete    bool `json:"incomplete,omitempty"`
	PartialBodies int  `json:"partialBodies,omitempty"`
}

// SummarizeSessions 按接口模板、主机、状态码或进程聚合匹配的 HTTP 会话，从最新的会话往前统计。
func (s *Service) SummarizeSessions(q SummaryQuery) (TrafficSummary, error) {
	if q.GroupBy == "" {
		q.GroupBy = GroupByEndpoint
	}
	if q.Sort == "" {
		q.Sort = SummarySortCount
	}
	if err := checkChoice("groupBy", q.GroupBy, SummaryGroupBys); err != nil {
		return TrafficSummary{}, err
	}
	if err := checkChoice("sort", q.Sort, SummarySorts); err != nil {
		return TrafficSummary{}, err
	}
	src, sq, err := s.httpQuery(q.Query)
	if err != nil {
		return TrafficSummary{}, err
	}
	st := &scanState{budget: sq.Budget.withDefaults()}
	st.deadline = time.Now().Add(st.budget.Time)
	agg := map[string]*groupStats{}
	var out TrafficSummary
	for _, id := range src.ids {
		st.stoppable = out.Scanned > 0
		if st.stoppable && st.exhausted() {
			out.Incomplete = true
			break
		}
		v, ok := src.load(id)
		if !ok {
			continue
		}
		hit := src.match(v, st)
		if st.interrupted {
			out.Incomplete = true
			break
		}
		out.Scanned++
		if hit {
			out.Matched++
			groupFor(agg, v, q.GroupBy).add(v)
		}
	}
	out.PartialBodies = st.partialBodies
	out.Groups = rankGroups(agg, q.Sort, limitOr(q.Limit, defaultSummaryLimit, maxSummaryLimit))
	out.TotalGroups = len(agg)
	return out, nil
}

// groupStats 累计一组会话。会话按从新到旧到达。
type groupStats struct {
	SummaryGroup
	durations []int64
	sizeTotal int64
	sized     int
	mimes     map[string]int
}

func groupFor(agg map[string]*groupStats, v *httpView, by string) *groupStats {
	g := SummaryGroup{}
	switch by {
	case GroupByEndpoint:
		g.Method, g.Host, g.Path = v.method, v.host, PathTemplate(v.rowPath())
		g.Key = g.Method + " " + g.Host + g.Path
	case GroupByHost:
		g.Key = v.host
	case GroupByStatus:
		g.Key = statusKey(v)
	case GroupByProcess:
		g.Key = cmp.Or(v.process, "(unknown)")
	}
	if gs, ok := agg[g.Key]; ok {
		return gs
	}
	g.Statuses = map[string]int{}
	gs := &groupStats{SummaryGroup: g, mimes: map[string]int{}}
	agg[g.Key] = gs
	return gs
}

// statusKey 是状态码分布里的键：有响应时取状态码，否则按会话状态记为 pending 或 error。
func statusKey(v *httpView) string {
	switch {
	case v.hasResponse:
		return v.statusText()
	case v.pending:
		return "pending"
	}
	return "error"
}

func (g *groupStats) add(v *httpView) {
	g.Count++
	if _, isErr := v.statusClasses(); isErr {
		g.Errors++
	}
	g.Statuses[statusKey(v)]++
	if !v.pending {
		g.durations = append(g.durations, v.durationMs)
	}
	if v.hasResponse {
		g.sizeTotal += v.size
		g.sized++
		if mime, _, _ := strings.Cut(v.resContentType(), ";"); strings.TrimSpace(mime) != "" {
			g.mimes[strings.ToLower(strings.TrimSpace(mime))]++
		}
	}
	if g.Last.IsZero() || v.at.After(g.Last) {
		g.Last = v.at
	}
	if g.First.IsZero() || v.at.Before(g.First) {
		g.First = v.at
	}
	if len(g.Samples) < summarySamples {
		g.Samples = append(g.Samples, v.id)
	}
}

// finish 算出分位数、平均大小与最常见的 MIME。
func (g *groupStats) finish() SummaryGroup {
	out := g.SummaryGroup
	if len(g.durations) > 0 {
		slices.Sort(g.durations)
		p50, p95 := nearestRank(g.durations, 50), nearestRank(g.durations, 95)
		out.P50Ms, out.P95Ms = &p50, &p95
	}
	if g.sized > 0 {
		out.AvgSize = g.sizeTotal / int64(g.sized)
	}
	mimes := make([]string, 0, len(g.mimes))
	for m := range g.mimes {
		mimes = append(mimes, m)
	}
	slices.SortFunc(mimes, func(a, b string) int { return cmp.Or(cmp.Compare(g.mimes[b], g.mimes[a]), strings.Compare(a, b)) })
	if len(mimes) > summaryMIMEs {
		mimes = mimes[:summaryMIMEs]
	}
	out.MIMEs = mimes
	return out
}

// nearestRank 是已排序样本的 p 分位数（最近秩法）。
func nearestRank(sorted []int64, p int) int64 {
	rank := (p*len(sorted) + 99) / 100
	return sorted[max(rank, 1)-1]
}

func rankGroups(agg map[string]*groupStats, sort string, limit int) []SummaryGroup {
	groups := make([]SummaryGroup, 0, len(agg))
	for _, g := range agg {
		groups = append(groups, g.finish())
	}
	slices.SortFunc(groups, func(a, b SummaryGroup) int {
		var c int
		switch sort {
		case SummarySortSlowest:
			c = cmp.Compare(p95Of(b), p95Of(a))
		case SummarySortErrors:
			c = cmp.Compare(b.Errors, a.Errors)
		}
		return cmp.Or(c, cmp.Compare(b.Count, a.Count), strings.Compare(a.Key, b.Key))
	})
	if len(groups) > limit {
		groups = groups[:limit]
	}
	return groups
}

// p95Of 让没有已结束会话的组排在最慢排序的末尾。
func p95Of(g SummaryGroup) int64 {
	if g.P95Ms == nil {
		return -1
	}
	return *g.P95Ms
}

var (
	uuidSegment   = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	hexSegment    = regexp.MustCompile(`^[0-9a-fA-F]{16,}$`)
	base64Segment = regexp.MustCompile(`^[A-Za-z0-9+/_-]{20,}={0,2}$`)
)

// PathTemplate 去掉查询串，把路径里像 ID 的段换成 {id}：纯数字、UUID、16 位以上的十六进制，
// 以及 20 位以上、同时含数字与大小写字母的 base64 / base64url 段。只有小写字母、数字与连字符的长段
// 多是文章别名之类的可读路径，保留原样。
func PathTemplate(path string) string {
	path, _, _ = strings.Cut(path, "?")
	segs := strings.Split(path, "/")
	for i, seg := range segs {
		if idLike(seg) {
			segs[i] = "{id}"
		}
	}
	return strings.Join(segs, "/")
}

func idLike(seg string) bool {
	switch {
	case seg == "":
		return false
	case strings.Trim(seg, "0123456789") == "", uuidSegment.MatchString(seg), hexSegment.MatchString(seg):
		return true
	}
	return base64Segment.MatchString(seg) &&
		strings.ContainsAny(seg, "0123456789") &&
		strings.ContainsFunc(seg, isUpper) && strings.ContainsFunc(seg, isLower)
}

func isUpper(r rune) bool { return r >= 'A' && r <= 'Z' }
func isLower(r rune) bool { return r >= 'a' && r <= 'z' }
