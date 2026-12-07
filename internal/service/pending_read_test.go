// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package service

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"testing"

	"github.com/mintfog/sniffy/internal/flow"
)

func exportEntry(t *testing.T, svc *Service, id string) HAREntry {
	t.Helper()
	var out bytes.Buffer
	if _, err := svc.WriteSessionArchive(context.Background(), &out, []string{id}, fullBodies); err != nil {
		t.Fatal(err)
	}
	var archive HARArchive
	if err := json.Unmarshal(out.Bytes(), &archive); err != nil {
		t.Fatal(err)
	}
	if len(archive.Log.Entries) != 1 {
		t.Fatalf("HAR 条目数 = %d", len(archive.Log.Entries))
	}
	return archive.Log.Entries[0]
}

func headerValue(pairs [][2]string, name string) string {
	if i := slices.IndexFunc(pairs, func(p [2]string) bool { return p[0] == name }); i >= 0 {
		return pairs[i][1]
	}
	return ""
}

// TestPendingSessionReadsPublishedRequest 进行中的会话按发布时的请求读取，响应在结束前不可读。
func TestPendingSessionReadsPublishedRequest(t *testing.T) {
	t.Parallel()
	svc := newTestService(t)
	f := newFlow("live", withRequest(http.MethodPost, fixtureURL), withRequestHeader("X-Rule", "before"), withRequestBody([]byte("hello")))
	svc.RecordFlowStarted(f)

	// 转发 goroutine 在发布之后原地改写头部、收到响应。
	f.Request.Header["X-Rule"] = []string{"after"}
	f.Request.Body = []byte("rewritten")
	f.Response = &flow.Response{Status: http.StatusOK, Header: map[string][]string{"Content-Type": {"text/plain"}}, Body: []byte("partial")}
	f.Error = "仍在改写"

	seed, ok := svc.ComposeSeed("live")
	if !ok || headerValue(seed.Headers, "X-Rule") != "before" || seed.Body != "hello" || seed.Method != http.MethodPost {
		t.Fatalf("构造器蓝本应取发布时的请求: %+v", seed)
	}
	if basis, ok := svc.ComposeHeaderBasis("live"); !ok || headerValue(basis, "X-Rule") != "before" {
		t.Fatalf("头部蓝本应取发布时的请求: %v", basis)
	}
	if src, ok := svc.MessageBodySource("live", "request"); !ok || string(src.Data) != "hello" {
		t.Fatalf("请求正文应可读: %+v", src)
	}
	if detail, _ := svc.Session("live"); detail.Request.Body != "hello" {
		t.Fatalf("详情应取发布时的请求正文: %q", detail.Request.Body)
	}
	if _, ok := svc.MessageBody("live", "response"); ok {
		t.Error("进行中的会话不应读到响应正文")
	}
	if _, ok := svc.MessageBodySource("live", "response"); ok {
		t.Error("进行中的会话不应另存响应正文")
	}
	if _, _, ok := svc.MessageRawBody("live", "response"); ok {
		t.Error("进行中的会话不应读到响应原始字节")
	}

	entry := exportEntry(t, svc, "live")
	if entry.Response.Status != 0 || entry.Time != 0 || entry.Error != "" {
		t.Fatalf("进行中的会话应只导出请求: status=%d time=%v error=%q", entry.Response.Status, entry.Time, entry.Error)
	}
	if entry.Request.PostData == nil || *entry.Request.PostData.Text != "hello" {
		t.Fatalf("请求正文缺失: %+v", entry.Request.PostData)
	}
	if i := slices.IndexFunc(entry.Request.Headers, func(p HARPair) bool { return p.Name == "X-Rule" }); i < 0 || entry.Request.Headers[i].Value != "before" {
		t.Fatalf("HAR 请求头应取发布时的请求: %+v", entry.Request.Headers)
	}
	if dto, ok := svc.SessionWithBodyPreviews("live", false, true); !ok || dto.Request.Headers["X-Rule"] != "before" || dto.Request.Body != "" || dto.Response != nil || dto.Error != "" {
		t.Fatalf("JSON 导出应取发布的快照且按要求省去请求正文: %+v", dto)
	}
	if meta, ok := svc.SessionMetadata("live"); !ok || meta.Method != http.MethodPost || meta.HasResponse {
		t.Fatalf("导出筛选的索引应取发布的快照: %+v", meta)
	}

	// 流式响应头到达时重新发布，读到的是改写后的请求。
	svc.RecordFlowResponseHeaders(f)
	if seed, _ := svc.ComposeSeed("live"); headerValue(seed.Headers, "X-Rule") != "after" || seed.Body != "rewritten" {
		t.Fatalf("重新发布后应取改写后的请求: %+v", seed)
	}
	if detail, _ := svc.Session("live"); detail.Request.Body != "rewritten" {
		t.Fatalf("重新发布后详情应取改写后的请求正文: %q", detail.Request.Body)
	}
	if hits, err := svc.SearchSessionBodies(BodySearch{Side: BodySideRequest, Op: "contains", Value: "rewritten", IDs: []string{"live"}}); err != nil || len(hits) != 1 {
		t.Fatalf("重新发布后正文搜索应命中改写后的请求正文: %v %v", hits, err)
	}
	if meta, _ := svc.SessionMetadata("live"); meta.HasResponse {
		t.Fatalf("响应头已到但会话未结束，索引仍应按尚无响应处理: %+v", meta)
	}

	f.State, f.Error = flow.StateCompleted, ""
	svc.RecordFlowCompleted(f)
	if src, ok := svc.MessageBodySource("live", "response"); !ok || string(src.Data) != "partial" {
		t.Fatalf("结束后应可读响应正文: %+v", src)
	}
	if entry := exportEntry(t, svc, "live"); entry.Response.Status != http.StatusOK {
		t.Fatalf("结束后应导出响应: %+v", entry.Response)
	}
	if meta, _ := svc.SessionMetadata("live"); !meta.HasResponse || meta.StatusCode != http.StatusOK {
		t.Fatalf("结束后索引应带响应状态: %+v", meta)
	}
}

