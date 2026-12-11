// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package service

import (
	"net/http"
	"slices"
	"sync"

	"github.com/mintfog/sniffy/internal/flow"
)

// defaultPageSize 是分页参数缺省/非法时的每页条数。
const defaultPageSize = 50

// pageBounds 把分页参数规整为 order 上的下标区间 [start, end)(按"最新优先"的倒序计数)。
// page/pageSize 来自 URL query,(page-1)*pageSize 可能溢出为负;溢出按越界页处理,返回空页。
func pageBounds(total, page, pageSize int) (start, end int) {
	if page < 1 {
		page = 1
	}
	if pageSize <= 0 {
		pageSize = defaultPageSize
	}
	start = (page - 1) * pageSize
	if start < 0 || start > total {
		start = total
	}
	end = start + pageSize
	if end < start || end > total {
		end = total
	}
	return start, end
}

// sequence 记录会话的入库顺序与入库序号。容量淘汰只发生在最旧的一端，所以存储里每条会话的
// 序号都不小于 floor，且 floor 只增不减；界面记住见过的最大下限、丢掉序号更小的会话，就与存储
// 一致，不依赖每次淘汰的通知按时按序送达。用户删除的会话可能在中间，由界面自己移除。
type sequence struct {
	order []string
	seqs  map[string]uint64
	// last 是最近分配的序号。清空后不归零，下限因此只增不减。
	last uint64
}

func (q *sequence) add(id string) uint64 {
	if q.seqs == nil {
		q.seqs = make(map[string]uint64)
	}
	q.last++
	q.order = append(q.order, id)
	q.seqs[id] = q.last
	return q.last
}

func (q *sequence) len() int { return len(q.order) }

// popOldest 摘掉最旧的一条并返回其 ID，调用方保证非空。
func (q *sequence) popOldest() string {
	id := q.order[0]
	q.order = q.order[1:]
	delete(q.seqs, id)
	return id
}

func (q *sequence) remove(id string) {
	if _, ok := q.seqs[id]; !ok {
		return
	}
	delete(q.seqs, id)
	if i := slices.Index(q.order, id); i >= 0 {
		q.order = slices.Delete(q.order, i, i+1)
	}
}

func (q *sequence) reset() {
	q.order = nil
	q.seqs = nil
}

func (q *sequence) of(id string) uint64 { return q.seqs[id] }

// floor 是存储里最旧那条的序号；存储为空时是下一个待分配的序号。
func (q *sequence) floor() uint64 {
	if len(q.order) == 0 {
		return q.last + 1
	}
	return q.seqs[q.order[0]]
}

// newestFirst 返回 order 在 [start, end)（按最新优先计数）区间内的 ID。
func (q *sequence) newestFirst(start, end int) []string {
	total := len(q.order)
	out := make([]string, 0, end-start)
	for i := total - 1 - start; i >= total-end; i-- {
		out = append(out, q.order[i])
	}
	return out
}

// sessionStore 按 flow.ID 键控存储 HTTP 会话(即 Flow),带容量上限的有序环。
type sessionStore struct {
	mu    sync.RWMutex
	seq   sequence
	items map[string]*flow.Flow
	cap   int
	// pending 保存转发 goroutine 为进行中的会话发布的状态；与会话共用生命周期。
	pending map[string]pendingState
	// gone 记下被删除、清空或淘汰时还在进行中的会话，完成时凭它计入统计、回收落盘副本，并删掉记录。
	gone map[string]struct{}
	// onEvict 在一条会话被淘汰 / 删除 / 清空时调用,用于回收它的响应体落盘副本；
	// 进行中被移除的在完成时再调一次,见 complete。
	// 一律在释放锁之后调用(删文件是 IO,不该压在存储锁里)。
	onEvict func(f *flow.Flow)
}

func newSessionStore(capacity int) *sessionStore {
	if capacity <= 0 {
		capacity = 5000
	}
	return &sessionStore{
		items:   make(map[string]*flow.Flow),
		pending: make(map[string]pendingState),
		gone:    make(map[string]struct{}),
		cap:     capacity,
	}
}

// setOnEvict 注册会话被移出存储时的回收回调。
func (s *sessionStore) setOnEvict(fn func(f *flow.Flow)) {
	s.mu.Lock()
	s.onEvict = fn
	s.mu.Unlock()
}

