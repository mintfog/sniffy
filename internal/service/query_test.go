// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package service

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"math/rand/v2"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mintfog/sniffy/internal/flow"
)

type vectorSession struct {
	ID             string            `json:"id"`
	Method         string            `json:"method"`
	URL            string            `json:"url"`
	Host           string            `json:"host"`
	Path           string            `json:"path"`
	Protocol       string            `json:"protocol"`
	ReqHTTPVersion string            `json:"reqHttpVersion"`
	ResHTTPVersion string            `json:"resHttpVersion"`
	State          string            `json:"state"`
	Status         *int              `json:"status"`
	ReqHeaders     map[string]string `json:"reqHeaders"`
	ResHeaders     map[string]string `json:"resHeaders"`
	ReqBody        string            `json:"reqBody"`
	ResBody        string            `json:"resBody"`
	Process        string            `json:"process"`
	ClientIP       string            `json:"clientIP"`
	Executions     []string          `json:"executions"`
	Biz            *flow.BizStatus   `json:"biz"`
	Error          string            `json:"error"`
	Modified       bool              `json:"modified"`
}

type vectorCase struct {
	Name       string           `json:"name"`
	Logic      string           `json:"logic"`
	Conditions []QueryCondition `json:"conditions"`
	Filters    QuickFilters     `json:"filters"`
	Expect     []string         `json:"expect"`
}

type searchVectors struct {
	Sessions []vectorSession `json:"sessions"`
	Cases    []vectorCase    `json:"cases"`
}

var vectorStates = map[string]flow.FlowState{
	"completed": flow.StateCompleted,
	"mocked":    flow.StateMocked,
	"blocked":   flow.StateBlocked,
	"error":     flow.StateErrored,
	"pending":   flow.StateAwaitingResponse,
}

func (vs vectorSession) flow(at time.Time) *flow.Flow {
	f := flow.New(vs.Protocol)
	f.ID = vs.ID
	f.State = vectorStates[vs.State]
	f.Error = vs.Error
	f.Modified = vs.Modified
	f.Biz = vs.Biz
	f.Timing.RequestAt = at
	f.Request = &flow.Request{
		Method: vs.Method, URL: vs.URL, Host: vs.Host, Path: vs.Path, Proto: vs.ReqHTTPVersion,
		Header: multiHeaders(vs.ReqHeaders), Body: []byte(vs.ReqBody), ClientIP: vs.ClientIP,
	}
	if vs.Status != nil {
		f.Response = &flow.Response{
			Status: *vs.Status, Proto: vs.ResHTTPVersion, Header: multiHeaders(vs.ResHeaders), Body: []byte(vs.ResBody),
		}
	}
	for _, name := range vs.Executions {
		f.Executions = append(f.Executions, flow.Execution{Kind: "rule", ID: name, Name: name})
	}
	if vs.Process != "" {
		f.SetProcess(&flow.ProcessInfo{Name: vs.Process})
	}
	return f
}

func multiHeaders(h map[string]string) map[string][]string {
	out := map[string][]string{}
	for k, v := range h {
		out[k] = []string{v}
	}
	return out
}

// storeFlow 按会话状态入库：进行中的会话只留发布时的快照。
func storeFlow(s *Service, f *flow.Flow) {
	if f.State == flow.StatePending || f.State == flow.StateAwaitingResponse || f.State == flow.StatePausedAtBreakpoint {
		p := publish(f)
		s.sessions.putWithPending(f, &p)
		return
	}
	s.sessions.put(f)
}

