// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package service

import (
	"net/http"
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

// sessionStore 按 flow.ID 键控存储 HTTP 会话(即 Flow),带容量上限的有序环。
type sessionStore struct {
	mu    sync.RWMutex
	order []string
	items map[string]*flow.Flow
	cap   int
	// pending 保存转发 goroutine 为进行中的会话发布的状态；与会话共用生命周期。
	pending map[string]pendingState
	// onEvict 在一条会话被淘汰 / 删除 / 清空时调用,用于回收它的响应体落盘副本。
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

func (s *sessionStore) put(f *flow.Flow) {
	s.putWithPending(f, nil)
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

func (s *sessionStore) putWithPending(f *flow.Flow, p *pendingState) {
	s.mu.Lock()
	var evicted []*flow.Flow
	if _, exists := s.items[f.ID]; !exists {
		s.order = append(s.order, f.ID)
		// 超出容量时淘汰最旧的。
		evicted = s.trimLocked()
	}
	s.items[f.ID] = f
	if p != nil {
		s.pending[f.ID] = *p
	} else {
		delete(s.pending, f.ID)
	}
	onEvict := s.onEvict
	s.mu.Unlock()
	evictAll(onEvict, evicted)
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

// trimLocked 把超出容量的最旧记录摘出来,返回被淘汰的 Flow(供锁外回收其落盘副本)。
func (s *sessionStore) trimLocked() []*flow.Flow {
	var evicted []*flow.Flow
	for len(s.order) > s.cap {
		oldest := s.order[0]
		s.order = s.order[1:]
		if f, ok := s.items[oldest]; ok {
			evicted = append(evicted, f)
		}
		delete(s.items, oldest)
		delete(s.pending, oldest)
	}
	return evicted
}

func (s *sessionStore) updatePending(p pendingState) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, pending := s.pending[p.snapshot.ID]; !pending {
		return false
	}
	s.pending[p.snapshot.ID] = p
	return true
}

func (s *sessionStore) get(id string) (*flow.Flow, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	f, ok := s.items[id]
	return f, ok
}

// stableView 在同一次加锁内取会话及其状态：已完成的会话经 put 在锁内交接，此后可直接读 f；
// 进行中的会话（pending 为真）仍由转发 goroutine 改写，只能读 p 与 f 的并发安全访问器，以及
// 创建后不再改写的字段（ID、Protocol、ConnID、Timing.RequestAt）。p 只在进行中有效。
func (s *sessionStore) stableView(id string) (f *flow.Flow, p pendingState, pending, ok bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	f, ok = s.items[id]
	if !ok {
		return nil, pendingState{}, false, false
	}
	p, pending = s.pending[id]
	return f, p, pending, true
}

// readableRequest 是 stableView 结果里可读的请求：进行中的会话取发布的副本，否则即 f.Request。
func readableRequest(f *flow.Flow, p pendingState, pending bool) *flow.Request {
	if pending {
		return p.request
	}
	return f.Request
}

// stableItem 是 stableView 在列表里的一项。
type stableItem struct {
	f        *flow.Flow
	snapshot HTTPSessionDTO
	pending  bool
}

// listStable 与 list 的顺序和分页相同，每条附带 stableView 的状态。
func (s *sessionStore) listStable(page, pageSize int) ([]stableItem, int) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	total := len(s.order)
	start, end := pageBounds(total, page, pageSize)
	out := make([]stableItem, 0, end-start)
	for i := total - 1 - start; i >= total-end; i-- {
		id := s.order[i]
		if f, ok := s.items[id]; ok {
			p, pending := s.pending[id]
			out = append(out, stableItem{f: f, snapshot: p.snapshot, pending: pending})
		}
	}
	return out, total
}

// ids 返回调用时刻的会话 ID 快照，顺序为最新优先。调用方可逐条取详情，避免
// 在持续有新流量写入时按页扫描产生重复或遗漏。
func (s *sessionStore) ids() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return newestFirst(s.order)
}

func newestFirst(order []string) []string {
	out := make([]string, 0, len(order))
	for i := len(order) - 1; i >= 0; i-- {
		out = append(out, order[i])
	}
	return out
}

// list 返回最新优先的分页结果与总数。
func (s *sessionStore) list(page, pageSize int) ([]*flow.Flow, int) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	total := len(s.order)
	start, end := pageBounds(total, page, pageSize)
	out := make([]*flow.Flow, 0, end-start)
	// order 按入库顺序追加,倒序遍历即"最新在前";只遍历本页区间,不整表倒排。
	for i := total - 1 - start; i >= total-end; i-- {
		if f, ok := s.items[s.order[i]]; ok {
			out = append(out, f)
		}
	}
	return out, total
}