// evictAll 在锁外逐个回调,通知调用方这些会话已不在存储中。
// 回调由调用方持锁取出后传入:onEvict 有并发读写,不能在锁外直接读该字段。
func evictAll(fn func(f *flow.Flow), flows []*flow.Flow) {
	if fn == nil {
		return
	}
	for _, f := range flows {
		if f != nil {
			fn(f)
		}
	}
}

// put 存入或覆盖一条会话，返回它的序号与存入后存储的下限（见 sequence）。
func (s *sessionStore) put(f *flow.Flow) (seq, floor uint64) {
	return s.putWithPending(f, nil)
}

// pendingState 是转发 goroutine 为进行中的会话发布的只读状态。
type pendingState struct {
	// snapshot 是会话摘要，不带正文；要请求正文时从 request 现取。
	snapshot HTTPSessionDTO
	// request 是发布时的请求副本，内容与 snapshot 一致，见 publishedRequest。
	request *flow.Request
}

// publish 在转发 goroutine 上构造进行中会话要发布的状态。
func publish(f *flow.Flow) pendingState {
	return pendingState{snapshot: SessionDTO(f), request: publishedRequest(f.Request)}
}

// publishedRequest 复制请求供其他 goroutine 只读。规则会原地改写头部 map，须另复制一份；
// Body 与 RawHeaders 只会被整体替换（见 flow.Request），与原件共享。
func publishedRequest(r *flow.Request) *flow.Request {
	if r == nil {
		return nil
	}
	cp := *r
	cp.Header = http.Header(r.Header).Clone()
	return &cp
}

// putWithPending 同 put；p 非空时把会话序号写进 p.snapshot 后一并保存。
func (s *sessionStore) putWithPending(f *flow.Flow, p *pendingState) (seq, floor uint64) {
	s.mu.Lock()
	var evicted []*flow.Flow
	seq = s.seq.of(f.ID)
	if seq == 0 {
		seq = s.seq.add(f.ID)
		evicted = s.trimLocked()
	}
	s.items[f.ID] = f
	if p != nil {
		p.snapshot.Seq = seq
		s.pending[f.ID] = *p
	} else {
		delete(s.pending, f.ID)
	}
	floor = s.seq.floor()
	onEvict := s.onEvict
	s.mu.Unlock()
	evictAll(onEvict, evicted)
	return seq, floor
}

// complete 用完成的 f 覆盖仍在存储里的同 ID 会话，stored 为真。进行中被删除、清空或淘汰的不写回，
// removed 为真，它的落盘副本经 onEvict 回收（移除时副本可能还没落盘）；两者都为假表示开始时没有入库。
func (s *sessionStore) complete(f *flow.Flow) (seq, floor uint64, stored, removed bool) {
	s.mu.Lock()
	if seq = s.seq.of(f.ID); seq != 0 {
		s.items[f.ID] = f
		delete(s.pending, f.ID)
		floor = s.seq.floor()
		s.mu.Unlock()
		return seq, floor, true, false
	}
	_, removed = s.gone[f.ID]
	delete(s.gone, f.ID)
	onEvict := s.onEvict
	s.mu.Unlock()
	if removed {
		evictAll(onEvict, []*flow.Flow{f})
	}
	return 0, 0, false, removed
}

// dropLocked 从 items 与 pending 移除会话，还在进行中的记进 gone；调用方负责维护 seq。
func (s *sessionStore) dropLocked(id string) {
	if _, inFlight := s.pending[id]; inFlight {
		s.gone[id] = struct{}{}
	}
	delete(s.items, id)
	delete(s.pending, id)
}

// setCap 调整容量上限并按需淘汰最旧记录(0 或负数忽略)。
func (s *sessionStore) setCap(n int) {
	if n <= 0 {
		return
	}
	s.mu.Lock()
	s.cap = n
	evicted := s.trimLocked()
	onEvict := s.onEvict
	s.mu.Unlock()
	evictAll(onEvict, evicted)
}

func (s *sessionStore) capacity() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cap
}

func (s *sessionStore) floor() uint64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.seq.floor()
}