func loadVectors(t *testing.T) searchVectors {
	t.Helper()
	data, err := os.ReadFile("testdata/search_vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var v searchVectors
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

// matchingValue 取出一个在 s 上命中正向匹配方式的值，同时改变大小写以覆盖大小写不敏感。
func matchingValue(op, s string) string {
	switch positiveOp(op) {
	case "contains":
		return strings.ToUpper(s[1 : len(s)-1])
	case "equals":
		return strings.ToUpper(s)
	case "startsWith":
		return strings.ToUpper(s[:2])
	case "endsWith":
		return strings.ToUpper(s[len(s)-2:])
	case "wildcard":
		return strings.ToUpper(s[:1]) + "*" + "?"
	}
	return "^" + regexp.QuoteMeta(strings.ToUpper(s[:2]))
}

// checkVectorFile 核对给前端用的向量文件与 v 的 JSON 是否一致，-update-vectors 时改为写入。
func checkVectorFile(t *testing.T, path string, v any) {
	t.Helper()
	want, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	want = append(want, '\n')
	if *updateVectors {
		if err := os.WriteFile(path, want, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("%s 与向量不一致，运行 go test ./internal/service -run SharedVectors -update-vectors 重新生成", path)
	}
}

// vectorBodyHits 是向量里一个正文条件经 SearchSessionBodies 命中的会话，前端向量测试拿它当后端的答复。
type vectorBodyHits struct {
	Side  string   `json:"side"`
	Op    string   `json:"op"`
	Value string   `json:"value"`
	IDs   []string `json:"ids"`
}

// bodyHitsForVectors 与界面一样：取反的条件按正向方式查询，取值去掉首尾空白，对所有会话问一次。
func bodyHitsForVectors(t *testing.T, s *Service, cases []vectorCase, ids []string) []vectorBodyHits {
	t.Helper()
	sides := map[string]string{"reqBody": BodySideRequest, "resBody": BodySideResponse}
	out := []vectorBodyHits{}
	seen := map[[3]string]bool{}
	for _, c := range cases {
		for _, cond := range c.Conditions {
			side, ok := sides[cond.Field]
			if !ok {
				continue
			}
			q := vectorBodyHits{Side: side, Op: positiveOp(cond.Op), Value: strings.TrimSpace(cond.Value)}
			key := [3]string{q.Side, q.Op, q.Value}
			if seen[key] {
				continue
			}
			seen[key] = true
			hits, err := s.SearchSessionBodies(BodySearch{Side: q.Side, Op: q.Op, Value: q.Value, IDs: ids})
			if err != nil {
				t.Fatalf("SearchSessionBodies(%+v): %v", q, err)
			}
			q.IDs = hits
			out = append(out, q)
		}
	}
	return out
}

func queryIDs(t *testing.T, s *Service, q SessionQuery) []string {
	t.Helper()
	res, err := s.QuerySessions(q)
	if err != nil {
		t.Fatalf("QuerySessions: %v", err)
	}
	ids := make([]string, 0, len(res.Rows))
	for _, r := range res.Rows {
		ids = append(ids, r.ID)
	}
	return ids
}

var updateVectors = flag.Bool("update-vectors", false, "重新生成 testdata 下给前端用的向量文件")

const (
	vectorDTOFile      = "testdata/search_vectors_dto.json"
	vectorBodyHitsFile = "testdata/search_vectors_bodies.json"
)

// TestQuerySessionsSharedVectors 与前端 searchVectors.test.ts 跑同一份向量。
// 前端用的会话摘要由这里经 SessionDTO 生成，正文条件的命中由这里经 SearchSessionBodies 生成。
func TestQuerySessionsSharedVectors(t *testing.T) {
	v := loadVectors(t)
	s := newTestService(t)
	base := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	dtos := make([]HTTPSessionDTO, 0, len(v.Sessions))
	ids := make([]string, 0, len(v.Sessions))
	for i, vs := range v.Sessions {
		f := vs.flow(base.Add(time.Duration(i) * time.Second))
		dtos = append(dtos, SessionDTO(f))
		ids = append(ids, f.ID)
		storeFlow(s, f)
	}
	checkVectorFile(t, vectorDTOFile, dtos)
	checkVectorFile(t, vectorBodyHitsFile, bodyHitsForVectors(t, s, v.Cases, ids))
	covered := map[string]bool{}
	for _, c := range v.Cases {
		for _, cond := range c.Conditions {
			covered[cond.Field+"/"+cond.Op] = true
			covered["field:"+cond.Field] = true
			covered["op:"+cond.Op] = true
		}
		t.Run(c.Name, func(t *testing.T) {
			got := queryIDs(t, s, SessionQuery{Conditions: c.Conditions, Or: c.Logic == "or", Filters: c.Filters, Limit: maxQueryLimit})
			slices.Sort(got)
			want := slices.Clone(c.Expect)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Fatalf("命中 %v，期望 %v", got, want)
			}
		})
	}
	for _, f := range SearchFields {
		if !covered["field:"+f] {
			t.Errorf("向量没有覆盖字段 %s", f)
		}
	}
	for _, op := range SearchOps {
		if !covered["op:"+op] {
			t.Errorf("向量没有覆盖匹配方式 %s", op)
		}
	}
}

// TestQuerySessionsEveryFieldAndOp 对每个字段逐一跑全部匹配方式：
// 取自该字段文本的值与一个不出现的值，各断言一次命中与否。
func TestQuerySessionsEveryFieldAndOp(t *testing.T) {
	s := newTestService(t)
	f := flow.New(flow.ProtoHTTPS)
	f.ID = "x"
	f.State = flow.StateErrored
	f.Error = "boom error"
	f.Biz = &flow.BizStatus{Code: "BOOMCODE", Message: "boom message"}
	f.Executions = []flow.Execution{{Kind: "rule", ID: "r1", Name: "boomrule"}}
	f.Request = &flow.Request{
		Method: "BOOM", URL: "https://boomhost.test/boompath", Host: "boomhost.test", Path: "/boompath", ClientIP: "10.0.0.9",
		Header: map[string][]string{"Content-Type": {"boom/req"}}, Body: []byte("boom request"),
	}
	f.Response = &flow.Response{Status: 599, Header: map[string][]string{"Content-Type": {"boom/res"}}, Body: []byte("boom response")}
	f.SetProcess(&flow.ProcessInfo{Name: "boomproc"})
	s.sessions.put(f)

	text := map[string]string{
		"all": "BOOM", "url": "https://boomhost.test/boompath", "host": "boomhost.test", "path": "/boompath",
		"method": "BOOM", "status": "599", "bizCode": "BOOMCODE", "bizMessage": "boom message",
		"reqType": "boom/req", "resType": "boom/res", "reqHeader": "Content-Type: boom/req", "resHeader": "Content-Type: boom/res",
		"reqBody": "boom request", "resBody": "boom response", "process": "boomproc", "clientIP": "10.0.0.9",
		"execution": "boomrule", "error": "boom error",
	}
	hits := func(t *testing.T, c QueryCondition) bool {
		return len(queryIDs(t, s, SessionQuery{Conditions: []QueryCondition{c}})) == 1
	}
	for _, field := range SearchFields {
		for _, op := range SearchOps {
			t.Run(field+"/"+op, func(t *testing.T) {
				negated := positiveOp(op) != op
				if got := hits(t, QueryCondition{Field: field, Op: op, Value: matchingValue(op, text[field])}); got == negated {
					t.Errorf("取自字段的值：命中=%v", got)
				}
				if got := hits(t, QueryCondition{Field: field, Op: op, Value: "zzz"}); got != negated {
					t.Errorf("不出现的值：命中=%v", got)
				}
			})
		}
	}
}

func TestQuerySessionsPendingUsesSnapshotOnly(t *testing.T) {
	s := newTestService(t)
	f := newFlow("p", withRequestBody([]byte("secret-body")))
	f.State = flow.StateAwaitingResponse
	storeFlow(s, f)
	// 转发 goroutine 之后改写 Flow，查询只能看到已发布的快照。
	f.Request.Method = "PATCH"
	f.Response = &flow.Response{Status: 500, Body: []byte("late")}

	if got := queryIDs(t, s, SessionQuery{Conditions: []QueryCondition{{Field: "method", Op: "equals", Value: "GET"}}}); len(got) != 1 {
		t.Fatalf("快照里是 GET，命中 %v", got)
	}
	if got := queryIDs(t, s, SessionQuery{Conditions: []QueryCondition{{Field: "reqBody", Op: "contains", Value: "secret"}}}); len(got) != 0 {
		t.Fatalf("进行中的会话不读正文，命中 %v", got)
	}
	res, err := s.QuerySessions(SessionQuery{Filters: QuickFilters{Pending: true}})
	if err != nil || len(res.Rows) != 1 || res.Rows[0].Status != 0 || !slices.Contains(res.Rows[0].Flags, "pending") {
		t.Fatalf("pending 行 = %+v, err=%v", res.Rows, err)
	}
}

func putCompleted(s *Service, id string, at time.Time, opts ...flowOpt) {
	f := newFlow(id, opts...)
	f.State = flow.StateCompleted
	f.Timing.RequestAt = at
	if f.Response == nil {
		f.Response = &flow.Response{Status: 200, Header: map[string][]string{}}
	}
	s.sessions.put(f)
}

func TestQuerySessionsPagingUnderWrites(t *testing.T) {
	for _, sort := range []string{SortNewest, SortOldest, SortSlowest, SortLargest} {
		t.Run(sort, func(t *testing.T) {
			s := newTestService(t)
			base := time.Now()
			n := 0
			add := func() {
				n++
				id := fmt.Sprintf("id%03d", n)
				putCompleted(s, id, base.Add(time.Duration(n)*time.Millisecond), func(f *flow.Flow) {
					f.Timing.DurationMs = int64(n % 7)
					f.Response = &flow.Response{Status: 200, Body: make([]byte, n%5)}
				})
			}
			for range 50 {
				add()
			}
			before := map[string]bool{}
			for _, id := range s.sessions.ids() {
				before[id] = true
			}
			seen := map[string]int{}
			cursor := ""
			for page := 0; ; page++ {
				res, err := s.QuerySessions(SessionQuery{Sort: sort, Limit: 7, Cursor: cursor})
				if err != nil {
					t.Fatal(err)
				}
				for _, r := range res.Rows {
					seen[r.ID]++
				}
				// 每翻一页都追加新会话。
				for range 3 {
					add()
				}
				if res.NextCursor == "" {
					break
				}
				cursor = res.NextCursor
				if page > 100 {
					t.Fatal("翻页没有结束")
				}
			}
			for id := range before {
				if seen[id] != 1 {
					t.Fatalf("翻页开始前就有的 %s 出现 %d 次", id, seen[id])
				}
			}
			for id, c := range seen {
				if c != 1 {
					t.Fatalf("%s 重复 %d 次", id, c)
				}
			}
		})
	}
}

func TestQuerySessionsCursorAfterEviction(t *testing.T) {
	s := newTestService(t)
	s.sessions.setCap(10)
	base := time.Now()
	for i := range 10 {
		putCompleted(s, fmt.Sprintf("a%d", i), base.Add(time.Duration(i)*time.Second))
	}
	res, err := s.QuerySessions(SessionQuery{Sort: SortNewest, Limit: 8})
	if err != nil || res.NextCursor == "" {
		t.Fatalf("第一页 %+v %v", res, err)
	}
	last := res.Rows[len(res.Rows)-1].ID // a2
	// 再写入 9 条，游标所在的 a2 被淘汰，只剩 a9 及更新的会话。
	for i := 10; i < 19; i++ {
		putCompleted(s, fmt.Sprintf("a%d", i), base.Add(time.Duration(i)*time.Second))
	}
	if _, ok := s.sessions.get(last); ok {
		t.Fatalf("%s 应已被淘汰", last)
	}
	res, err = s.QuerySessions(SessionQuery{Sort: SortNewest, Limit: 8, Cursor: res.NextCursor})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Rows) != 0 {
		t.Fatalf("比游标更旧的会话都已淘汰，按请求时间续接应为空，得到 %+v", res.Rows)
	}

	// 最早优先时游标被淘汰：从剩余最早的继续，不跳过、不重复。
	s2 := newTestService(t)
	s2.sessions.setCap(5)
	for i := range 5 {
		putCompleted(s2, fmt.Sprintf("b%d", i), base.Add(time.Duration(i)*time.Second))
	}
	res, _ = s2.QuerySessions(SessionQuery{Sort: SortOldest, Limit: 2})
	for i := 5; i < 8; i++ {
		putCompleted(s2, fmt.Sprintf("b%d", i), base.Add(time.Duration(i)*time.Second))
	}
	got := []string{}
	res, _ = s2.QuerySessions(SessionQuery{Sort: SortOldest, Limit: 10, Cursor: res.NextCursor})
	for _, r := range res.Rows {
		got = append(got, r.ID)
	}
	if want := []string{"b3", "b4", "b5", "b6", "b7"}; !slices.Equal(got, want) {
		t.Fatalf("续接 %v，期望 %v", got, want)
	}
}

// tickingClock 每读一次前进 1ms，扫描在读第二次钟时就超出 1ns 的耗时预算。
func tickingClock() func() time.Time {
	now := time.Now()
	return func() time.Time {
		now = now.Add(time.Millisecond)
		return now
	}
}

func TestQuerySessionsScanBudget(t *testing.T) {
	s := newTestService(t)
	base := time.Now()
	body := strings.Repeat("a", 1000) + "needle"
	for i := range 20 {
		putCompleted(s, fmt.Sprintf("b%02d", i), base.Add(time.Duration(i)*time.Second), withRequestBody([]byte(body)))
	}
	cond := []QueryCondition{{Field: "reqBody", Op: "contains", Value: "needle"}}

	t.Run("每条正文上限只搜前段", func(t *testing.T) {
		res, err := s.QuerySessions(SessionQuery{Conditions: cond, Budget: ScanBudget{BodyBytesPerBody: 500}})
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Rows) != 0 || res.PartialBodies != 20 || res.Incomplete {
			t.Fatalf("rows=%d partial=%d incomplete=%v", len(res.Rows), res.PartialBodies, res.Incomplete)
		}
	})
	t.Run("合计上限耗尽时返回已扫描部分并可续扫", func(t *testing.T) {
		var all []string
		cursor := ""
		for range 20 {
			res, err := s.QuerySessions(SessionQuery{Conditions: cond, Cursor: cursor, Budget: ScanBudget{TotalBodyBytes: 3000}})
			if err != nil {
				t.Fatal(err)
			}
			for _, r := range res.Rows {
				all = append(all, r.ID)
			}
			if !res.Incomplete {
				break
			}
			if res.Scanned != 3 || res.NextCursor == "" {
				t.Fatalf("预算 3000 字节应扫 3 条后停下，scanned=%d cursor=%q", res.Scanned, res.NextCursor)
			}
			cursor = res.NextCursor
		}
		if len(all) != 20 {
			t.Fatalf("续扫累计命中 %d 条，期望 20", len(all))
		}
	})
	t.Run("按耗时排序时预算耗尽也能按全局顺序续扫", func(t *testing.T) {
		var got []string
		cursor := ""
		for range 20 {
			res, err := s.QuerySessions(SessionQuery{Conditions: cond, Sort: SortSlowest, Limit: 2, Cursor: cursor, Budget: ScanBudget{TotalBodyBytes: 3000}})
			if err != nil {
				t.Fatal(err)
			}
			for _, r := range res.Rows {
				got = append(got, r.ID)
			}
			if res.NextCursor == "" {
				break
			}
			cursor = res.NextCursor
		}
		// 耗时都为 0，同键按请求时间新者在前。
		want := make([]string, 0, 20)
		for i := 19; i >= 0; i-- {
			want = append(want, fmt.Sprintf("b%02d", i))
		}
		if !slices.Equal(got, want) {
			t.Fatalf("续扫累计 %v，期望 %v", got, want)
		}
	})
	t.Run("同一正文被多个条件引用只记一次账", func(t *testing.T) {
		twice := []QueryCondition{{Field: "reqBody", Op: "notContains", Value: "x"}, {Field: "reqBody", Op: "notContains", Value: "y"}}
		res, err := s.QuerySessions(SessionQuery{Conditions: twice, Budget: ScanBudget{BodyBytesPerBody: 500, TotalBodyBytes: 500 * 20}})
		if err != nil {
			t.Fatal(err)
		}
		if res.Incomplete || res.Scanned != 20 || res.PartialBodies != 20 {
			t.Fatalf("incomplete=%v scanned=%d partial=%d", res.Incomplete, res.Scanned, res.PartialBodies)
		}
	})
	t.Run("耗时上限", func(t *testing.T) {
		res, err := s.QuerySessions(SessionQuery{Conditions: cond, Budget: ScanBudget{Time: time.Nanosecond, now: tickingClock()}})
		if err != nil {
			t.Fatal(err)
		}
		if !res.Incomplete || res.Scanned == 20 {
			t.Fatalf("incomplete=%v scanned=%d", res.Incomplete, res.Scanned)
		}
	})
	t.Run("只有快捷筛选时同样受耗时上限，每页至少扫一条", func(t *testing.T) {
		q := SessionQuery{Filters: QuickFilters{Content: "text"}, Budget: ScanBudget{Time: time.Nanosecond, now: tickingClock()}}
		scanned := 0
		for pages := 0; ; pages++ {
			if pages == 20 {
				t.Fatalf("20 页后仍未扫完，累计扫过 %d 条", scanned)
			}
			res, err := s.QuerySessions(q)
			if err != nil {
				t.Fatal(err)
			}
			if res.Scanned != 1 {
				t.Fatalf("第 %d 页扫过 %d 条，耗时预算为 1ns 时应只扫一条", pages+1, res.Scanned)
			}
			scanned += res.Scanned
			if res.NextCursor == "" {
				break
			}
			if !res.Incomplete {
				t.Fatalf("第 %d 页没有标明未扫完", pages+1)
			}
			q.Cursor = res.NextCursor
		}
		if scanned != 20 {
			t.Fatalf("累计扫过 %d 条，期望 20", scanned)
		}
	})
}

