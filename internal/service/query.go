// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package service

import (
	"cmp"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"iter"
	"slices"
	"strings"
	"time"
)

// 会话查询与界面的多条件搜索、快捷筛选同语义（web/src/workbench/lib/searchFilter.ts、
// trafficFilter.ts），两侧共用 testdata/search_vectors.json。

// 查询的会话类别。
const (
	QueryKindHTTP      = "http"
	QueryKindWebSocket = "websocket"
	QueryKindStream    = "stream"
)

// 排序方式。slowest 与 largest 只排已结束的会话：进行中的会话结束时排序键会变，
// 排进来会让翻页遗漏，因此不能与 pending 筛选同用。
const (
	SortNewest  = "newest"
	SortOldest  = "oldest"
	SortSlowest = "slowest"
	SortLargest = "largest"
)

const (
	defaultQueryLimit = 20
	maxQueryLimit     = 200
)

// QueryError 是查询参数不合法的原因，文案面向调用方（含 MCP 里的模型）给出改法。
type QueryError struct{ msg string }

func (e *QueryError) Error() string { return e.msg }

func queryErrorf(format string, args ...any) error {
	return &QueryError{msg: fmt.Sprintf(format, args...)}
}

// QueryCondition 是一条「字段 + 匹配方式 + 值」的搜索条件。
type QueryCondition struct {
	Field string `json:"field"`
	Op    string `json:"op"`
	Value string `json:"value"`
}

// QuickFilters 是与条件按「与」叠加的快捷筛选，零值不过滤。
type QuickFilters struct {
	// Protocol / HTTPVersion / Content / Status 与界面芯片的取值一致。
	Protocol    string `json:"protocol,omitempty"`
	HTTPVersion string `json:"httpVersion,omitempty"`
	Content     string `json:"content,omitempty"`
	Status      string `json:"status,omitempty"`
	BizFailed   bool   `json:"bizFailed,omitempty"`

	Since   time.Time `json:"since,omitzero"`
	Until   time.Time `json:"until,omitzero"`
	Process string    `json:"process,omitempty"`

	Modified bool `json:"modified,omitempty"`
	Blocked  bool `json:"blocked,omitempty"`
	Mocked   bool `json:"mocked,omitempty"`
	Pending  bool `json:"pending,omitempty"`
}

// ScanBudget 限制一次查询读正文的量与耗时，零值字段取默认。
type ScanBudget struct {
	BodyBytesPerBody int
	TotalBodyBytes   int64
	Time             time.Duration

	// now 是计量 Time 的时钟，为空时取 time.Now。Windows 的 time.Now 约 0.5–15.6ms 才走一跳，
	// 测试换成每读一次就前进的时钟，才能确定地测出耗时上限。
	now func() time.Time
}

func (b ScanBudget) clock() time.Time {
	if b.now != nil {
		return b.now()
	}
	return time.Now()
}

// DefaultScanBudget 是正文搜索的扫描预算：每条正文 256 KiB、合计 64 MiB、2 秒。
var DefaultScanBudget = ScanBudget{
	BodyBytesPerBody: 256 << 10,
	TotalBodyBytes:   64 << 20,
	Time:             2 * time.Second,
}

func (b ScanBudget) withDefaults() ScanBudget {
	if b.BodyBytesPerBody <= 0 {
		b.BodyBytesPerBody = DefaultScanBudget.BodyBytesPerBody
	}
	if b.TotalBodyBytes <= 0 {
		b.TotalBodyBytes = DefaultScanBudget.TotalBodyBytes
	}
	if b.Time <= 0 {
		b.Time = DefaultScanBudget.Time
	}
	return b
}

// SessionQuery 描述一次会话查询。Or 为真时条件之间按「或」组合。
type SessionQuery struct {
	Conditions []QueryCondition
	Or         bool
	Filters    QuickFilters
	Sort       string
	Limit      int
	Cursor     string
	Budget     ScanBudget

	// SinceText / UntilText 是时间范围两端的文本：RFC3339，或 15m、2h 这样的时长。时长相对首页的查询时间，
	// 续页沿用游标里记下的这个时间，翻页时窗口不随时间移动。非空时取代 Filters 里的 Since / Until。
	SinceText string
	UntilText string

	// now 是时长的基准，由 resolveTimes 填入并写进游标。
	now time.Time
}

