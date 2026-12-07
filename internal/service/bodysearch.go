// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package service

import (
	"slices"
)

// BodySearch 是界面按请求体或响应体筛选会话的一次查询。取反的匹配方式按对应的正向方式求值，由界面取反。
type BodySearch struct {
	Side  string   `json:"side"` // request | response
	Op    string   `json:"op"`
	Value string   `json:"value"`
	IDs   []string `json:"ids"`
}

// SearchSessionBodies 返回 IDs 中正文命中条件的 HTTP 会话。匹配的文本与单条会话详情里的正文预览相同：
// 二进制、非法 UTF-8 与落盘的透传正文不参与，超过预览上限的只取前段。
func (s *Service) SearchSessionBodies(q BodySearch) ([]string, error) {
	if q.Side != BodySideRequest && q.Side != BodySideResponse {
		return nil, queryErrorf("unknown body side %q", q.Side)
	}
	if !slices.Contains(SearchOps, q.Op) {
		return nil, queryErrorf("unknown match op %q", q.Op)
	}
	m, err := newTextMatcher(q.Op, q.Value)
	if err != nil {
		return nil, err
	}
	hits := []string{}
	for _, id := range q.IDs {
		if s.bodyHit(id, q.Side, m) {
			hits = append(hits, id)
		}
	}
	return hits, nil
}

func (s *Service) bodyHit(id, side string, m *textMatcher) bool {
	f, p, pending, ok := s.sessions.stableView(id)
	if !ok {
		return false
	}
	var body []byte
	switch {
	case side == BodySideRequest:
		if r := readableRequest(f, p, pending); r != nil {
			body = r.Body
		}
	// 进行中的会话没有可读的响应：f.Response 仍由转发 goroutine 改写。
	case side == BodySideResponse && !pending && f.Response != nil:
		body = f.Response.Body
	}
	text := previewBody(body)
	if len(text) > bodyPreviewLimit {
		text = trimIncompleteRune(text[:bodyPreviewLimit])
	}
	return hitBody(text, m)
}