// 按耗时 / 大小排序只排已完成的会话：进行中的会话在两页之间完成会改变排序键，排进来会造成遗漏。
func TestQuerySessionsSortedSkipsInProgress(t *testing.T) {
	s := newTestService(t)
	base := time.Now()
	for i := range 6 {
		putCompleted(s, fmt.Sprintf("c%d", i), base.Add(time.Duration(i)*time.Second), func(f *flow.Flow) { f.Timing.DurationMs = int64(i) })
	}
	p := newFlow("p")
	p.State = flow.StateAwaitingResponse
	p.Timing.RequestAt = base.Add(time.Minute)
	storeFlow(s, p)

	for _, sort := range []string{SortSlowest, SortLargest} {
		got := queryIDs(t, s, SessionQuery{Sort: sort, Limit: maxQueryLimit})
		if slices.Contains(got, "p") || len(got) != 6 {
			t.Fatalf("%s: %v", sort, got)
		}
	}
	s.ws.put(&flow.WSSession{ID: "open", URL: "wss://a.example/", Status: "open", StartTime: base, TotalSize: 9})
	s.ws.put(&flow.WSSession{ID: "closed", URL: "wss://a.example/", Status: "closed", StartTime: base, TotalSize: 1})
	res, err := s.QueryWSSessions(SessionQuery{Sort: SortLargest})
	if err != nil || len(res.Rows) != 1 || res.Rows[0].ID != "closed" {
		t.Fatalf("WebSocket largest: %+v %v", res.Rows, err)
	}
}

