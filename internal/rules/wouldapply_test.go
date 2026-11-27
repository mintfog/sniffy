// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package rules

import (
	"testing"

	"github.com/mintfog/sniffy/internal/flow"
	"github.com/mintfog/sniffy/internal/service"
)

// TestWouldApply 请求阶段看不到响应，按响应字段写的条件只在响应阶段命中；只有对应阶段的动作才算生效。
func TestWouldApply(t *testing.T) {
	f := &flow.Flow{
		Request:  &flow.Request{Method: "GET", URL: "https://a.test/x", Host: "a.test", Path: "/x", Header: map[string][]string{}},
		Response: &flow.Response{Status: 500, Header: map[string][]string{}},
	}
	status := service.InterceptCondition{Type: "response_status", Operator: "equals", Value: "500"}
	host := service.InterceptCondition{Type: "url_host", Operator: "equals", Value: "a.test"}
	block := service.InterceptAction{Type: "block", Enabled: true}
	setStatus := service.InterceptAction{Type: "modify_status", Enabled: true, Parameters: map[string]any{"statusCode": 200}}
	cases := []struct {
		name     string
		cond     service.InterceptCondition
		actions  []service.InterceptAction
		req, res bool
	}{
		{"请求动作按请求字段", host, []service.InterceptAction{block}, true, false},
		{"请求动作按响应字段", status, []service.InterceptAction{block}, false, false},
		{"响应动作按响应字段", status, []service.InterceptAction{setStatus}, false, true},
		{"两种动作", host, []service.InterceptAction{block, setStatus}, true, true},
	}
	for _, c := range cases {
		r := &service.InterceptRule{Enabled: true, Conditions: []service.InterceptCondition{c.cond}, Actions: c.actions}
		if req, res := WouldApply(r, f); req != c.req || res != c.res {
			t.Errorf("%s: 请求 %v 响应 %v", c.name, req, res)
		}
	}
	pending := &flow.Flow{Request: f.Request}
	r := &service.InterceptRule{Conditions: []service.InterceptCondition{host}, Actions: []service.InterceptAction{setStatus}}
	if _, res := WouldApply(r, pending); res {
		t.Error("没有响应时响应阶段不应命中")
	}

	// 会话里存的是被改写后的请求，请求阶段按进入规则引擎时的方法、主机与路径匹配。
	redirected := flow.New(flow.ProtoHTTPS)
	redirected.Request = &flow.Request{Method: "GET", URL: "https://a.test/x", Host: "a.test", Path: "/x"}
	redirected.SetRuleInput(redirected.Request)
	redirected.Request = &flow.Request{Method: "GET", URL: "http://localhost/x", Host: "localhost", Path: "/x"}
	r = &service.InterceptRule{Conditions: []service.InterceptCondition{host}, Actions: []service.InterceptAction{block}}
	if req, _ := WouldApply(r, redirected); !req {
		t.Error("应按进入规则引擎时的主机匹配")
	}
}