// TestPendingSessionReadsDoNotRace 转发 goroutine 原地改写进行中的会话时，各读取入口只读发布的状态。
// 须在 -race 下运行才能暴露数据竞争；未加 -race 时，并发遍历被改写的头部 map 仍可能让运行时直接退出。
func TestPendingSessionReadsDoNotRace(t *testing.T) {
	t.Parallel()
	svc := newTestService(t)
	f := newFlow("racing", withRequestHeader("X-Rule", "0"), withRequestBody([]byte("body")))
	svc.RecordFlowStarted(f)

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		f.Response = &flow.Response{Status: http.StatusOK, Header: map[string][]string{}}
		for i := range 2000 {
			v := strconv.Itoa(i)
			f.Request.Header["X-Rule"] = []string{v}
			f.Request.Body = []byte(v)
			f.Response.Header["X-Res"] = []string{v}
			f.Metadata["stream"] = v
			f.Error = v
			f.State = flow.StateAwaitingResponse
			f.Timing.DurationMs = int64(i)
			f.Timing.TTFBMs = int64(i)
		}
	}()
	for range 200 {
		svc.Session("racing")
		svc.SessionWithBodyPreviews("racing", false, true)
		svc.SessionMetadata("racing")
		svc.ComposeSeed("racing")
		svc.ComposeHeaderBasis("racing")
		svc.SessionRequest("racing")
		svc.MessageBody("racing", "request")
		svc.MessageBody("racing", "response")
		svc.MessageRawBody("racing", "request")
		svc.MessageBodySource("racing", "request")
		svc.MessageBodyInfo("racing", "response")
		if _, err := svc.SearchSessionBodies(BodySearch{Side: BodySideRequest, Op: "contains", Value: "1", IDs: []string{"racing"}}); err != nil {
			t.Fatal(err)
		}
		if _, err := svc.WriteSessionArchive(context.Background(), &bytes.Buffer{}, []string{"racing"}, fullBodies); err != nil {
			t.Fatal(err)
		}
	}
	wg.Wait()
}