// 头部条件与界面一致只看每个头的首值：界面的会话 DTO 每个头只带首值。
func TestQuerySessionsHeaderFirstValueOnly(t *testing.T) {
	s := newTestService(t)
	putCompleted(s, "x", time.Now(), func(f *flow.Flow) {
		f.Response = &flow.Response{Status: 200, Header: map[string][]string{"Vary": {"Accept", "Origin"}}}
	})
	if got := queryIDs(t, s, SessionQuery{Conditions: []QueryCondition{{Field: "resHeader", Op: "contains", Value: "origin"}}}); len(got) != 0 {
		t.Fatalf("第二个值不参与匹配：%v", got)
	}
	if got := queryIDs(t, s, SessionQuery{Conditions: []QueryCondition{{Field: "resHeader", Op: "equals", Value: "vary: accept"}}}); len(got) != 1 {
		t.Fatalf("首值应命中：%v", got)
	}
}

// 正文匹配的耗时与正文长度线性相关：长条件值配上重复字符的正文不能拖垮扫描预算。
func TestQuerySessionsLinearBodyMatch(t *testing.T) {
	s := newTestService(t)
	body := []byte(strings.Repeat("a", 256<<10))
	for i := range 8 {
		putCompleted(s, fmt.Sprintf("l%d", i), time.Now(), withRequestBody(body))
	}
	long := strings.Repeat("a", maxConditionValue-1) + "b"
	for _, c := range []QueryCondition{
		{Field: "reqBody", Op: "contains", Value: long},
		{Field: "reqBody", Op: "wildcard", Value: "*" + long[2:] + "*"},
	} {
		start := time.Now()
		if got := queryIDs(t, s, SessionQuery{Conditions: []QueryCondition{c}}); len(got) != 0 {
			t.Fatalf("%s 不应命中：%v", c.Op, got)
		}
		if d := time.Since(start); d > time.Second {
			t.Fatalf("%s 扫 8 条 256 KiB 正文耗时 %v", c.Op, d)
		}
	}
	_, err := s.QuerySessions(SessionQuery{Conditions: []QueryCondition{{Field: "url", Op: "contains", Value: long + "x"}}})
	var qe *QueryError
	if !errors.As(err, &qe) {
		t.Fatalf("超长条件值应被拒绝：%v", err)
	}
}

// 构造器与重发经 ImportFlowStarted 入库，没有发布快照；它们同样算进行中的会话。
func TestQuerySessionsImportedInProgress(t *testing.T) {
	s := newTestService(t)
	putCompleted(s, "done", time.Now())
	f := newFlow("composer")
	f.State = flow.StateAwaitingResponse
	f.Timing.RequestAt = time.Now()
	s.ImportFlowStarted(f)

	res, err := s.QuerySessions(SessionQuery{Filters: QuickFilters{Pending: true}})
	if err != nil || len(res.Rows) != 1 || res.Rows[0].ID != "composer" || !slices.Contains(res.Rows[0].Flags, "pending") {
		t.Fatalf("pending 筛选：%+v %v", res.Rows, err)
	}
	if got := queryIDs(t, s, SessionQuery{Sort: SortSlowest}); !slices.Equal(got, []string{"done"}) {
		t.Fatalf("slowest 应排除进行中的会话：%v", got)
	}
}

// JSON 嗅探的长度上限与界面一样按 UTF-16 码元计：多字节字符的正文按字节会超出上限。
func TestQuerySessionsJSONSniffCountsUTF16(t *testing.T) {
	s := newTestService(t)
	body := []byte(`{"text":"` + strings.Repeat("汉", 100_000) + `"}`)
	putCompleted(s, "cn", time.Now(), func(f *flow.Flow) {
		f.Response = &flow.Response{Status: 200, Header: map[string][]string{"Content-Type": {"text/plain"}}, Body: body}
	})
	if got := queryIDs(t, s, SessionQuery{Filters: QuickFilters{Content: "json"}}); len(got) != 1 {
		t.Fatalf("%d 字节、UTF-16 长度在上限内的 JSON 应归为 json：%v", len(body), got)
	}
}

func TestQuerySessionsSortsAndFilters(t *testing.T) {
	s := newTestService(t)
	base := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	putCompleted(s, "slow", base, func(f *flow.Flow) {
		f.Timing.DurationMs = 900
		f.Modified = true
		f.SetProcess(&flow.ProcessInfo{Name: "Code.exe"})
	})
	putCompleted(s, "big", base.Add(time.Minute), func(f *flow.Flow) {
		f.Response = &flow.Response{Status: 200, Body: make([]byte, 4096)}
	})
	putCompleted(s, "new", base.Add(2*time.Minute))

	ids := func(q SessionQuery) []string { return queryIDs(t, s, q) }
	if got := ids(SessionQuery{Sort: SortSlowest, Limit: 1}); !slices.Equal(got, []string{"slow"}) {
		t.Fatalf("slowest %v", got)
	}
	if got := ids(SessionQuery{Sort: SortLargest, Limit: 1}); !slices.Equal(got, []string{"big"}) {
		t.Fatalf("largest %v", got)
	}
	if got := ids(SessionQuery{Sort: SortOldest}); !slices.Equal(got, []string{"slow", "big", "new"}) {
		t.Fatalf("oldest %v", got)
	}
	since := base.Add(30 * time.Second)
	if got := ids(SessionQuery{Filters: QuickFilters{Since: since, Until: base.Add(90 * time.Second)}}); !slices.Equal(got, []string{"big"}) {
		t.Fatalf("time range %v", got)
	}
	if got := ids(SessionQuery{Filters: QuickFilters{Process: "code"}}); !slices.Equal(got, []string{"slow"}) {
		t.Fatalf("process %v", got)
	}
	if got := ids(SessionQuery{Filters: QuickFilters{Process: "ode"}}); len(got) != 0 {
		t.Fatalf("进程名按全名比较，不做子串匹配：%v", got)
	}
	if got := ids(SessionQuery{Filters: QuickFilters{Modified: true}}); !slices.Equal(got, []string{"slow"}) {
		t.Fatalf("modified %v", got)
	}
}

