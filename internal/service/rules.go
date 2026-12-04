// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package service

import (
	"bytes"
	"encoding/json"
	"os"
	"sync"
	"time"

	"github.com/mintfog/sniffy/internal/flow"
)

// InterceptRule 与前端 web/src/types 的 InterceptRule 对齐。
type InterceptRule struct {
	ID            string               `json:"id"`
	Name          string               `json:"name"`
	Description   string               `json:"description,omitempty"`
	Enabled       bool                 `json:"enabled"`
	Conditions    []InterceptCondition `json:"conditions"`
	Actions       []InterceptAction    `json:"actions"`
	Priority      int                  `json:"priority"`
	LogicOperator string               `json:"logicOperator"`
	Tags          []string             `json:"tags,omitempty"`
	CreatedAt     string               `json:"createdAt"`
	// UpdatedAt 精确到纳秒，界面用它判断后端的版本是否变了，同一秒内的两次改动也要分得开。
	UpdatedAt string `json:"updatedAt"`
	// CreatedBy 是规则的来源，MCP 创建的形如 mcp:Claude Code，界面与 REST 创建的为空。
	CreatedBy string `json:"createdBy,omitempty"`
	// ExpiresAt 是到期时刻（RFC 3339），到期后规则自动删除；为空表示不到期。
	ExpiresAt string `json:"expiresAt,omitempty"`

	// expires 是解析后的 ExpiresAt，判断到期时不必每次解析。
	expires time.Time
}

// expired 判断规则在 now 时是否已经到期。
func (r *InterceptRule) expired(now time.Time) bool {
	return !r.expires.IsZero() && !now.Before(r.expires)
}

// setExpiry 按 ExpiresAt 设置 expires，写不对的到期时刻当作不到期，不让手工编辑的文件删掉规则。
func (r *InterceptRule) setExpiry() {
	r.expires = time.Time{}
	if t, err := time.Parse(time.RFC3339, r.ExpiresAt); err == nil {
		r.expires = t
	}
}

// InterceptCondition 匹配条件。
type InterceptCondition struct {
	Type          string `json:"type"`
	Operator      string `json:"operator"`
	Value         any    `json:"value"`
	Value2        any    `json:"value2,omitempty"`
	CaseSensitive bool   `json:"caseSensitive,omitempty"`
	Negate        bool   `json:"negate,omitempty"`
	HeaderName    string `json:"headerName,omitempty"`
}

// InterceptAction 命中后的动作。
type InterceptAction struct {
	Type        string         `json:"type"`
	Parameters  map[string]any `json:"parameters"`
	Enabled     bool           `json:"enabled,omitempty"`
	Description string         `json:"description,omitempty"`
}

type ruleStore struct {
	mu    sync.RWMutex
	order []string
	// items 里的规则一经写入不再改动，改动一律换成新副本：list 与 get 交出的指针会在锁外被读。
	items map[string]*InterceptRule
	path  string // 持久化文件;为空则仅内存

	// onChange 在规则增删改之后调用，在锁外执行。
	onChange func()
	// expiry 在最早到期的规则到期时清理，随每次改动重新安排；nextExpiry 是它的触发时刻，没有会到期的规则时为零。
	expiry     *time.Timer
	nextExpiry time.Time
	// lastStamp 是最近一次发出的改动时刻，见 stampLocked。
	lastStamp time.Time
}

// stampLocked 返回晚于上一次的改动时刻，调用方需持有 rs.mu。Windows 的 time.Now 约 0.5–15.6ms 才走一跳，
// 同一跳里的两次改动会拿到同一个时刻，故顺延 1ns。
func (rs *ruleStore) stampLocked() string {
	now := time.Now()
	if !now.After(rs.lastStamp) {
		now = rs.lastStamp.Add(time.Nanosecond)
	}
	rs.lastStamp = now
	return now.Format(time.RFC3339Nano)
}

func newRuleStore(path string) *ruleStore {
	rs := &ruleStore{items: make(map[string]*InterceptRule), path: path}
	rs.load()
	rs.mu.Lock()
	rs.removeExpiredLocked(time.Now())
	rs.scheduleExpiryLocked()
	rs.mu.Unlock()
	return rs
}

func (rs *ruleStore) setOnChange(fn func()) {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	rs.onChange = fn
}

