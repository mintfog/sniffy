// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package pipeline

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mintfog/sniffy/internal/flow"
)

func tempRule(t *testing.T, bm *BreakpointManager, tr TempRule) *BreakRule {
	t.Helper()
	if tr.TTL == 0 {
		tr.TTL = time.Minute
	}
	r, err := bm.AddTempRule(tr)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// TestOnceRuleConcurrentHits once 规则被并发命中时只暂停一个请求。
func TestOnceRuleConcurrentHits(t *testing.T) {
	p := New(nil, nil)
	bm := p.Breakpoints()
	r := tempRule(t, bm, TempRule{URL: "x.com", OnRequest: true, Once: true})
	const n = 32
	var wg sync.WaitGroup
	var passed atomic.Int32
	start := make(chan struct{})
	for range n {
		wg.Go(func() {
			<-start
			p.OnRequest(context.Background(), newReqFlow())
			passed.Add(1)
		})
	}
	close(start)
	deadline := time.Now().Add(3 * time.Second)
	for passed.Load() < n-1 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	list := bm.List()
	if passed.Load() != n-1 || len(list) != 1 || list[0].RuleID != r.ID {
		t.Fatalf("放行 %d 个，暂停 %+v", passed.Load(), list)
	}
	if rules := bm.ListRules(); rules[0].Enabled {
		t.Error("命中后 once 规则应已停用")
	}
	bm.ResumeAll()
	wg.Wait()
}

// TestTempRulesNotPersisted 临时规则不进持久化快照，增删它也不触发落盘。
func TestTempRulesNotPersisted(t *testing.T) {
	bm := NewBreakpointManager(nil)
	var writes atomic.Int32
	var saved []*BreakRule
	bm.SetPersist(func(rs []*BreakRule) error { writes.Add(1); saved = rs; return nil })
	user := bm.AddRule("/user", true, false)
	temp := tempRule(t, bm, TempRule{URL: "/temp", OnRequest: true, Once: true, CreatedBy: "mcp:test"})
	if writes.Load() != 1 {
		t.Fatalf("新增临时规则不应落盘，落盘 %d 次", writes.Load())
	}
	if !bm.ShouldBreakFor("https://x.com/temp", flow.PhaseRequest) || writes.Load() != 1 {
		t.Fatalf("临时 once 规则命中后不应落盘，落盘 %d 次", writes.Load())
	}
	bm.ToggleRule(user.ID, false)
	if len(saved) != 1 || saved[0].ID != user.ID {
		t.Fatalf("快照 %+v", saved)
	}
	if !bm.DeleteRule(temp.ID) || writes.Load() != 2 {
		t.Errorf("删除临时规则不应落盘，落盘 %d 次", writes.Load())
	}
}

// TestTempRuleExpires 临时规则到点后不再命中，随后被删除。
func TestTempRuleExpires(t *testing.T) {
	bm := NewBreakpointManager(nil)
	r := tempRule(t, bm, TempRule{URL: "/temp", OnRequest: true, TTL: 50 * time.Millisecond})
	if !bm.ShouldBreakFor("https://x.com/temp", flow.PhaseRequest) {
		t.Fatal("到期前应命中")
	}
	bm.mu.Lock()
	bm.rules[0].ExpiresAt = time.Now().Add(-time.Millisecond)
	bm.mu.Unlock()
	if bm.ShouldBreakFor("https://x.com/temp", flow.PhaseRequest) {
		t.Error("过期的规则不应命中")
	}
	deadline := time.Now().Add(3 * time.Second)
	for len(bm.ListRules()) > 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if rules := bm.ListRules(); len(rules) != 0 {
		t.Errorf("规则 %s 到期后应删除: %+v", r.ID, rules)
	}
	if _, err := bm.AddTempRule(TempRule{URL: "/x"}); err != ErrInvalidTTL {
		t.Errorf("没给 TTL: %v", err)
	}
	if _, err := bm.AddTempRule(TempRule{URL: "/x", Match: "regex", TTL: time.Second}); err != ErrInvalidBreakMatch {
		t.Errorf("非法匹配模式: %v", err)
	}
}

// TestPauseRecordsRuleID 暂停条目与断点事件记下命中的规则；全局开关命中时为空。
func TestPauseRecordsRuleID(t *testing.T) {
	sink := &eventSink{}
	p := New(sink.emit, nil)
	bm := p.Breakpoints()
	r := tempRule(t, bm, TempRule{URL: "x.com", OnResponse: true})
	f := newRespFlow()
	done := make(chan struct{})
	go func() { p.OnResponse(context.Background(), f); close(done) }()
	waitPaused(t, bm, f.ID)
	if got := bm.List()[0].RuleID; got != r.ID {
		t.Errorf("暂停条目的规则 %q", got)
	}
	sink.waitTypes(t, "breakpoint_hit")
	if hit := sink.snapshot()[0].payload.(*BreakpointFlow); hit.RuleID != r.ID {
		t.Errorf("事件里的规则 %q", hit.RuleID)
	}
	if err := bm.Resume(f.ID, nil); err != nil {
		t.Fatal(err)
	}
	<-done

	bm.DeleteRule(r.ID)
	bm.SetGlobalBreak(false, true)
	g := newRespFlow()
	go p.OnResponse(context.Background(), g)
	waitPaused(t, bm, g.ID)
	if got := bm.List()[0].RuleID; got != "" {
		t.Errorf("全局开关的暂停不应带规则: %q", got)
	}
	bm.ResumeAll()
}

// TestOnceRuleSurvivesFullQueue 暂停名额用满时放行的 flow 不算用掉 once 规则。
func TestOnceRuleSurvivesFullQueue(t *testing.T) {
	p := New(nil, nil)
	bm := p.Breakpoints()
	bm.maxOpen = 0
	r := tempRule(t, bm, TempRule{URL: "x.com", OnResponse: true, Once: true})
	if d := p.OnResponse(context.Background(), newRespFlow()); d.Kind == flow.Abort {
		t.Fatalf("名额用满时应放行: %+v", d)
	}
	if got, ok := bm.RuleByID(r.ID); !ok || !got.Enabled {
		t.Errorf("没暂停成时 once 规则应仍启用: %+v", got)
	}
}

// TestDeleteTempRuleStopsTimer 提前删除临时规则时停掉它的到期计时器。
func TestDeleteTempRuleStopsTimer(t *testing.T) {
	bm := NewBreakpointManager(nil)
	r := tempRule(t, bm, TempRule{URL: "/temp", OnRequest: true})
	bm.mu.Lock()
	timer := bm.rules[0].expiry
	bm.mu.Unlock()
	if !bm.DeleteRule(r.ID) {
		t.Fatal("应删除")
	}
	if timer.Stop() {
		t.Error("删除后计时器应已停掉")
	}
	if _, ok := bm.RuleByID(r.ID); ok {
		t.Error("删除后不应再找到")
	}
}
