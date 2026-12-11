// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package service

import (
	"fmt"
	"math"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/mintfog/sniffy/internal/bodycache"
	"github.com/mintfog/sniffy/internal/core"
	"github.com/mintfog/sniffy/internal/flow"
)

// storeIDs 把分页结果压成 ID 列表。
func storeIDs(flows []*flow.Flow) []string {
	out := make([]string, 0, len(flows))
	for _, f := range flows {
		out = append(out, f.ID)
	}
	return out
}

func TestStoreCapacityDefaults(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		got  int
		want int
	}{
		{"会话存储", newSessionStore(0).cap, 5000},
		{"会话存储负值", newSessionStore(-1).cap, 5000},
		{"会话存储显式容量", newSessionStore(7).cap, 7},
		{"WebSocket 存储", newWSStore(0).cap, 2000},
		{"流式存储", newStreamStore(0).cap, 2000},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if tt.got != tt.want {
				t.Errorf("cap = %d, want %d", tt.got, tt.want)
			}
		})
	}
}

// TestSessionStorePutIsUpsert 同一条会话在请求/响应两个阶段各写一次,第二次不应再占环位置。
func TestSessionStorePutIsUpsert(t *testing.T) {
	t.Parallel()
	s := newSessionStore(10)
	s.put(newFlow("a"))
	s.put(newFlow("b"))
	s.put(newFlow("a", withResponse(200, "text/plain", []byte("done"))))

	list, total := s.list(1, 10)
	if total != 2 {
		t.Fatalf("总数 = %d, want 2", total)
	}
	if got := storeIDs(list); !slices.Equal(got, []string{"b", "a"}) {
		t.Fatalf("重复 put 不应改变入库顺序,实际 %v", got)
	}
	f, ok := s.get("a")
	if !ok || f.Response == nil {
		t.Fatal("重复 put 应覆盖为最新内容")
	}
}

// TestSessionStoreEvictsOldest 环满时淘汰最旧的,并把被淘汰的对象交给回调回收落盘副本。
func TestSessionStoreEvictsOldest(t *testing.T) {
	t.Parallel()
	s := newSessionStore(3)
	var evicted []string
	s.setOnEvict(func(f *flow.Flow) { evicted = append(evicted, f.ID) })

	for _, id := range []string{"a", "b", "c", "d", "e"} {
		s.put(newFlow(id))
	}

	list, total := s.list(1, 10)
	if total != 3 {
		t.Fatalf("总数 = %d, want 3", total)
	}
	if got := storeIDs(list); !slices.Equal(got, []string{"e", "d", "c"}) {
		t.Fatalf("留存会话 = %v, want [e d c]", got)
	}
	if !slices.Equal(evicted, []string{"a", "b"}) {
		t.Fatalf("淘汰回调 = %v, want [a b]", evicted)
	}
}

func TestSessionStoreSetCap(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		newCap    int
		wantIDs   []string
		wantEvict []string
	}{
		{"缩容立即淘汰最旧", 2, []string{"d", "c"}, []string{"a", "b"}},
		{"扩容不动已有记录", 10, []string{"d", "c", "b", "a"}, nil},
		{"零值忽略", 0, []string{"d", "c", "b", "a"}, nil},
		{"负值忽略", -5, []string{"d", "c", "b", "a"}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := newSessionStore(4)
			var evicted []string
			s.setOnEvict(func(f *flow.Flow) { evicted = append(evicted, f.ID) })
			for _, id := range []string{"a", "b", "c", "d"} {
				s.put(newFlow(id))
			}

			s.setCap(tt.newCap)

			list, _ := s.list(1, 10)
			if got := storeIDs(list); !slices.Equal(got, tt.wantIDs) {
				t.Errorf("留存会话 = %v, want %v", got, tt.wantIDs)
			}
			if !slices.Equal(evicted, tt.wantEvict) {
				t.Errorf("淘汰回调 = %v, want %v", evicted, tt.wantEvict)
			}
		})
	}
}