// resolveTimes 把 SinceText / UntilText 换算进 Filters，基准取游标里记下的时间，首页取当前时间。
func (q SessionQuery) resolveTimes() (SessionQuery, error) {
	q.now = time.Now()
	// 游标不合法时由 runQuery 报错。
	if c, _ := parseCursor(q.Cursor); c != nil && c.Now != 0 {
		q.now = time.Unix(0, c.Now)
	}
	var err error
	if q.SinceText != "" {
		if q.Filters.Since, err = parseQueryTime(q.SinceText, q.now); err != nil {
			return q, err
		}
	}
	if q.UntilText != "" {
		if q.Filters.Until, err = parseQueryTime(q.UntilText, q.now); err != nil {
			return q, err
		}
	}
	return q, nil
}

// QueryResult 是一页查询结果。
type QueryResult[R any] struct {
	Rows       []R    `json:"rows"`
	NextCursor string `json:"nextCursor,omitempty"`
	// Scanned 是本页实际检查过的会话数。
	Scanned int `json:"scanned"`
	// Incomplete 表示扫描预算耗尽、提前结束；NextCursor 指向最后扫过的会话，按原条件续扫。
	Incomplete bool `json:"incomplete,omitempty"`
	// PartialBodies 是只按前段参与匹配的正文条数（超过每条正文的扫描上限）。
	PartialBodies int `json:"partialBodies,omitempty"`

	cursorAfter func(row int) string
}

// CursorAfter 返回从第 row 行之后接着查的游标，供出口受输出预算所限只给出前几行时使用。
func (r QueryResult[R]) CursorAfter(row int) string { return r.cursorAfter(row) }

// queryCursor 记下最后一行的位置：ID 仍在存储里时从它之后继续，已被淘汰时按请求时间续接；
// 按耗时 / 大小排序时再带上排序键，新写入的会话不会让翻页重复或遗漏。
type queryCursor struct {
	Kind string `json:"c"`
	Sort string `json:"s"`
	ID   string `json:"i"`
	At   int64  `json:"t"`
	Key  int64  `json:"k,omitempty"`
	// Now 是首页的查询时间，续页按它换算相对时长。
	Now int64 `json:"n,omitempty"`
}

func (c queryCursor) encode() string {
	b, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(b)
}