func TestQuerySessionsRejectsBadInput(t *testing.T) {
	s := newTestService(t)
	cases := []SessionQuery{
		{Conditions: []QueryCondition{{Field: "mark", Op: "equals", Value: "red"}}},
		{Conditions: []QueryCondition{{Field: "url", Op: "like", Value: "x"}}},
		{Conditions: []QueryCondition{{Field: "url", Op: "regex", Value: "("}}},
		{Filters: QuickFilters{Content: "pdf"}},
		{Sort: "fastest"},
		{Cursor: "!!"},
		{Cursor: queryCursor{Kind: QueryKindHTTP, Sort: SortSlowest, ID: "x"}.encode()},
		{Sort: SortSlowest, Filters: QuickFilters{Pending: true}},
		{Sort: SortLargest, Filters: QuickFilters{Pending: true}},
	}
	for i, q := range cases {
		_, err := s.QuerySessions(q)
		var qe *QueryError
		if !errors.As(err, &qe) {
			t.Errorf("case %d: err=%v", i, err)
		}
	}
	tooMany := make([]QueryCondition, maxConditions+1)
	for i := range tooMany {
		tooMany[i] = QueryCondition{Field: "url", Op: "contains", Value: "x"}
	}
	if _, err := s.QuerySessions(SessionQuery{Conditions: tooMany}); err == nil {
		t.Error("条件条数超过上限应被拒绝")
	}
	wsCursor := queryCursor{Kind: QueryKindWebSocket, Sort: SortNewest, ID: "w"}.encode()
	if _, err := s.QuerySessions(SessionQuery{Cursor: wsCursor}); err == nil {
		t.Error("WebSocket 查询的游标不能用于 HTTP 查询")
	}
	if _, err := s.QueryWSSessions(SessionQuery{Conditions: []QueryCondition{{Field: "resBody", Op: "contains", Value: "x"}}}); err == nil {
		t.Error("WebSocket 查询应拒绝正文字段")
	}
	if _, err := s.QueryStreamSessions(SessionQuery{Filters: QuickFilters{Status: "5xx"}}); err == nil {
		t.Error("流式会话查询应拒绝状态芯片")
	}
	if _, err := s.QueryWSSessions(SessionQuery{Sort: SortSlowest, Filters: QuickFilters{Pending: true}}); err == nil {
		t.Error("按耗时排序只含已结束的会话，与进行中筛选合用应被拒绝")
	}
}

func TestQueryMessageSessions(t *testing.T) {
	s := newTestService(t)
	base := time.Now()
	end := base.Add(time.Second)
	s.ws.put(&flow.WSSession{ID: "w1", URL: "wss://chat.example.com/socket?room=1", Status: "closed", StartTime: base, EndTime: &end, MessageCount: 3})
	s.ws.put(&flow.WSSession{ID: "w2", URL: "wss://other.example.org/", Status: "open", StartTime: base.Add(time.Second),
		Process: &flow.ProcessInfo{Name: "node"}})
	s.stream.put(&flow.StreamSession{ID: "st", URL: "https://api.example.com/v1/chat", Kind: "sse", Method: "POST", StatusCode: 200, Status: "closed", StartTime: base})

	res, err := s.QueryWSSessions(SessionQuery{Conditions: []QueryCondition{{Field: "path", Op: "equals", Value: "/socket?room=1"}}})
	if err != nil || len(res.Rows) != 1 || res.Rows[0].ID != "w1" || res.Rows[0].Messages != 3 {
		t.Fatalf("%+v %v", res, err)
	}
	res, _ = s.QueryWSSessions(SessionQuery{Filters: QuickFilters{Pending: true, Process: "node"}})
	if len(res.Rows) != 1 || res.Rows[0].ID != "w2" {
		t.Fatalf("open + process: %+v", res.Rows)
	}
	res, _ = s.QueryWSSessions(SessionQuery{Conditions: []QueryCondition{{Field: "all", Op: "equals", Value: "ws"}}})
	if len(res.Rows) != 2 {
		t.Fatalf("WebSocket 行的方法是 WS：%+v", res.Rows)
	}
	res, err = s.QueryStreamSessions(SessionQuery{Conditions: []QueryCondition{{Field: "method", Op: "equals", Value: "post"}, {Field: "status", Op: "equals", Value: "200"}}})
	if err != nil || len(res.Rows) != 1 || res.Rows[0].Kind != "sse" {
		t.Fatalf("%+v %v", res, err)
	}
}

// TestQuerySessionsTimeBudgetWithinSession：耗时预算在条件之间也检查。最新的一条很快比较完，
// 下一条正文很大、条件很重，这一页应在预算附近停下，那条留到下一页从头比较。
func TestQuerySessionsTimeBudgetWithinSession(t *testing.T) {
	s := newTestService(t)
	big := withRequestBody([]byte(strings.Repeat("a", 256<<10)))
	now := time.Now()
	putCompleted(s, "heavy1", now.Add(-2*time.Second), big)
	putCompleted(s, "heavy2", now.Add(-time.Second), big)
	putCompleted(s, "light", now, withRequestBody([]byte("a")))
	conds := make([]QueryCondition, maxConditions)
	for i := range conds {
		conds[i] = QueryCondition{Field: "reqBody", Op: "notRegex", Value: fmt.Sprintf("(?:a|b){3}c%d", i%10)}
	}
	q := SessionQuery{Conditions: conds, Budget: ScanBudget{Time: 30 * time.Millisecond}}

	start := time.Now()
	first, err := s.QuerySessions(q)
	if err != nil {
		t.Fatal(err)
	}
	firstTook := time.Since(start)
	if !first.Incomplete || first.Scanned != 1 || first.NextCursor == "" {
		t.Fatalf("第一页应只扫完 light 并标明没扫完：%+v", first)
	}

	var seen []string
	for pages, cursor := 0, first.NextCursor; cursor != ""; pages++ {
		if pages == 10 {
			t.Fatalf("续扫 10 页仍未结束，已得到 %v", seen)
		}
		q.Cursor = cursor
		start := time.Now()
		page, err := s.QuerySessions(q)
		if err != nil {
			t.Fatal(err)
		}
		// 第二页的第一条 heavy2 必须比较完，它的耗时就是一整条重会话的代价。
		if pages == 0 && 2*firstTook > time.Since(start) {
			t.Fatalf("第一页耗时 %v，接近比较一整条重会话的 %v，单条会话内没有按预算停下", firstTook, time.Since(start))
		}
		for _, r := range page.Rows {
			seen = append(seen, r.ID)
		}
		cursor = page.NextCursor
	}
	if want := []string{"heavy2", "heavy1"}; !slices.Equal(seen, want) {
		t.Fatalf("续扫得到 %v，期望 %v", seen, want)
	}
}

// 正文能否参与搜索与界面的 DTO 预览一致，看整条正文而不是截取的前段。
func TestQuerySessionsSearchableBodyMatchesPreview(t *testing.T) {
	s := newTestService(t)
	limit := DefaultScanBudget.BodyBytesPerBody
	bodies := map[string][]byte{
		"halfRuneAtEnd":    []byte("hello needle\xe4\xb8"),
		"invalidAfterCut":  append([]byte("needle "+strings.Repeat("a", limit)), 0xff),
		"cutInsideRune":    []byte("needle " + strings.Repeat("a", limit-8) + "加急"),
		"plainUnderTheCap": []byte("needle"),
	}
	now := time.Now()
	for id, b := range bodies {
		putCompleted(s, id, now, withRequestBody(b))
	}
	got := queryIDs(t, s, SessionQuery{Conditions: []QueryCondition{{Field: "reqBody", Op: "contains", Value: "needle"}}, Limit: maxQueryLimit})
	var want []string
	for id, b := range bodies {
		if strings.Contains(flow.BodyPreview(b, 0), "needle") {
			want = append(want, id)
		}
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("命中 %v，界面预览能搜到的是 %v", got, want)
	}
	if len(want) != 2 {
		t.Fatalf("样本应有两条可搜：%v", want)
	}
	// 截在多字节字符中间时去掉残留的半个字符，截取的前段以 a 结尾。
	tail := queryIDs(t, s, SessionQuery{Conditions: []QueryCondition{{Field: "reqBody", Op: "endsWith", Value: "a"}}})
	if !slices.Equal(tail, []string{"cutInsideRune"}) {
		t.Fatalf("endsWith a 命中 %v", tail)
	}
}

