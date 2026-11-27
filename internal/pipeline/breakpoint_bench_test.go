// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package pipeline

import (
	"fmt"
	"testing"

	"github.com/mintfog/sniffy/internal/flow"
)

// BenchmarkShouldBreakFor 是每请求每阶段都要走的规则匹配：20 条规则都不命中，是最常见的情形。
func BenchmarkShouldBreakFor(b *testing.B) {
	bm := NewBreakpointManager(nil)
	for i := range 20 {
		switch i % 3 {
		case 0:
			bm.AddRule(fmt.Sprintf("https://api%d.example.com/*", i), true, false)
		case 1:
			_, _ = bm.AddRuleWithMatch(fmt.Sprintf("https://host%d.example.com/v1/items", i), BreakMatchPath, true, true, true)
		default:
			bm.AddRule(fmt.Sprintf("/never/%d", i), true, true)
		}
	}
	url := "https://www.example.org/api/v2/users/42?page=3"
	b.ReportAllocs()
	for b.Loop() {
		if bm.ShouldBreakFor(url, flow.PhaseRequest) {
			b.Fatal("不应命中")
		}
	}
}
