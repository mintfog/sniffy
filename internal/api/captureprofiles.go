// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/mintfog/sniffy/internal/service"
)

// handleCaptureProfiles 列出（GET）或新建（POST）抓取范围方案。
func (s *Server) handleCaptureProfiles(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		ok(w, s.svc.CaptureProfiles())
	case http.MethodPost:
		var p service.CaptureProfile
		if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
			fail(w, http.StatusBadRequest, "invalid json")
			return
		}
		p.ID = ""
		saved, err := s.svc.SaveCaptureProfile(p)
		if err != nil {
			failCaptureProfile(w, err)
			return
		}
		ok(w, saved)
	default:
		failMethodNotAllowed(w, http.MethodGet, http.MethodHead, http.MethodPost)
	}
}

// handleCaptureProfile 处理 /api/capture-profiles/{id}（GET / PUT 修改 / DELETE）与
// /api/capture-profiles/active（GET 当前方案 / PUT {"id": …} 切换）。
func (s *Server) handleCaptureProfile(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/api/capture-profiles/")
	if id == "" || strings.Contains(id, "/") {
		fail(w, http.StatusNotFound, "unknown capture profile path")
		return
	}
	if id == "active" {
		s.handleActiveCaptureProfile(w, r)
		return
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		for _, p := range s.svc.CaptureProfiles().Profiles {
			if p.ID == id {
				ok(w, p)
				return
			}
		}
		fail(w, http.StatusNotFound, service.ErrCaptureProfileNotFound.Error())
	case http.MethodPut:
		var p service.CaptureProfile
		if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
			fail(w, http.StatusBadRequest, "invalid json")
			return
		}
		p.ID = id
		saved, err := s.svc.SaveCaptureProfile(p)
		if err != nil {
			failCaptureProfile(w, err)
			return
		}
		ok(w, saved)
	case http.MethodDelete:
		if err := s.svc.DeleteCaptureProfile(id); err != nil {
			failCaptureProfile(w, err)
			return
		}
		ok(w, nil)
	default:
		failMethodNotAllowed(w, http.MethodGet, http.MethodHead, http.MethodPut, http.MethodDelete)
	}
}

func (s *Server) handleActiveCaptureProfile(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		ok(w, s.svc.ActiveCaptureProfile())
	case http.MethodPut:
		var body struct {
			ID string `json:"id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.ID == "" {
			fail(w, http.StatusBadRequest, "invalid json: want {\"id\": \"…\"}")
			return
		}
		active, err := s.svc.SetActiveCaptureProfile(body.ID)
		if err != nil {
			failCaptureProfile(w, err)
			return
		}
		ok(w, active)
	default:
		failMethodNotAllowed(w, http.MethodGet, http.MethodHead, http.MethodPut)
	}
}

func failCaptureProfile(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, service.ErrCaptureProfileNotFound):
		fail(w, http.StatusNotFound, err.Error())
	case errors.Is(err, service.ErrCaptureProfileBuiltin):
		fail(w, http.StatusForbidden, err.Error())
	default:
		fail(w, http.StatusBadRequest, err.Error())
	}
}