func TestQuerySessionsBoundedMatchCost(t *testing.T) {
	s := newTestService(t)
	putCompleted(s, "u", time.Now(), withRequestBody([]byte(strings.Repeat("É", 128<<10))))
	start := time.Now()
	long := strings.Repeat("é", 510) + "x"
	for _, op := range []string{"contains", "endsWith", "equals", "startsWith"} {
		if got := queryIDs(t, s, SessionQuery{Conditions: []QueryCondition{{Field: "reqBody", Op: op, Value: long}}}); len(got) != 0 {
			t.Fatalf("%s 不应命中：%v", op, got)
		}
	}
	if got := queryIDs(t, s, SessionQuery{Conditions: []QueryCondition{{Field: "reqBody", Op: "contains", Value: "éé"}}}); len(got) != 1 {
		t.Fatalf("非 ASCII 取值不区分大小写：%v", got)
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("非 ASCII 字面量匹配耗时 %v", d)
	}
	for _, c := range []QueryCondition{
		{Field: "url", Op: "regex", Value: "(?:a|b){1000}c"},
		{Field: "url", Op: "wildcard", Value: "*" + strings.Repeat("a", maxGlobWildSegment) + "?*"},
	} {
		_, err := s.QuerySessions(SessionQuery{Conditions: []QueryCondition{c}})
		var qe *QueryError
		if !errors.As(err, &qe) {
			t.Errorf("%s %q 计算量超限应被拒绝：%v", c.Op, c.Value[:20], err)
		}
	}
}

// TestGlobMatchAgainstBacktracking 拿界面同款的双指针回溯算法做参照，随机比对整串匹配结果。
func TestGlobMatchAgainstBacktracking(t *testing.T) {
	reference := func(pattern, text []rune) bool {
		p, x, star, mark := 0, 0, -1, 0
		for x < len(text) {
			switch {
			case p < len(pattern) && (pattern[p] == '?' || pattern[p] == text[x]):
				p++
				x++
			case p < len(pattern) && pattern[p] == '*':
				star, mark = p, x
				p++
			case star >= 0:
				p = star + 1
				mark++
				x = mark
			default:
				return false
			}
		}
		for p < len(pattern) && pattern[p] == '*' {
			p++
		}
		return p == len(pattern)
	}
	rng := rand.New(rand.NewPCG(1, 2))
	pick := func(alphabet []rune, n int) string {
		out := make([]rune, n)
		for i := range out {
			out[i] = alphabet[rng.IntN(len(alphabet))]
		}
		return string(out)
	}
	for range 20000 {
		pattern := pick([]rune("ab*?中"), rng.IntN(7))
		text := pick([]rune("ab中"), rng.IntN(9))
		m, err := newTextMatcher("wildcard", pattern)
		if err != nil {
			t.Fatal(err)
		}
		if got, want := m.matchString(text), reference([]rune(pattern), []rune(text)); got != want {
			t.Fatalf("globMatch(%q, %q) = %v，参照算法为 %v", pattern, text, got, want)
		}
	}
}

// TestQueryMessageSessionsEveryFieldAndOp 对 WebSocket 与流式会话的每个字段跑全部匹配方式。
func TestQueryMessageSessionsEveryFieldAndOp(t *testing.T) {
	s := newTestService(t)
	s.stream.put(&flow.StreamSession{
		ID: "st", URL: "https://boomhost.test/boompath?x=1", Kind: "sse", Method: "BOOM", StatusCode: 599,
		Status: "closed", StartTime: time.Now(), Process: &flow.ProcessInfo{Name: "boomproc"},
	})
	text := map[string]string{
		"all": "BOOM", "url": "https://boomhost.test/boompath?x=1", "host": "boomhost.test",
		"path": "/boompath?x=1", "method": "BOOM", "status": "599", "process": "boomproc",
	}
	if len(text) != len(messageFields) {
		t.Fatalf("测试取值 %d 个，字段 %d 个", len(text), len(messageFields))
	}
	hits := func(t *testing.T, c QueryCondition) bool {
		res, err := s.QueryStreamSessions(SessionQuery{Conditions: []QueryCondition{c}})
		if err != nil {
			t.Fatal(err)
		}
		return len(res.Rows) == 1
	}
	for field, want := range text {
		for _, op := range SearchOps {
			t.Run(field+"/"+op, func(t *testing.T) {
				negated := positiveOp(op) != op
				if got := hits(t, QueryCondition{Field: field, Op: op, Value: matchingValue(op, want)}); got == negated {
					t.Errorf("取自字段的值：命中=%v", got)
				}
				if got := hits(t, QueryCondition{Field: field, Op: op, Value: "zzz"}); got != negated {
					t.Errorf("不出现的值：命中=%v", got)
				}
			})
		}
	}
}

func TestParseQueryTime(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	got, err := parseQueryTime("15m", now)
	if err != nil || !got.Equal(now.Add(-15*time.Minute)) {
		t.Fatalf("%v %v", got, err)
	}
	got, err = parseQueryTime("2026-01-01T08:00:00+08:00", now)
	if err != nil || !got.Equal(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("%v %v", got, err)
	}
	if _, err := parseQueryTime("yesterday", now); err == nil {
		t.Fatal("应拒绝无法解析的时间")
	}
}

// TestQuerySessionsRelativeTimePaging 翻页时相对时长沿用首页的基准，窗口不随时间后移而漏掉会话。
func TestQuerySessionsRelativeTimePaging(t *testing.T) {
	s := newTestService(t)
	base := time.Now()
	for i := range 10 {
		putCompleted(s, fmt.Sprintf("id%02d", i), base.Add(-time.Duration(i)*10*time.Millisecond))
	}
	const window = 500 * time.Millisecond
	q := SessionQuery{Limit: 5, SinceText: window.String()}
	first, err := s.QuerySessions(q)
	if err != nil || len(first.Rows) != 5 || first.NextCursor == "" {
		t.Fatalf("首页 %d 行，游标 %q，%v", len(first.Rows), first.NextCursor, err)
	}
	// 等到所有会话都已落在「现在往前 window」之外。
	time.Sleep(window + 100*time.Millisecond)
	q.Cursor = first.NextCursor
	second, err := s.QuerySessions(q)
	if err != nil || len(second.Rows) != 5 {
		t.Fatalf("续页应沿用首页的时间基准给出其余 5 行，得到 %d 行，%v", len(second.Rows), err)
	}
	fresh, err := s.QuerySessions(SessionQuery{Limit: 5, SinceText: window.String()})
	if err != nil || len(fresh.Rows) != 0 {
		t.Fatalf("新的查询应按当前时间换算，得到 %d 行，%v", len(fresh.Rows), err)
	}
	if _, err := s.QuerySessions(SessionQuery{UntilText: "yesterday"}); err == nil {
		t.Fatal("应拒绝无法解析的时间")
	}
}

