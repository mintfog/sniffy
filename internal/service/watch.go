// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package service

import (
	"slices"
	"time"
)

// SessionWatch 找出开始等待之后才出现的匹配会话：创建时记下存储里已有的会话，之后每次 Poll 只看新出现的。
// 不依赖事件的载荷，事件总线丢了事件也不会漏掉会话。不可并发使用。
type SessionWatch struct {
	poll func() ([]SessionRow, []MessageSessionRow)
}

// WatchSessions 按会话查询的条件与快捷筛选等待新会话。includePending 为假时只计已结束的会话，
// 进行中的会话等它结束后再判断。
func (s *Service) WatchSessions(kind string, q SessionQuery, includePending bool) (*SessionWatch, error) {
	switch kind {
	case "", QueryKindHTTP:
		src, q, err := s.httpQuery(q)
		if err != nil {
			return nil, err
		}
		w := newWatcher(s.sessions.ids, src, q.Budget, includePending)
		return &SessionWatch{poll: func() ([]SessionRow, []MessageSessionRow) { return w.poll(), nil }}, nil
	case QueryKindWebSocket, QueryKindStream:
		ids, load := s.ws.ids, s.wsRowByID
		if kind == QueryKindStream {
			ids, load = s.stream.ids, s.streamRowByID
		}
		src, q, err := messageQuery(kind, ids(), load, q)
		if err != nil {
			return nil, err
		}
		w := newWatcher(ids, src, q.Budget, includePending)
		return &SessionWatch{poll: func() ([]SessionRow, []MessageSessionRow) { return nil, w.poll() }}, nil
	}
	return nil, queryErrorf("unknown kind %q; use http, websocket or stream", kind)
}

// Poll 返回上次以来新出现的匹配会话，按出现的先后。
func (w *SessionWatch) Poll() ([]SessionRow, []MessageSessionRow) { return w.poll() }

type watcher[T queryItem, R any] struct {
	ids     func() []string
	src     querySource[T, R]
	budget  ScanBudget
	pending bool
	// seen 是不用再看的会话：开始等待时已有的，以及已经判断过的已结束会话。
	seen map[string]bool
}

func newWatcher[T queryItem, R any](ids func() []string, src querySource[T, R], budget ScanBudget, pending bool) *watcher[T, R] {
	seen := make(map[string]bool, len(src.ids))
	for _, id := range src.ids {
		seen[id] = true
	}
	return &watcher[T, R]{ids: ids, src: src, budget: budget, pending: pending, seen: seen}
}

// poll 从旧到新检查没看过的会话。扫描预算用完时停下，剩下的留到下一次。
func (w *watcher[T, R]) poll() []R {
	st := &scanState{budget: w.budget.withDefaults()}
	st.deadline = time.Now().Add(st.budget.Time)
	var out []R
	scanned := 0
	ids := w.ids()
	for _, id := range slices.Backward(ids) {
		if w.seen[id] {
			continue
		}
		st.stoppable = scanned > 0
		if st.stoppable && st.exhausted() {
			break
		}
		v, ok := w.src.load(id)
		if !ok || v.inProgress() && !w.pending {
			continue
		}
		hit := w.src.match(v, st)
		if st.interrupted {
			break
		}
		scanned++
		// 进行中的会话没命中时留着，结束后条件可能成立。
		if hit || !v.inProgress() {
			w.seen[id] = true
		}
		if hit {
			out = append(out, w.src.toRow(v))
		}
	}
	return out
}
