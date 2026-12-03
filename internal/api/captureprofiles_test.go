// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package api

import (
	"net/http"
	"slices"
	"testing"

	"github.com/mintfog/sniffy/internal/service"
)

func TestCaptureProfilesAPI(t *testing.T) {
	t.Parallel()
	s, mux := newTestServer(t)

	rec := do(t, mux, http.MethodPost, "/api/capture-profiles", `{"id":"forged","name":"工作","hosts":["Example.COM"]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("新建：%d %s", rec.Code, rec.Body.String())
	}
	var created service.CaptureProfile
	decodeEnvelope(t, rec).into(t, &created)
	if created.ID == "forged" || created.ID == "" || !slices.Equal(created.Hosts, []string{"example.com"}) {
		t.Fatalf("新建结果 %+v：ID 应由服务端生成，主机应已规整", created)
	}

	for _, tc := range []struct {
		method, path, body string
		status             int
	}{
		{http.MethodPost, "/api/capture-profiles", `{"name":"工作"}`, http.StatusBadRequest},
		{http.MethodPost, "/api/capture-profiles", `not json`, http.StatusBadRequest},
		{http.MethodPut, "/api/capture-profiles/all", `{"name":"x"}`, http.StatusForbidden},
		{http.MethodDelete, "/api/capture-profiles/all", ``, http.StatusForbidden},
		{http.MethodPut, "/api/capture-profiles/nope", `{"name":"x"}`, http.StatusNotFound},
		{http.MethodGet, "/api/capture-profiles/nope", ``, http.StatusNotFound},
		{http.MethodDelete, "/api/capture-profiles/" + created.ID + "/extra", ``, http.StatusNotFound},
		{http.MethodPut, "/api/capture-profiles/active", `{"id":"nope"}`, http.StatusNotFound},
		{http.MethodPut, "/api/capture-profiles/active", `{}`, http.StatusBadRequest},
		{http.MethodPost, "/api/capture-profiles/active", `{"id":"all"}`, http.StatusMethodNotAllowed},
		{http.MethodDelete, "/api/capture-profiles", ``, http.StatusMethodNotAllowed},
		{http.MethodPost, "/api/capture-profiles/" + created.ID, `{"name":"x"}`, http.StatusMethodNotAllowed},
	} {
		if rec := do(t, mux, tc.method, tc.path, tc.body); rec.Code != tc.status {
			t.Errorf("%s %s = %d，期望 %d：%s", tc.method, tc.path, rec.Code, tc.status, rec.Body.String())
		}
	}

	rec = do(t, mux, http.MethodPut, "/api/capture-profiles/active", `{"id":"`+created.ID+`"}`)
	if rec.Code != http.StatusOK || s.svc.ActiveCaptureProfile().ID != created.ID {
		t.Fatalf("切换：%d %s", rec.Code, rec.Body.String())
	}
	rec = do(t, mux, http.MethodPut, "/api/capture-profiles/"+created.ID, `{"name":"工作","appMode":"include","apps":["chrome"]}`)
	if rec.Code != http.StatusOK || s.svc.ActiveCaptureProfile().AppMode != "include" {
		t.Fatalf("修改：%d %s", rec.Code, rec.Body.String())
	}
	var list service.CaptureProfiles
	decodeEnvelope(t, do(t, mux, http.MethodGet, "/api/capture-profiles", "")).into(t, &list)
	if list.Active != created.ID || len(list.Profiles) != 2 || list.Profiles[0].ID != service.AllCaptureProfileID {
		t.Fatalf("列表 %+v", list)
	}
	if rec := do(t, mux, http.MethodDelete, "/api/capture-profiles/"+created.ID, ""); rec.Code != http.StatusOK || !s.svc.ActiveCaptureProfile().Builtin() {
		t.Fatalf("删除：%d %s", rec.Code, rec.Body.String())
	}
}
