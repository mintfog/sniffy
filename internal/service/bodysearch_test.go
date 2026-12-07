// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package service

import (
	"errors"
	"net/http"
	"slices"
	"testing"

	"github.com/mintfog/sniffy/internal/flow"
)

func TestSearchSessionBodiesPendingUsesSnapshot(t *testing.T) {
	svc := newTestService(t)
	f := newFlow("进行中", withRequestBody([]byte("token=req")))
	svc.RecordFlowStarted(f)
	// 转发 goroutine 之后写进 Flow 的内容不在已发布的快照里，搜索不能读到它。
	f.Request.Body = []byte("token=changed")
	f.Response = &flow.Response{Status: http.StatusOK, Body: []byte("token=res")}

	search := func(side, value string) []string {
		t.Helper()
		hits, err := svc.SearchSessionBodies(BodySearch{Side: side, Op: "contains", Value: value, IDs: []string{f.ID, "不存在"}})
		if err != nil {
			t.Fatalf("SearchSessionBodies(%s, %q): %v", side, value, err)
		}
		return hits
	}
	if got := search(BodySideRequest, "token=req"); !slices.Equal(got, []string{f.ID}) {
		t.Errorf("进行中的请求体命中 = %v", got)
	}
	if got := search(BodySideRequest, "changed"); len(got) != 0 {
		t.Errorf("读到了快照之后的请求体: %v", got)
	}
	if got := search(BodySideResponse, "token"); len(got) != 0 {
		t.Errorf("进行中的响应体不应参与: %v", got)
	}

	svc.RecordFlowCompleted(f)
	if got := search(BodySideResponse, "TOKEN=RES"); !slices.Equal(got, []string{f.ID}) {
		t.Errorf("完成后的响应体命中 = %v", got)
	}
}

func TestSearchSessionBodiesRejectsInvalidQuery(t *testing.T) {
	svc := newTestService(t)
	for _, q := range []BodySearch{
		{Side: "headers", Op: "contains", Value: "x"},
		{Side: BodySideRequest, Op: "fuzzy", Value: "x"},
		{Side: BodySideResponse, Op: "regex", Value: "("},
	} {
		var qe *QueryError
		if _, err := svc.SearchSessionBodies(q); !errors.As(err, &qe) {
			t.Errorf("SearchSessionBodies(%+v) err = %v, want QueryError", q, err)
		}
	}
}