func parseCursor(s string) (*queryCursor, error) {
	if s == "" {
		return nil, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(s)
	var c queryCursor
	if err == nil {
		err = json.Unmarshal(raw, &c)
	}
	if err != nil || c.ID == "" {
		return nil, queryErrorf("invalid cursor; pass nextCursor from the previous page unchanged")
	}
	return &c, nil
}

func decodeCursor(s, kind, sort string) (*queryCursor, error) {
	c, err := parseCursor(s)
	if c == nil || err != nil {
		return nil, err
	}
	if c.Kind != kind {
		return nil, queryErrorf("cursor was issued for %s sessions; pass it to the same kind of query or drop it", c.Kind)
	}
	if c.Sort != sort {
		return nil, queryErrorf("cursor was issued for sort %q; repeat the query with that sort or drop the cursor", c.Sort)
	}
	return c, nil
}

// scanState 是一次查询的预算账本，由匹配函数在读正文时记账。
type scanState struct {
	budget        ScanBudget
	deadline      time.Time
	bodyBytes     int64
	partialBodies int
	// stoppable 为真时预算耗尽可以放弃当前会话，包括在条件之间因超时放弃。
	stoppable   bool
	interrupted bool
}

// newScanState 按 b 补齐默认值后开始计时。
func newScanState(b ScanBudget) *scanState {
	b = b.withDefaults()
	return &scanState{budget: b, deadline: b.clock().Add(b.Time)}
}

func (st *scanState) timeUp() bool { return !st.budget.clock().Before(st.deadline) }

func (st *scanState) exhausted() bool {
	return st.bodyBytes >= st.budget.TotalBodyBytes || st.timeUp()
}

// interrupt 在条件之间检查耗时预算，返回真时当前会话的比较结果作废。
func (st *scanState) interrupt() bool {
	if st.stoppable && st.timeUp() {
		st.interrupted = true
	}
	return st.interrupted
}

// takeBody 截出本条正文参与匹配的前段并记账。
func (st *scanState) takeBody(b []byte) []byte {
	if len(b) > st.budget.BodyBytesPerBody {
		b = b[:st.budget.BodyBytesPerBody]
		st.partialBodies++
	}
	st.bodyBytes += int64(len(b))
	return b
}

// queryItem 是一条待检查的会话在查询期间的只读视图。
type queryItem interface {
	itemID() string
	requestAt() time.Time
	// sortKey 是按耗时 / 大小排序时的键，只对已完成的会话有意义。
	sortKey(sort string) int64
	inProgress() bool
}

// querySource 是一类会话的查询入口。
type querySource[T queryItem, R any] struct {
	kind string
	// ids 是调用时刻的会话 ID 快照，最新优先。
	ids   []string
	load  func(id string) (T, bool)
	match func(T, *scanState) bool
	toRow func(T) R
}

// runQuery 在 ID 快照上逐条取会话匹配，不持有存储锁。
func runQuery[T queryItem, R any](src querySource[T, R], q SessionQuery) (QueryResult[R], error) {
	sort := q.Sort
	if sort == "" {
		sort = SortNewest
	}
	if !slices.Contains([]string{SortNewest, SortOldest, SortSlowest, SortLargest}, sort) {
		return QueryResult[R]{}, queryErrorf("unknown sort %q; use newest, oldest, slowest or largest", q.Sort)
	}
	if q.Filters.Pending && (sort == SortSlowest || sort == SortLargest) {
		return QueryResult[R]{}, queryErrorf("sort %q only ranks finished sessions and the pending filter keeps unfinished ones; use sort newest or oldest", sort)
	}
	limit := q.Limit
	if limit <= 0 {
		limit = defaultQueryLimit
	}
	limit = min(limit, maxQueryLimit)
	cur, err := decodeCursor(q.Cursor, src.kind, sort)
	if err != nil {
		return QueryResult[R]{}, err
	}
	st := newScanState(q.Budget)

	var items iter.Seq[T]
	if sort == SortNewest || sort == SortOldest {
		items = orderedCandidates(src.ids, src.load, sort, cur)
	} else {
		items = sortedCandidates(src.ids, src.load, sort, cur)
	}
	pg := pager[T, R]{src: src, sort: sort, limit: limit, st: st, now: q.now}
	res := pg.collect(items)
	res.PartialBodies = st.partialBodies
	if res.Rows == nil {
		res.Rows = []R{}
	}
	return res, nil
}

// orderedCandidates 按请求时间顺序给出游标之后的会话，逐条按需加载。
func orderedCandidates[T queryItem](ids []string, load func(string) (T, bool), sort string, cur *queryCursor) iter.Seq[T] {
	if sort == SortOldest {
		ids = slices.Clone(ids)
		slices.Reverse(ids)
	}
	var resumeAt time.Time
	if cur != nil {
		if i := slices.Index(ids, cur.ID); i >= 0 {
			ids = ids[i+1:]
		} else {
			resumeAt = time.Unix(0, cur.At)
		}
	}
	return func(yield func(T) bool) {
		for _, id := range ids {
			it, ok := load(id)
			if !ok || !resumeAt.IsZero() && !beyond(it.requestAt(), resumeAt, sort) {
				continue
			}
			if !yield(it) {
				return
			}
		}
	}
}

// beyond 判断按请求时间续接时 at 是否已越过游标位置。
func beyond(at, cursorAt time.Time, sort string) bool {
	if sort == SortOldest {
		return at.After(cursorAt)
	}
	return at.Before(cursorAt)
}

// sortedCandidates 按耗时或大小给出游标之后的已结束会话。排序键是元数据，先排好序再交给预算扫描，
// 扫描停下的位置因此就是排序位置，可以续扫。
func sortedCandidates[T queryItem](ids []string, load func(string) (T, bool), sort string, cur *queryCursor) iter.Seq[T] {
	items := make([]T, 0, len(ids))
	for _, id := range ids {
		if it, ok := load(id); ok && !it.inProgress() {
			items = append(items, it)
		}
	}
	slices.SortFunc(items, func(a, b T) int { return positionOf(a, sort).compare(positionOf(b, sort)) })
	if cur != nil {
		// 游标处的会话可能已被淘汰，按位置定位第一条排在它之后的会话。
		target := sortPosition{key: cur.Key, at: cur.At, id: cur.ID}
		pos, found := slices.BinarySearchFunc(items, target, func(it T, t sortPosition) int {
			return positionOf(it, sort).compare(t)
		})
		if found {
			pos++
		}
		items = items[pos:]
	}
	return slices.Values(items)
}

// sortPosition 是会话在耗时 / 大小排序里的位置：键降序，同键按请求时间新者在前，
// 再按 ID 定出全序，游标才能唯一定位。请求时间存成纳秒数，与游标里的一致：
// time.Time 带单调时钟读数，墙钟回拨后会与游标的比较结果不同。
type sortPosition struct {
	key int64
	at  int64
	id  string
}

func positionOf(it queryItem, sort string) sortPosition {
	return sortPosition{key: it.sortKey(sort), at: it.requestAt().UnixNano(), id: it.itemID()}
}

func (p sortPosition) compare(o sortPosition) int {
	if c := cmp.Compare(o.key, p.key); c != 0 {
		return c
	}
	if c := cmp.Compare(o.at, p.at); c != 0 {
		return c
	}
	return strings.Compare(p.id, o.id)
}

// pager 从候选会话里凑出一页结果。
type pager[T queryItem, R any] struct {
	src   querySource[T, R]
	sort  string
	limit int
	st    *scanState
	now   time.Time
}

// collect 凑满一页或预算耗尽时停下。每页的第一条总会比较完，翻页才有进展；
// 之后比较到一半超时的会话不算扫过，下一页从它开始。
func (p *pager[T, R]) collect(items iter.Seq[T]) QueryResult[R] {
	var res QueryResult[R]
	var last T
	var hits []T
	res.cursorAfter = func(row int) string { return p.cursorAt(hits[row]) }
	for it := range items {
		if len(res.Rows) == p.limit {
			res.NextCursor = p.cursorAt(last)
			break
		}
		p.st.stoppable = res.Scanned > 0
		if p.st.stoppable && p.st.exhausted() {
			res.Incomplete, res.NextCursor = true, p.cursorAt(last)
			break
		}
		hit := p.src.match(it, p.st)
		if p.st.interrupted {
			res.Incomplete, res.NextCursor = true, p.cursorAt(last)
			break
		}
		res.Scanned++
		last = it
		if hit {
			res.Rows = append(res.Rows, p.src.toRow(it))
			hits = append(hits, it)
		}
	}
	return res
}

func (p *pager[T, R]) cursorAt(it T) string {
	c := queryCursor{Kind: p.src.kind, Sort: p.sort, ID: it.itemID(), At: it.requestAt().UnixNano()}
	if p.sort == SortSlowest || p.sort == SortLargest {
		c.Key = it.sortKey(p.sort)
	}
	if !p.now.IsZero() {
		c.Now = p.now.UnixNano()
	}
	return c.encode()
}

// parseQueryTime 解析时间范围的一端：RFC3339，或 15m、2h 这样相对 now 的时长。
func parseQueryTime(s string, now time.Time) (time.Time, error) {
	s = strings.TrimSpace(s)
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	if d, err := time.ParseDuration(s); err == nil && d >= 0 {
		return now.Add(-d), nil
	}
	return time.Time{}, queryErrorf("invalid time %q; use RFC3339 (2026-01-02T15:04:05Z) or a duration ago such as 15m or 2h", s)
}