// TestQuerySessionsConcurrentWrites 在持续写入下查询，配合 -race 验证查询不与录制写入竞争。
func TestQuerySessionsConcurrentWrites(t *testing.T) {
	s := newTestService(t)
	s.sessions.setCap(200)
	var wg sync.WaitGroup
	stop := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			f := newFlow(fmt.Sprintf("c%d", i), withRequestBody([]byte("hello")))
			s.RecordFlowStarted(f)
			f.Response = &flow.Response{Status: 200, Body: []byte("world")}
			f.State = flow.StateCompleted
			s.RecordFlowCompleted(f)
		}
	}()
	for range 200 {
		if _, err := s.QuerySessions(SessionQuery{Conditions: []QueryCondition{{Field: "resBody", Op: "contains", Value: "wor"}}}); err != nil {
			t.Fatal(err)
		}
	}
	close(stop)
	wg.Wait()
}

func BenchmarkQuerySessions(b *testing.B) {
	c := newBenchService(b)
	for _, bc := range []struct {
		name string
		q    SessionQuery
	}{
		{"host-contains-limit20", SessionQuery{Conditions: []QueryCondition{{Field: "host", Op: "contains", Value: "example"}}}},
		{"host-no-hit-fullscan", SessionQuery{Conditions: []QueryCondition{{Field: "host", Op: "contains", Value: "nothing"}}}},
		{"filters-json-5xx", SessionQuery{Filters: QuickFilters{Content: "json", Status: "5xx"}}},
		{"resBody-contains-fullscan", SessionQuery{Conditions: []QueryCondition{{Field: "resBody", Op: "contains", Value: "nothing"}}}},
		{"resBody-regex-fullscan", SessionQuery{Conditions: []QueryCondition{{Field: "resBody", Op: "regex", Value: `nothing\d+`}}}},
		{"slowest", SessionQuery{Sort: SortSlowest}},
	} {
		b.Run(bc.name, func(b *testing.B) {
			for b.Loop() {
				if _, err := c.QuerySessions(bc.q); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// newBenchService 造 5000 条会话，每条响应体 16 KiB JSON（共约 80 MB），与 4.2 实验 4 相同。
func newBenchService(b *testing.B) *Service {
	b.Helper()
	s := New(nil, nil, "", "")
	s.sessions.setCap(5000)
	chunk := `{"id":1234,"name":"item","tags":["a","b","c"],"ok":true},`
	body := []byte("[" + strings.Repeat(chunk, 16<<10/len(chunk)) + "{}]")
	base := time.Now()
	for i := range 5000 {
		f := newFlow(fmt.Sprintf("bench-%05d", i), withRequest("GET", fmt.Sprintf("https://h%d.example.com/api/items/%d", i%50, i)))
		f.State = flow.StateCompleted
		f.Timing.RequestAt = base.Add(time.Duration(i) * time.Millisecond)
		f.Timing.DurationMs = int64(i % 997)
		f.Response = &flow.Response{Status: 200 + i%4*100, Header: map[string][]string{"Content-Type": {"application/json"}}, Body: body}
		s.sessions.put(f)
	}
	return s
}

// TestQueryCursorAfter 从一页中间某行之后接着查，下一页紧接着该行，与不截断时的结果一致。
func TestQueryCursorAfter(t *testing.T) {
	for _, sort := range []string{SortNewest, SortOldest, SortSlowest, SortLargest} {
		t.Run(sort, func(t *testing.T) {
			s := newTestService(t)
			base := time.Now()
			for i := range 12 {
				putCompleted(s, fmt.Sprintf("a%02d", i), base.Add(time.Duration(i)*time.Second),
					withDuration(int64(100+i*7%12)), withResponse(200, "text/plain", make([]byte, 50+i*5%12)))
			}
			full, err := s.QuerySessions(SessionQuery{Sort: sort, Limit: 12})
			if err != nil {
				t.Fatal(err)
			}
			for row := range 11 {
				next, err := s.QuerySessions(SessionQuery{Sort: sort, Limit: 12, Cursor: full.CursorAfter(row)})
				if err != nil {
					t.Fatal(err)
				}
				var got, want []string
				for _, r := range next.Rows {
					got = append(got, r.ID)
				}
				for _, r := range full.Rows[row+1:] {
					want = append(want, r.ID)
				}
				if !slices.Equal(got, want) {
					t.Fatalf("第 %d 行之后得到 %v，期望 %v", row, got, want)
				}
			}
		})
	}
}

func TestSessionCounts(t *testing.T) {
	s := newTestService(t)
	s.sessions.setCap(7)
	putCompleted(s, "a", time.Now())
	putCompleted(s, "b", time.Now())
	s.RecordWSSession(&flow.WSSession{ID: "w", URL: "wss://x/ws"}, nil)
	want := SessionCounts{HTTP: 2, HTTPCapacity: 7, WebSocket: 1, WebSocketCapacity: 2000, StreamCapacity: 2000}
	if got := s.SessionCounts(); got != want {
		t.Errorf("SessionCounts() = %+v", got)
	}
}

// 条件匹配的是 Agent 读到的脱敏样子：凭据的前缀、全文都试不出来，非敏感的部分照常命中。
func TestQueryMatchesRedactedView(t *testing.T) {
	s := newTestService(t)
	putCompleted(s, "x", time.Now(), func(f *flow.Flow) {
		f.Request.URL = "https://api.example.com/v1/items?access_token=SECRETTOKEN&page=2"
		f.Request.Header = map[string][]string{"Authorization": {"Bearer SECRETTOKEN"}, "Content-Type": {"application/json"}}
		f.Request.Body = []byte(`{"password":"SECRETTOKEN","user":"ann"}`)
		f.Error = "dial https://u:SECRETTOKEN@api.example.com/: refused"
	})
	// 声明为 JSON 却解析不了的正文，Agent 读不到原文，搜索也不能看原文。
	putCompleted(s, "broken", time.Now(), func(f *flow.Flow) {
		f.Request.Header = map[string][]string{"Content-Type": {"application/json"}}
		f.Request.Body = []byte(`{"password":"SECRETTOKEN"`)
	})
	s.ws.put(&flow.WSSession{ID: "w", URL: "wss://a.example/ws?token=SECRETTOKEN", Status: "closed", StartTime: time.Now()})
	for _, field := range []string{"all", "url", "path", "reqHeader", "reqBody", "error"} {
		for _, c := range []QueryCondition{
			{Field: field, Op: "contains", Value: "SECRETTOKEN"},
			{Field: field, Op: "regex", Value: "SECRETT"},
		} {
			if got := queryIDs(t, s, SessionQuery{Conditions: []QueryCondition{c}}); len(got) != 0 {
				t.Errorf("%s %s %q 不应命中凭据：%v", field, c.Op, c.Value, got)
			}
		}
	}
	for _, c := range []QueryCondition{
		{Field: "url", Op: "contains", Value: "page=2"},
		{Field: "path", Op: "contains", Value: "access_token=[REDACTED"},
		{Field: "reqHeader", Op: "contains", Value: "authorization: Bearer [REDACTED"},
		{Field: "reqBody", Op: "contains", Value: `"user":"ann"`},
		{Field: "error", Op: "contains", Value: "refused"},
	} {
		if got := queryIDs(t, s, SessionQuery{Conditions: []QueryCondition{c}}); len(got) != 1 {
			t.Errorf("%s %q 应命中：%v", c.Field, c.Value, got)
		}
	}
	for _, field := range []string{"all", "url", "path"} {
		res, err := s.QueryWSSessions(SessionQuery{Conditions: []QueryCondition{{Field: field, Op: "contains", Value: "SECRETT"}}})
		if err != nil || len(res.Rows) != 0 {
			t.Errorf("WebSocket %s 不应命中凭据：%+v %v", field, res.Rows, err)
		}
	}
	if res, err := s.QueryWSSessions(SessionQuery{Conditions: []QueryCondition{{Field: "path", Op: "contains", Value: "/ws?token="}}}); err != nil || len(res.Rows) != 1 {
		t.Errorf("WebSocket 路径应命中：%+v %v", res.Rows, err)
	}
}

// 被阻断或出错的会话没有响应，按请求正文搜索不能因此出错。
func TestQueryRequestBodyWithoutResponse(t *testing.T) {
	s := newTestService(t)
	f := newFlow("blocked", func(f *flow.Flow) {
		f.Request.Header = map[string][]string{"Content-Type": {"application/json"}}
		f.Request.Body = []byte(`{"a":1}`)
	})
	f.State = flow.StateBlocked
	f.Timing.RequestAt = time.Now()
	s.sessions.put(f)
	for _, c := range []QueryCondition{
		{Field: "reqBody", Op: "contains", Value: `"a"`},
		{Field: "reqBody", Op: "regex", Value: `"a":1`},
	} {
		if got := queryIDs(t, s, SessionQuery{Conditions: []QueryCondition{c}}); len(got) != 1 {
			t.Errorf("%s %q 应命中：%v", c.Op, c.Value, got)
		}
	}
	if got := queryIDs(t, s, SessionQuery{Conditions: []QueryCondition{{Field: "resBody", Op: "contains", Value: "a"}}}); len(got) != 0 {
		t.Errorf("没有响应的会话不应按响应正文命中：%v", got)
	}
}

// 结构化正文原文不命中时可以省去脱敏解析，但只能用在不可能只在脱敏文本里命中的条件上。
func TestQueryBodyMatchesOnlyRedactedText(t *testing.T) {
	s := newTestService(t)
	put := func(id, contentType, body string) {
		putCompleted(s, id, time.Now(), func(f *flow.Flow) {
			f.Request.Header = map[string][]string{"Content-Type": {contentType}}
			f.Request.Body = []byte(body)
		})
	}
	put("json", "application/json", `{"password":true,"user":"ann"}`)
	put("form", "application/x-www-form-urlencoded", "token=abc&x=1")
	put("bom", "application/json", byteOrderMark+`{"password":"s"}`)
	put("latin1", "application/json; charset=iso-8859-1", `{"password":"s","name":"é"}`)
	put("long", "application/json", `{"password":"`+strings.Repeat("x", 300<<10)+`","tail":"zz-marker"}`)
	cases := []struct {
		id string
		c  QueryCondition
	}{
		{"json", QueryCondition{Field: "reqBody", Op: "contains", Value: `password":"`}},
		{"json", QueryCondition{Field: "reqBody", Op: "contains", Value: "redacted len=4"}},
		{"json", QueryCondition{Field: "reqBody", Op: "contains", Value: "[REDACTED"}},
		{"form", QueryCondition{Field: "reqBody", Op: "contains", Value: "]&x"}},
		{"form", QueryCondition{Field: "reqBody", Op: "contains", Value: "token=["}},
		{"bom", QueryCondition{Field: "reqBody", Op: "startsWith", Value: "{"}},
		{"latin1", QueryCondition{Field: "reqBody", Op: "contains", Value: "Ã©"}},
		{"long", QueryCondition{Field: "reqBody", Op: "contains", Value: "zz-marker"}},
	}
	for _, tc := range cases {
		got := queryIDs(t, s, SessionQuery{Conditions: []QueryCondition{tc.c}})
		if !slices.Contains(got, tc.id) {
			t.Errorf("%s %q 应命中 %s：%v", tc.c.Op, tc.c.Value, tc.id, got)
		}
	}
	// 只看前段时，截断处的结尾不在原文里。
	s = newTestService(t)
	put("cut", "application/json", `{"password":"s","q":"xyz"}`)
	q := SessionQuery{Conditions: []QueryCondition{{Field: "reqBody", Op: "endsWith", Value: "q"}}, Budget: ScanBudget{BodyBytesPerBody: 41}}
	if got := queryIDs(t, s, q); len(got) != 1 {
		t.Errorf("截取后的脱敏文本以 q 结尾，应命中：%v", got)
	}
}

// 不需要脱敏的 JSON 直接看原文；转义的键名、冒号前的空白、解析不了的正文与按表单脱敏的正文都不能这样走。
func TestQueryBodyUnchangedByRedaction(t *testing.T) {
	s := newTestService(t)
	put := func(id, contentType, body string) {
		putCompleted(s, id, time.Now(), func(f *flow.Flow) {
			f.Request.Header = map[string][]string{"Content-Type": {contentType}}
			f.Request.Body = []byte(body)
		})
	}
	put("escaped", "application/json", `{"pass\u0077ord":"SECRETX"}`)
	put("spaced", "application/json", `{"password" : "SECRETX"}`)
	put("newline", "application/json", "{\"password\"\n:\"SECRETX\"}")
	put("lines", "application/json", "{\"a\":1}\n{\"password\":\"SECRETX\"}")
	put("form", "application/x-www-form-urlencoded", `{"a":"&password=SECRETX"}`)
	put("broken", "application/json", `{"a":"SECRETX"`)
	put("plain", "application/json", `{"user":"ann","n":[1,2]}`)
	put("bom", "application/json", byteOrderMark+`{"user":"bob"}`)
	put("latin1", "application/json; charset=iso-8859-1", `{"name":"é"}`)
	if got := queryIDs(t, s, SessionQuery{Conditions: []QueryCondition{{Field: "reqBody", Op: "regex", Value: "SECRETX"}}}); len(got) != 0 {
		t.Errorf("凭据与扣下的正文不应命中：%v", got)
	}
	for id, re := range map[string]string{"plain": `"user":"ann"`, "bom": `^\{"user"`, "latin1": "Ã©"} {
		if got := queryIDs(t, s, SessionQuery{Conditions: []QueryCondition{{Field: "reqBody", Op: "regex", Value: re}}}); !slices.Contains(got, id) {
			t.Errorf("正则 %q 应命中 %s：%v", re, id, got)
		}
	}
}

// 凭据里有没有条件的内容，不能改变扫描花的预算：否则 scanned 与耗时可以拿来逐字试出凭据。
func TestQueryBodyCostIndependentOfSecret(t *testing.T) {
	s := newTestService(t)
	for i := range 40 {
		putCompleted(s, fmt.Sprintf("s%02d", i), time.Now(), func(f *flow.Flow) {
			f.Request.Header = map[string][]string{"Content-Type": {"application/json"}}
			f.Request.Body = []byte(`{"access_token":"sk-LIVE-9f8e7d","items":"` + strings.Repeat("x", 200) + `"}`)
		})
	}
	scanned := func(guess string) int {
		res, err := s.QuerySessions(SessionQuery{
			Conditions: []QueryCondition{{Field: "reqBody", Op: "contains", Value: guess}},
			Budget:     ScanBudget{TotalBodyBytes: 4000},
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Rows) != 0 || !res.Incomplete {
			t.Fatalf("%q：应无结果且预算耗尽：%+v", guess, res)
		}
		return res.Scanned
	}
	if hit, miss := scanned("sk-LIVE-9"), scanned("sk-LIVE-0"); hit != miss {
		t.Errorf("猜中与猜错扫过的会话数不同：%d 与 %d", hit, miss)
	}
}