func (s *sessionStore) delete(id string) {
	s.mu.Lock()
	f, ok := s.items[id]
	if ok {
		delete(s.items, id)
		delete(s.pending, id)
		for i, oid := range s.order {
			if oid == id {
				s.order = append(s.order[:i], s.order[i+1:]...)
				break
			}
		}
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
	for _, f := range s.items {
		evicted = append(evicted, f)
	}
	s.items = make(map[string]*flow.Flow)
	s.pending = make(map[string]pendingState)
	s.order = nil
	onEvict := s.onEvict
	s.mu.Unlock()
	evictAll(onEvict, evicted)
}

// wsStore 存储 WebSocket 会话。
type wsStore struct {
	mu    sync.RWMutex
	order []string
	items map[string]*flow.WSSession
	cap   int
}

func newWSStore(capacity int) *wsStore {
	if capacity <= 0 {
		capacity = 2000
	}
	return &wsStore{items: make(map[string]*flow.WSSession), cap: capacity}
}

func (s *wsStore) put(ws *flow.WSSession) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.items[ws.ID]; !exists {
		s.order = append(s.order, ws.ID)
		for len(s.order) > s.cap {
			oldest := s.order[0]
			s.order = s.order[1:]
			delete(s.items, oldest)
		}
	}
	s.items[ws.ID] = ws
}

func (s *wsStore) get(id string) (*flow.WSSession, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	ws, ok := s.items[id]
	return ws, ok
}

// ids 返回最新优先的 ID 快照。
func (s *wsStore) ids() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return newestFirst(s.order)
}

func (s *wsStore) list(page, pageSize int) ([]*flow.WSSession, int) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	total := len(s.order)
	start, end := pageBounds(total, page, pageSize)
	out := make([]*flow.WSSession, 0, end-start)
	for i := total - 1 - start; i >= total-end; i-- {
		if ws, ok := s.items[s.order[i]]; ok {
			out = append(out, ws)
		}
	}
	return out, total
}

func (s *wsStore) clear() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.items = make(map[string]*flow.WSSession)
	s.order = nil
}

// streamStore 存储流式会话(SSE / gRPC / 分块流),结构同 wsStore。
type streamStore struct {
	mu    sync.RWMutex
	order []string
	items map[string]*flow.StreamSession
	cap   int
}

func newStreamStore(capacity int) *streamStore {
	if capacity <= 0 {
		capacity = 2000
	}
	return &streamStore{items: make(map[string]*flow.StreamSession), cap: capacity}
}

func (s *streamStore) put(ss *flow.StreamSession) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.items[ss.ID]; !exists {
		s.order = append(s.order, ss.ID)
		for len(s.order) > s.cap {
			oldest := s.order[0]
			s.order = s.order[1:]
			delete(s.items, oldest)
		}
	}
	s.items[ss.ID] = ss
}

func (s *streamStore) get(id string) (*flow.StreamSession, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	ss, ok := s.items[id]
	return ss, ok
}

// ids 返回最新优先的 ID 快照。
func (s *streamStore) ids() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return newestFirst(s.order)
}

func (s *streamStore) list(page, pageSize int) ([]*flow.StreamSession, int) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	total := len(s.order)
	start, end := pageBounds(total, page, pageSize)
	out := make([]*flow.StreamSession, 0, end-start)
	for i := total - 1 - start; i >= total-end; i-- {
		if ss, ok := s.items[s.order[i]]; ok {
			out = append(out, ss)
		}
	}
	return out, total
}

func (s *streamStore) clear() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.items = make(map[string]*flow.StreamSession)
	s.order = nil
}