// trimLocked 把超出容量的最旧记录摘出来,返回被淘汰的 Flow(供锁外回收其落盘副本)。
func (s *sessionStore) trimLocked() []*flow.Flow {
	var evicted []*flow.Flow
	for s.seq.len() > s.cap {
		id := s.seq.popOldest()
		if f, ok := s.items[id]; ok {
			evicted = append(evicted, f)
		}
		s.dropLocked(id)
	}
	return evicted
}

// updatePending 替换进行中会话发布的状态，把会话序号写进 p.snapshot；会话已不在进行中时返回 false。
func (s *sessionStore) updatePending(p *pendingState) (floor uint64, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := p.snapshot.ID
	if _, pending := s.pending[id]; !pending {
		return 0, false
	}
	p.snapshot.Seq = s.seq.of(id)
	s.pending[id] = *p
	return s.seq.floor(), true
}

func (s *sessionStore) has(id string) bool {
	_, ok := s.get(id)
	return ok
}

func (s *sessionStore) get(id string) (*flow.Flow, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	f, ok := s.items[id]
	return f, ok
}

// stableItem 是会话及其状态：已完成的会话经 put 在锁内交接，此后可直接读 f；进行中的会话
// （pending 为真）仍由转发 goroutine 改写，只能读 p 与 f 的并发安全访问器，以及创建后不再
// 改写的字段（ID、Protocol、ConnID、Timing.RequestAt）。p 只在进行中有效。
type stableItem struct {
	f       *flow.Flow
	p       pendingState
	pending bool
	seq     uint64
}

func (s *sessionStore) itemLocked(id string) (stableItem, bool) {
	f, ok := s.items[id]
	if !ok {
		return stableItem{}, false
	}
	p, pending := s.pending[id]
	return stableItem{f: f, p: p, pending: pending, seq: s.seq.of(id)}, true
}

// view 在同一次加锁内取会话及其状态，约定见 stableItem。
func (s *sessionStore) view(id string) (stableItem, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.itemLocked(id)
}

// stableView 是只要会话与状态、不要序号的 view。
func (s *sessionStore) stableView(id string) (f *flow.Flow, p pendingState, pending, ok bool) {
	it, ok := s.view(id)
	return it.f, it.p, it.pending, ok
}

// readableRequest 是 stableView 结果里可读的请求：进行中的会话取发布的副本，否则即 f.Request。
func readableRequest(f *flow.Flow, p pendingState, pending bool) *flow.Request {
	if pending {
		return p.request
	}
	return f.Request
}

// listStable 与 list 的顺序和分页相同，每条附带 view 的状态。
func (s *sessionStore) listStable(page, pageSize int) ([]stableItem, int) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	total := s.seq.len()
	start, end := pageBounds(total, page, pageSize)
	out := make([]stableItem, 0, end-start)
	for _, id := range s.seq.newestFirst(start, end) {
		if it, ok := s.itemLocked(id); ok {
			out = append(out, it)
		}
	}
	return out, total
}

// ids 返回调用时刻的会话 ID 快照，顺序为最新优先。调用方可逐条取详情，避免
// 在持续有新流量写入时按页扫描产生重复或遗漏。
func (s *sessionStore) ids() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.seq.newestFirst(0, s.seq.len())
}

// list 返回最新优先的分页结果与总数。
func (s *sessionStore) list(page, pageSize int) ([]*flow.Flow, int) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	total := s.seq.len()
	start, end := pageBounds(total, page, pageSize)
	out := make([]*flow.Flow, 0, end-start)
	for _, id := range s.seq.newestFirst(start, end) {
		if f, ok := s.items[id]; ok {
			out = append(out, f)
		}
	}
	return out, total
}

func (s *sessionStore) delete(id string) {
	s.mu.Lock()
	f, ok := s.items[id]
	if ok {
		s.dropLocked(id)
		s.seq.remove(id)
	}
	onEvict := s.onEvict
	s.mu.Unlock()
	if ok {
		evictAll(onEvict, []*flow.Flow{f})
	}
}

func (s *sessionStore) clear() {
	s.mu.Lock()
	evicted := make([]*flow.Flow, 0, len(s.items))
	for id, f := range s.items {
		evicted = append(evicted, f)
		s.dropLocked(id)
	}
	s.seq.reset()
	onEvict := s.onEvict
	s.mu.Unlock()
	evictAll(onEvict, evicted)
}