// changed 通知规则有变化。
func (rs *ruleStore) changed() {
	rs.mu.RLock()
	fn := rs.onChange
	rs.mu.RUnlock()
	if fn != nil {
		fn()
	}
}

// removeExpiredLocked 删除已到期的规则并落盘，返回是否删了规则。调用方持有 rs.mu。
func (rs *ruleStore) removeExpiredLocked(now time.Time) bool {
	kept := rs.order[:0]
	removed := false
	for _, id := range rs.order {
		if r, ok := rs.items[id]; ok && r.expired(now) {
			delete(rs.items, id)
			removed = true
			continue
		}
		kept = append(kept, id)
	}
	rs.order = kept
	if removed {
		rs.save()
	}
	return removed
}

// scheduleExpiryLocked 按最早的到期时刻安排清理。调用方持有 rs.mu。
func (rs *ruleStore) scheduleExpiryLocked() {
	var next time.Time
	for _, r := range rs.items {
		if !r.expires.IsZero() && (next.IsZero() || r.expires.Before(next)) {
			next = r.expires
		}
	}
	if rs.expiry != nil {
		rs.expiry.Stop()
		rs.expiry = nil
	}
	rs.nextExpiry = next
	if !next.IsZero() {
		rs.expiry = time.AfterFunc(time.Until(next), rs.sweep)
	}
}

// sweep 删除到期的规则，再安排下一次清理。
func (rs *ruleStore) sweep() {
	rs.mu.Lock()
	removed := rs.removeExpiredLocked(time.Now())
	rs.scheduleExpiryLocked()
	rs.mu.Unlock()
	if removed {
		rs.changed()
	}
}

func (rs *ruleStore) load() {
	if rs.path == "" {
		return
	}
	data, err := os.ReadFile(rs.path)
	if err != nil {
		return
	}
	// 手工编辑保存的文件可能带 UTF-8 BOM（见 readConfigFile）。不去掉的话规则会被当作空列表，
	// 下一次保存就把用户的规则文件整份覆盖。
	data = bytes.TrimPrefix(data, []byte("\ufeff"))
	var rules []*InterceptRule
	if json.Unmarshal(data, &rules) != nil {
		return
	}
	for _, r := range rules {
		r.setExpiry()
		rs.items[r.ID] = r
		rs.order = append(rs.order, r.ID)
	}
}

func (rs *ruleStore) save() {
	if rs.path == "" {
		return
	}
	out := make([]*InterceptRule, 0, len(rs.order))
	for _, id := range rs.order {
		if r, ok := rs.items[id]; ok {
			out = append(out, r)
		}
	}
	if data, err := json.MarshalIndent(out, "", "  "); err == nil {
		_ = os.WriteFile(rs.path, data, 0o644)
	}
}

// list 返回未到期的规则：清理的定时器晚一点触发时，到期的规则也不再生效。它在每个请求的热路径上，
// 没有会到期的规则时不取时间。
func (rs *ruleStore) list() []*InterceptRule {
	rs.mu.RLock()
	defer rs.mu.RUnlock()
	var now time.Time
	if !rs.nextExpiry.IsZero() {
		now = time.Now()
	}
	out := make([]*InterceptRule, 0, len(rs.order))
	for _, id := range rs.order {
		if r, ok := rs.items[id]; ok && !r.expired(now) {
			out = append(out, r)
		}
	}
	return out
}

func (rs *ruleStore) get(id string) (*InterceptRule, bool) {
	rs.mu.RLock()
	defer rs.mu.RUnlock()
	r, ok := rs.items[id]
	if !ok || r.expired(time.Now()) {
		return nil, false
	}
	return r, true
}

// createFirst 新建规则并排在现有规则之前（优先级为当前最小值 - 10，无规则时为 10）；
// 取最小值与写入在同一临界区，并发创建不会撞号。
func (rs *ruleStore) createFirst(r *InterceptRule) *InterceptRule {
	defer rs.changed()
	rs.mu.Lock()
	defer rs.mu.Unlock()
	r.Priority = 20
	for _, existing := range rs.items {
		r.Priority = min(r.Priority, existing.Priority)
	}
	r.Priority -= 10
	return rs.createLocked(r)
}