func TestSessionStoreListPagination(t *testing.T) {
	t.Parallel()
	s := newSessionStore(10)
	for i := 1; i <= 5; i++ {
		s.put(newFlow(fmt.Sprintf("f%d", i)))
	}

	tests := []struct {
		name     string
		page     int
		pageSize int
		want     []string
	}{
		{"最新优先", 1, 3, []string{"f5", "f4", "f3"}},
		{"末页不足", 2, 3, []string{"f2", "f1"}},
		{"越界页", 3, 3, []string{}},
		{"远越界页", 1000, 3, []string{}},
		{"页码归一到 1", -1, 2, []string{"f5", "f4"}},
		{"页大小归一到默认值", 1, -1, []string{"f5", "f4", "f3", "f2", "f1"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			list, total := s.list(tt.page, tt.pageSize)
			if total != 5 {
				t.Errorf("总数 = %d, want 5", total)
			}
			if got := storeIDs(list); !slices.Equal(got, tt.want) {
				t.Errorf("分页 = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestStoreListSurvivesOverflowingPage page/pageSize 来自 URL query(上游只校验 > 0),
// (page-1)*pageSize 溢出后会把切片下标带成负数。
func TestStoreListSurvivesOverflowingPage(t *testing.T) {
	t.Parallel()
	// 2^62+1:与 pageSize=2 相乘恰好回绕成 int64 最小值。
	const overflowPage = 4611686018427387905

	tests := []struct {
		name string
		list func(page, pageSize int) (int, int)
	}{
		{"HTTP 会话", func(page, pageSize int) (int, int) {
			s := newSessionStore(10)
			s.put(newFlow("a"))
			l, total := s.list(page, pageSize)
			return len(l), total
		}},
		{"WebSocket 会话", func(page, pageSize int) (int, int) {
			s := newWSStore(10)
			s.put(&flow.WSSession{ID: "a"})
			l, total := s.list(page, pageSize)
			return len(l), total
		}},
		{"流式会话", func(page, pageSize int) (int, int) {
			s := newStreamStore(10)
			s.put(&flow.StreamSession{ID: "a"})
			l, total := s.list(page, pageSize)
			return len(l), total
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			for _, c := range []struct {
				page, pageSize int
				want           int
			}{
				{overflowPage, 2, 0},           // 起点乘法回绕成 int64 最小值
				{overflowPage, math.MaxInt, 0}, // 起点与终点同时溢出
				{math.MaxInt, math.MaxInt, 0},  // 极大页码
				{200000000000000000, 100, 0},   // 回绕成一个很大的正数,仍是越界页
				{1, math.MaxInt, 1},            // 首页 + 极大页长:合法,应给出全部记录
			} {
				got, total := tt.list(c.page, c.pageSize)
				if got != c.want {
					t.Errorf("page=%d pageSize=%d 返回 %d 条, want %d", c.page, c.pageSize, got, c.want)
				}
				if total != 1 {
					t.Errorf("page=%d pageSize=%d 的总数 = %d, want 1", c.page, c.pageSize, total)
				}
			}
		})
	}
}

func TestSessionStoreDeleteAndClearNotifyEvict(t *testing.T) {
	t.Parallel()
	s := newSessionStore(10)
	var evicted []string
	s.setOnEvict(func(f *flow.Flow) { evicted = append(evicted, f.ID) })
	for _, id := range []string{"a", "b", "c"} {
		s.put(newFlow(id))
	}

	s.delete("missing") // 不存在的 ID 不应触发回收
	s.delete("b")
	if got := evicted; !slices.Equal(got, []string{"b"}) {
		t.Fatalf("删除回调 = %v, want [b]", got)
	}
	list, total := s.list(1, 10)
	if total != 2 {
		t.Fatalf("删除后总数 = %d, want 2", total)
	}
	if got := storeIDs(list); !slices.Equal(got, []string{"c", "a"}) {
		t.Fatalf("删除中间元素后顺序 = %v, want [c a]", got)
	}

	s.clear()
	slices.Sort(evicted)
	if !slices.Equal(evicted, []string{"a", "b", "c"}) {
		t.Fatalf("清空应回收全部剩余会话,实际 %v", evicted)
	}
	if _, total := s.list(1, 10); total != 0 {
		t.Fatalf("清空后总数 = %d, want 0", total)
	}
}

// TestSessionStoreConcurrentAccess 存储被代理热路径(put)与 UI 查询(list/get)并发访问,
// 在 -race 下压竞态;断言只要求不丢不炸,顺序由上面的确定性用例保证。
func TestSessionStoreConcurrentAccess(t *testing.T) {
	t.Parallel()
	s := newSessionStore(64)
	s.setOnEvict(func(*flow.Flow) {})

	const workers = 8
	const perWorker = 100
	var wg sync.WaitGroup
	for w := range workers {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := range perWorker {
				id := fmt.Sprintf("w%d-%d", w, i)
				s.put(newFlow(id))
				s.get(id)
				s.list(1, 10)
				if i%10 == 0 {
					s.delete(id)
				}
				if i%50 == 0 {
					s.setCap(32 + i)
				}
			}
		}(w)
	}
	wg.Wait()

	if _, total := s.list(1, 10); total > s.cap {
		t.Fatalf("并发写入后总数 %d 超过容量 %d", total, s.cap)
	}
}

func TestWSStoreEvictsOldestAndPaginates(t *testing.T) {
	t.Parallel()
	s := newWSStore(2)
	for _, id := range []string{"a", "b", "c"} {
		s.put(&flow.WSSession{ID: id, StartTime: time.Now()})
	}
	if _, ok := s.get("a"); ok {
		t.Error("超出容量后最旧的 WebSocket 会话应被淘汰")
	}

	list, total := values(s.list(1, 10))
	if total != 2 || len(list) != 2 || list[0].ID != "c" {
		t.Fatalf("分页应最新优先: total=%d list=%+v", total, list)
	}
	// 非法分页参数与 HTTP 会话一致地归一,而不是越界 panic。
	if got, _ := s.list(0, 0); len(got) != 2 {
		t.Errorf("非法分页参数应归一到默认值,得到 %d 条", len(got))
	}
	if got, _ := s.list(9, 1); len(got) != 0 {
		t.Errorf("越界页应返回空,得到 %d 条", len(got))
	}

	// 同 ID 复写(消息追加)不应再占环位置。
	s.put(&flow.WSSession{ID: "c", MessageCount: 3})
	if _, total := s.list(1, 10); total != 2 {
		t.Fatalf("复写后总数 = %d, want 2", total)
	}
	if ws, ok := s.get("c"); !ok || ws.MessageCount != 3 {
		t.Fatal("复写应覆盖为最新内容")
	}

	s.clear()
	if _, total := s.list(1, 10); total != 0 {
		t.Fatal("清空后不应还有 WebSocket 会话")
	}
}

func TestStreamStoreEvictsOldestAndPaginates(t *testing.T) {
	t.Parallel()
	s := newStreamStore(2)
	for _, id := range []string{"a", "b", "c"} {
		s.put(&flow.StreamSession{ID: id, Kind: flow.StreamSSE, StartTime: time.Now()})
	}
	if _, ok := s.get("a"); ok {
		t.Error("超出容量后最旧的流式会话应被淘汰")
	}

	list, total := values(s.list(1, 10))
	if total != 2 || len(list) != 2 || list[0].ID != "c" {
		t.Fatalf("分页应最新优先: total=%d list=%+v", total, list)
	}
	if got, _ := s.list(0, 0); len(got) != 2 {
		t.Errorf("非法分页参数应归一到默认值,得到 %d 条", len(got))
	}
	if got, _ := s.list(9, 1); len(got) != 0 {
		t.Errorf("越界页应返回空,得到 %d 条", len(got))
	}

	s.put(&flow.StreamSession{ID: "c", MessageCount: 5})
	if ss, ok := s.get("c"); !ok || ss.MessageCount != 5 {
		t.Fatal("复写应覆盖为最新内容")
	}

	s.clear()
	if _, total := s.list(1, 10); total != 0 {
		t.Fatal("清空后不应还有流式会话")
	}
}

func BenchmarkSessionStorePut(b *testing.B) {
	s := newSessionStore(5000)
	flows := make([]*flow.Flow, 1000)
	for i := range flows {
		flows[i] = newFlow(fmt.Sprintf("bench-%d", i))
	}
	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		s.put(flows[i%len(flows)])
	}
}

func BenchmarkSessionStoreList(b *testing.B) {
	s := newSessionStore(5000)
	for i := range 5000 {
		s.put(newFlow(fmt.Sprintf("bench-%d", i)))
	}
	b.ReportAllocs()
	for b.Loop() {
		s.list(1, 50)
	}
}

// values 去掉 ring.list 结果里的序号。
func values[T any](entries []stored[T], total int) ([]T, int) {
	out := make([]T, len(entries))
	for i, e := range entries {
		out[i] = e.v
	}
	return out, total
}

func TestSequenceFloorTracksOldestRetained(t *testing.T) {
	t.Parallel()
	s := newSessionStore(2)
	put := func(id string) (uint64, uint64) { return s.put(newFlow(id)) }

	if seq, floor := put("a"); seq != 1 || floor != 1 {
		t.Fatalf("首条 seq=%d floor=%d, want 1/1", seq, floor)
	}
	put("b")
	if seq, floor := put("c"); seq != 3 || floor != 2 {
		t.Fatalf("淘汰 a 后 seq=%d floor=%d, want 3/2", seq, floor)
	}
	if seq, floor := put("c"); seq != 3 || floor != 2 {
		t.Fatalf("复写不应换序号: seq=%d floor=%d", seq, floor)
	}
	if seq, floor := put("a"); seq != 4 || floor != 3 {
		t.Fatalf("淘汰后重新入库应拿新序号: seq=%d floor=%d, want 4/3", seq, floor)
	}

	s.delete("a")
	if got := s.floor(); got != 3 {
		t.Fatalf("删掉最新一条后 floor=%d, want 3", got)
	}
	s.delete("c")
	if got := s.floor(); got != 5 {
		t.Fatalf("删空后 floor 应是下一个序号: %d", got)
	}
	put("d")
	s.clear()
	if got := s.floor(); got != 6 {
		t.Fatalf("清空后 floor=%d, want 6", got)
	}
	if seq, _ := put("e"); seq != 6 {
		t.Fatalf("清空后序号不归零: seq=%d, want 6", seq)
	}
}

// drainEvents 取出总线上已有的事件,按「类型 id 序号 下限」记成一行。
func drainEvents(events <-chan core.Event) []string {
	var out []string
	for len(events) > 0 {
		e := <-events
		switch p := e.Payload.(type) {
		case HTTPSessionEvent:
			out = append(out, fmt.Sprintf("%s %s %d %d", e.Type, p.ID, p.Seq, p.Floor))
		case WSDeltaDTO:
			out = append(out, fmt.Sprintf("%s %s %d %d", e.Type, p.Session.ID, p.Session.Seq, p.Floor))
		case StreamDeltaDTO:
			out = append(out, fmt.Sprintf("%s %s %d %d", e.Type, p.Session.ID, p.Session.Seq, p.Floor))
		case SessionFloors:
			out = append(out, fmt.Sprintf("%s %d %d %d", e.Type, p.HTTP, p.WebSocket, p.Stream))
		default:
			out = append(out, string(e.Type))
		}
	}
	return out
}

// 推送带序号与存储下限；在途会话被淘汰后，完成时不写回也不推送。
func TestSessionPushesCarrySeqAndFloor(t *testing.T) {
	t.Parallel()
	svc := New(nil, core.NewEventBus(), "", "")
	svc.UpdateConfig(map[string]any{"maxFlows": float64(1)})
	events, unsubscribe := svc.Bus().Subscribe()
	defer unsubscribe()

	a, b := newFlow("a"), newFlow("b")
	svc.RecordFlowStarted(a)
	svc.RecordFlowStarted(b)
	svc.RecordFlowResponseHeaders(b)
	a.Response, a.State = &flow.Response{Status: 200}, flow.StateCompleted
	svc.RecordFlowCompleted(a)
	svc.ImportFlowCompleted(newFlow("c"))

	want := []string{
		"flow_started a 1 1",
		"flow_started b 2 2",
		"flow_updated b 2 2",
		"flow_completed c 3 3",
	}
	if got := drainEvents(events); !slices.Equal(got, want) {
		t.Fatalf("事件序列 = %q\nwant %q", got, want)
	}
	if list, _ := svc.Sessions(1, 10); len(list) != 1 || list[0].ID != "c" || list[0].Seq != 3 {
		t.Fatalf("列表应带序号: %+v", list)
	}
	if dto, ok := svc.Session("c"); !ok || dto.Seq != 3 {
		t.Fatalf("单条会话应带序号: %+v", dto)
	}
}

func TestFloorChangesOutsidePushesAreBroadcast(t *testing.T) {
	t.Parallel()
	svc := New(nil, core.NewEventBus(), "", "")
	for _, id := range []string{"a", "b", "c"} {
		svc.ImportFlowCompleted(newFlow(id))
	}
	svc.ImportWSSession(&flow.WSSession{ID: "w"}, nil)
	events, unsubscribe := svc.Bus().Subscribe()
	defer unsubscribe()

	svc.UpdateConfig(map[string]any{"maxFlows": float64(1)})
	svc.ClearSessions()
	got := drainEvents(events)
	for _, want := range []string{"session_floors 3 1 1", "session_floors 4 2 1"} {
		if !slices.Contains(got, want) {
			t.Fatalf("缺少 %q, 得到 %q", want, got)
		}
	}
}

func TestLongLivedSessionPushesCarrySeqAndFloor(t *testing.T) {
	t.Parallel()
	svc := New(nil, core.NewEventBus(), "", "")
	svc.ws.cap, svc.stream.cap = 1, 1
	svc.RecordFlowStarted(newFlow("s1"))
	svc.RecordFlowStarted(newFlow("s2"))
	events, unsubscribe := svc.Bus().Subscribe()
	defer unsubscribe()

	svc.RecordWSSession(&flow.WSSession{ID: "w1"}, nil)
	svc.RecordWSSession(&flow.WSSession{ID: "w2"}, nil)
	svc.RecordWSSession(&flow.WSSession{ID: "w2", MessageCount: 1}, nil)
	svc.RecordStreamSession(&flow.StreamSession{ID: "s1"}, nil)
	svc.RecordStreamSession(&flow.StreamSession{ID: "s2"}, nil)

	want := []string{
		"ws_message w1 1 1",
		"ws_message w2 2 2",
		"ws_message w2 2 2",
		"stream_message s1 1 1",
		"stream_message s2 2 2",
	}
	if got := drainEvents(events); !slices.Equal(got, want) {
		t.Fatalf("事件序列 = %q\nwant %q", got, want)
	}
	if list, _ := svc.WSSessions(1, 10); len(list) != 1 || list[0].Seq != 2 {
		t.Fatalf("WebSocket 列表应带序号: %+v", list)
	}
	if dto, ok := svc.StreamSession("s2"); !ok || dto.Seq != 2 {
		t.Fatalf("流式会话应带序号: %+v", dto)
	}
}

// 进行中被删除、清空或淘汰的抓包会话，完成时不写回也不推送，只计入统计，落盘副本随之回收；
// 停录期间开始的不计。
func TestRemovedInFlightFlowStaysGone(t *testing.T) {
	t.Parallel()
	svc := New(nil, core.NewEventBus(), "", "")
	cache, err := bodycache.New(t.TempDir(), 0)
	if err != nil {
		t.Fatal(err)
	}
	svc.SetBodyCache(cache)
	svc.UpdateConfig(map[string]any{"maxFlows": float64(3)})
	deleted, cleared, evicted := newFlow("deleted"), newFlow("cleared"), newFlow("evicted")
	for _, f := range []*flow.Flow{deleted, cleared, evicted} {
		svc.RecordFlowStarted(f)
	}
	svc.DeleteSession("deleted")
	svc.ClearSessions()
	svc.RecordFlowStarted(evicted)
	for _, id := range []string{"a", "b", "c"} {
		svc.RecordFlowStarted(newFlow(id))
	}
	svc.StopRecording()
	paused := newFlow("paused")
	svc.RecordFlowStarted(paused)
	events, unsubscribe := svc.Bus().Subscribe()
	defer unsubscribe()

	spilled := spilledFlow(t, cache, "deleted", []byte("落盘"))
	deleted.Response = spilled.Response
	for _, f := range []*flow.Flow{deleted, cleared, evicted, paused} {
		if f.Response == nil {
			f.Response = &flow.Response{Status: 200}
		}
		f.State = flow.StateCompleted
		svc.RecordFlowResponseHeaders(f)
		svc.RecordFlowCompleted(f)
	}

	if got := drainEvents(events); len(got) != 0 {
		t.Fatalf("移除后的会话不应再推送: %q", got)
	}
	if list, _ := svc.Sessions(1, 10); !slices.Equal(sessionIDs(list), []string{"c", "b", "a"}) {
		t.Fatalf("移除后的会话又回到列表: %q", sessionIDs(list))
	}
	if st := svc.Statistics(); st.TotalRequests != 3 {
		t.Fatalf("移除后完成的请求应计入统计、停录期间开始的不计: %d", st.TotalRequests)
	}
	if cache.Total() != 0 {
		t.Fatalf("移除后完成的请求的落盘副本应回收: %d 字节", cache.Total())
	}
	if len(svc.sessions.gone) != 0 {
		t.Fatalf("完成后应清掉记录: %v", svc.sessions.gone)
	}
}

// 构造器发出的会话在进行中被清空或删除后仍随进展写回，页签才收得到终态。
func TestImportedSessionsWrittenBackAfterRemoval(t *testing.T) {
	t.Parallel()
	svc := newTestService(t)
	f := newFlow("composed")
	svc.ImportFlowStarted(f)
	svc.ImportWSSession(&flow.WSSession{ID: "ws", Status: "open"}, nil)
	svc.ClearSessions()

	f.Response, f.State = &flow.Response{Status: 200}, flow.StateCompleted
	svc.ImportFlowCompleted(f)
	end := time.Now()
	svc.ImportWSSession(&flow.WSSession{ID: "ws", Status: "closed", EndTime: &end}, nil)

	if dto, ok := svc.Session("composed"); !ok || dto.Status != string(flow.StateCompleted) {
		t.Fatalf("构造器请求应写回终态: %+v ok=%v", dto, ok)
	}
	if dto, ok := svc.WSSession("ws"); !ok || dto.EndTime == "" {
		t.Fatalf("构造器连接应写回关闭: %+v ok=%v", dto, ok)
	}
	if len(svc.ws.gone) != 0 {
		t.Fatalf("写回后应清掉记录: %v", svc.ws.gone)
	}
}

// 进行中被删除或清空的 WebSocket 与流会话，之后的消息、关闭与迟到的进程信息都不写回、不推送，
// 关闭时清掉对它的记录；等响应头时 HTTP 会话就被删除的请求不留流会话。
func TestRemovedLiveSessionsStayGone(t *testing.T) {
	t.Parallel()
	svc := New(nil, core.NewEventBus(), "", "")
	for _, id := range []string{"w-del", "w-clear"} {
		svc.RecordWSSession(&flow.WSSession{ID: id, Status: "open"}, nil)
	}
	for _, id := range []string{"s-del", "s-clear", "s-early"} {
		svc.RecordFlowStarted(newFlow(id))
	}
	for _, id := range []string{"s-del", "s-clear"} {
		svc.RecordStreamSession(&flow.StreamSession{ID: id, Status: "open"}, nil)
	}
	svc.DeleteSession("w-del")
	svc.DeleteSession("s-del")
	svc.DeleteSession("s-early")
	svc.ClearSessions()
	events, unsubscribe := svc.Bus().Subscribe()
	defer unsubscribe()

	end := time.Now()
	for _, id := range []string{"w-del", "w-clear"} {
		svc.RecordWSSession(&flow.WSSession{ID: id, Status: "open", MessageCount: 1}, &flow.WSMessage{FlowID: id})
		closed := &flow.WSSession{ID: id, Status: "closed", EndTime: &end}
		svc.RecordWSSession(closed, nil)
		closed.Process = &flow.ProcessInfo{Name: "late"}
		svc.RecordWSSession(closed, nil)
	}
	for _, id := range []string{"s-del", "s-clear", "s-early"} {
		svc.RecordStreamSession(&flow.StreamSession{ID: id, Status: "open", MessageCount: 1}, &flow.StreamMessage{FlowID: id})
		svc.RecordStreamSession(&flow.StreamSession{ID: id, Status: "closed", EndTime: &end}, nil)
	}

	if got := drainEvents(events); len(got) != 0 {
		t.Fatalf("移除后的会话不应再推送: %q", got)
	}
	if _, n := svc.WSSessions(1, 10); n != 0 {
		t.Fatalf("WebSocket 会话又回到列表: %d 条", n)
	}
	if _, n := svc.StreamSessions(1, 10); n != 0 {
		t.Fatalf("流会话又回到列表: %d 条", n)
	}
	if len(svc.ws.gone) != 0 || len(svc.stream.gone) != 0 {
		t.Fatalf("会话关闭后应清掉记录: ws=%v stream=%v", svc.ws.gone, svc.stream.gone)
	}
}

// 停录期间不新建 WebSocket 会话；已在记录的照常更新，清空后在停录期间关闭也清掉记录。
func TestPausedRecordingKeepsLiveWebSockets(t *testing.T) {
	t.Parallel()
	svc := newTestService(t)
	svc.RecordWSSession(&flow.WSSession{ID: "kept", Status: "open"}, nil)
	svc.RecordWSSession(&flow.WSSession{ID: "cleared", Status: "open"}, nil)
	svc.StopRecording()
	svc.RecordWSSession(&flow.WSSession{ID: "new", Status: "open"}, nil)
	svc.DeleteSession("cleared")

	end := time.Now()
	for _, id := range []string{"kept", "cleared"} {
		svc.RecordWSSession(&flow.WSSession{ID: id, Status: "closed", EndTime: &end}, nil)
	}

	if dto, ok := svc.WSSession("kept"); !ok || dto.EndTime == "" {
		t.Fatalf("停录前建立的连接应更新到关闭: %+v ok=%v", dto, ok)
	}
	if _, ok := svc.WSSession("new"); ok {
		t.Fatal("停录期间不应新建会话")
	}
	if len(svc.ws.gone) != 0 {
		t.Fatalf("停录期间关闭也应清掉记录: %v", svc.ws.gone)
	}
}

// 被淘汰的进行中会话之后的变化不写回；已结束的被淘汰不留记录。
func TestRingEvictedLiveSessionStaysGone(t *testing.T) {
	t.Parallel()
	s := newWSStore(1)
	always := func() bool { return true }
	end := time.Now()
	s.put(&flow.WSSession{ID: "closed", EndTime: &end})
	s.put(&flow.WSSession{ID: "live"})
	if _, _, ok := s.update(&flow.WSSession{ID: "closed", EndTime: &end, Process: &flow.ProcessInfo{Name: "late"}}, always); ok {
		t.Fatal("已淘汰的已结束会话不应因迟到的变化写回")
	}
	s.update(&flow.WSSession{ID: "next"}, always)
	if _, _, ok := s.update(&flow.WSSession{ID: "live", MessageCount: 1}, always); ok {
		t.Fatal("已淘汰的进行中会话不应写回")
	}
	if _, ok := s.get("next"); !ok || len(s.items) != 1 {
		t.Fatalf("存储应只剩 next: %v", s.ids())
	}
	if _, _, ok := s.update(&flow.WSSession{ID: "live", EndTime: &end}, always); ok {
		t.Fatal("已淘汰的会话关闭时不应写回")
	}
	if len(s.gone) != 0 {
		t.Fatalf("关闭后应清掉记录，已结束的会话不应留记录: %v", s.gone)
	}
}