// ring 是 WebSocket 与流式会话的存储：按入库顺序保存，超出容量淘汰最旧的；同 ID 复写
// （消息追加）只覆盖内容，不改变位置与序号。
type ring[T any] struct {
	mu    sync.RWMutex
	seq   sequence
	items map[string]T
	cap   int
	idOf  func(T) string
	ended func(T) bool
	// gone 记下被删除、清空或淘汰时还没结束的会话，它们之后的变化不再写回；结束时的那次变化顺带删掉记录。
	gone map[string]struct{}
}

// stored 是存储里的一条会话及其序号。
type stored[T any] struct {
	v   T
	seq uint64
}

type (
	wsStore     = ring[*flow.WSSession]
	streamStore = ring[*flow.StreamSession]
)

func newRing[T any](capacity int, idOf func(T) string, ended func(T) bool) *ring[T] {
	if capacity <= 0 {
		capacity = 2000
	}
	return &ring[T]{items: make(map[string]T), cap: capacity, idOf: idOf, ended: ended, gone: make(map[string]struct{})}
}

func newWSStore(capacity int) *wsStore {
	return newRing(capacity, func(ws *flow.WSSession) string { return ws.ID },
		func(ws *flow.WSSession) bool { return ws.EndTime != nil })
}

func newStreamStore(capacity int) *streamStore {
	return newRing(capacity, func(ss *flow.StreamSession) string { return ss.ID },
		func(ss *flow.StreamSession) bool { return ss.EndTime != nil })
}

// put 存入或覆盖一条会话，返回它的序号与存入后存储的下限（见 sequence）。
func (s *ring[T]) put(v T) (seq, floor uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.gone, s.idOf(v))
	return s.putLocked(v), s.seq.floor()
}

// update 记录抓到的会话的建立与之后的变化；不在存储里的会话只在持锁调用 mayCreate 为真时新建。
// 被删除、清空或淘汰的会话不再写回，返回 ok=false：移除时还没结束的由 gone 认出，结束那次变化顺带删掉记录；
// 已结束的不会再新建，不在存储里就是移除后迟到的变化（如进程信息补全）。
func (s *ring[T]) update(v T, mayCreate func() bool) (seq, floor uint64, ok bool) {
	id := s.idOf(v)
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, gone := s.gone[id]; gone {
		if s.ended(v) {
			delete(s.gone, id)
		}
		return 0, 0, false
	}
	if s.seq.of(id) == 0 && (s.ended(v) || !mayCreate()) {
		return 0, 0, false
	}
	return s.putLocked(v), s.seq.floor(), true
}

func (s *ring[T]) putLocked(v T) uint64 {
	id := s.idOf(v)
	seq := s.seq.of(id)
	if seq == 0 {
		seq = s.seq.add(id)
		for s.seq.len() > s.cap {
			s.dropLocked(s.seq.popOldest())
		}
	}
	s.items[id] = v
	return seq
}

// dropLocked 从 items 移除会话，还没结束的记进 gone；调用方负责维护 seq。
func (s *ring[T]) dropLocked(id string) {
	if v, ok := s.items[id]; ok && !s.ended(v) {
		s.gone[id] = struct{}{}
	}
	delete(s.items, id)
}

func (s *ring[T]) delete(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dropLocked(id)
	s.seq.remove(id)
}

func (s *ring[T]) get(id string) (T, bool) {
	e, ok := s.entry(id)
	return e.v, ok
}

func (s *ring[T]) entry(id string) (stored[T], bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	v, ok := s.items[id]
	return stored[T]{v: v, seq: s.seq.of(id)}, ok
}

// ids 返回最新优先的 ID 快照。
func (s *ring[T]) ids() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.seq.newestFirst(0, s.seq.len())
}

// list 返回最新优先的分页结果与总数。
func (s *ring[T]) list(page, pageSize int) ([]stored[T], int) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	total := s.seq.len()
	start, end := pageBounds(total, page, pageSize)
	out := make([]stored[T], 0, end-start)
	for _, id := range s.seq.newestFirst(start, end) {
		if v, ok := s.items[id]; ok {
			out = append(out, stored[T]{v: v, seq: s.seq.of(id)})
		}
	}
	return out, total
}

func (s *ring[T]) floor() uint64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.seq.floor()
}

func (s *ring[T]) clear() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id := range s.items {
		s.dropLocked(id)
	}
	s.seq.reset()
}