func (rs *ruleStore) create(r *InterceptRule) *InterceptRule {
	defer rs.changed()
	rs.mu.Lock()
	defer rs.mu.Unlock()
	return rs.createLocked(r)
}

// appendAll 按顺序新建规则，排在现有规则之后（优先级从当前最大值起每条加 10），只落盘与通知一次。
func (rs *ruleStore) appendAll(rules []*InterceptRule) []*InterceptRule {
	defer rs.changed()
	rs.mu.Lock()
	defer rs.mu.Unlock()
	base := 0
	for _, existing := range rs.items {
		base = max(base, existing.Priority)
	}
	for i, r := range rules {
		r.Priority = base + 10*(i+1)
		rs.insertLocked(r)
	}
	rs.save()
	rs.scheduleExpiryLocked()
	return rules
}

// createLocked 生成 id 与时间戳并写入，调用方需持有 rs.mu。
func (rs *ruleStore) createLocked(r *InterceptRule) *InterceptRule {
	rs.insertLocked(r)
	rs.save()
	rs.scheduleExpiryLocked()
	return r
}

// insertLocked 是不落盘的 createLocked。
func (rs *ruleStore) insertLocked(r *InterceptRule) {
	now := rs.stampLocked()
	r.ID = "rule-" + flow.NewID()
	r.CreatedAt = now
	r.UpdatedAt = now
	if r.LogicOperator == "" {
		r.LogicOperator = "AND"
	}
	r.setExpiry()
	rs.items[r.ID] = r
	rs.order = append(rs.order, r.ID)
}

// update 整条替换规则。来源与到期时刻是规则的属性，不随界面或 REST 的编辑改变。
func (rs *ruleStore) update(id string, updated *InterceptRule) (*InterceptRule, bool) {
	r, err := rs.modify(id, func(existing *InterceptRule) (*InterceptRule, error) {
		updated.CreatedBy, updated.ExpiresAt = existing.CreatedBy, existing.ExpiresAt
		return updated, nil
	})
	return r, err == nil
}

// modify 在锁内用 edit 的结果替换规则，edit 拿到的是存储里的规则，不能改动它。
// edit 返回错误时不做改动；规则不存在时返回 ErrRuleNotFound。
func (rs *ruleStore) modify(id string, edit func(existing *InterceptRule) (*InterceptRule, error)) (*InterceptRule, error) {
	rs.mu.Lock()
	existing, ok := rs.items[id]
	if !ok || existing.expired(time.Now()) {
		rs.mu.Unlock()
		return nil, ErrRuleNotFound
	}
	updated, err := edit(existing)
	if err != nil {
		rs.mu.Unlock()
		return nil, err
	}
	updated.ID = id
	updated.CreatedAt = existing.CreatedAt
	updated.UpdatedAt = rs.stampLocked()
	updated.setExpiry()
	rs.items[id] = updated
	rs.save()
	rs.scheduleExpiryLocked()
	rs.mu.Unlock()
	rs.changed()
	return updated, nil
}

func (rs *ruleStore) toggle(id string, enabled bool) (*InterceptRule, bool) {
	rs.mu.Lock()
	r, ok := rs.items[id]
	if !ok || r.expired(time.Now()) {
		rs.mu.Unlock()
		return nil, false
	}
	c := *r
	c.Enabled = enabled
	c.UpdatedAt = rs.stampLocked()
	rs.items[id] = &c
	rs.save()
	rs.mu.Unlock()
	rs.changed()
	return &c, true
}

func (rs *ruleStore) delete(id string) {
	rs.remove(id)
}

// remove 删除规则，返回删掉的规则；规则不存在时返回 ErrRuleNotFound。
func (rs *ruleStore) remove(id string) (*InterceptRule, error) {
	rs.mu.Lock()
	r, ok := rs.items[id]
	if !ok || r.expired(time.Now()) {
		rs.mu.Unlock()
		return nil, ErrRuleNotFound
	}
	delete(rs.items, id)
	for i, oid := range rs.order {
		if oid == id {
			rs.order = append(rs.order[:i], rs.order[i+1:]...)
			break
		}
	}
	rs.save()
	rs.scheduleExpiryLocked()
	rs.mu.Unlock()
	rs.changed()
	return r, nil
}
