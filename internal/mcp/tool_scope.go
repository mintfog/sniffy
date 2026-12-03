// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package mcp

import (
	"context"
	"errors"
	"fmt"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mintfog/sniffy/internal/service"
)

type setCaptureProfileInput struct {
	Profile string `json:"profile" jsonschema:"the id or name of a capture scope profile listed by get_status; all is the built-in profile without limits"`
}

type captureProfileOutput struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Summary string `json:"summary"`
}

var setCaptureProfileTool = &sdk.Tool{
	Name:  "set_capture_profile",
	Title: "Switch the capture scope",
	Description: "Switch Sniffy to another capture scope profile. A profile limits which apps and hosts are captured; " +
		"traffic outside it passes through without being decrypted, recorded or touched by rules and plugins. " +
		"Only new connections follow the switch. get_status lists the profiles. Profiles are created and edited by the user in Sniffy. " +
		"The user is always asked to confirm, and nothing is switched when the client can't ask.",
	InputSchema: mustSchema[setCaptureProfileInput](),
	Annotations: &sdk.ToolAnnotations{DestructiveHint: new(true), IdempotentHint: true, OpenWorldHint: new(false)},
}

func (s *Server) setCaptureProfile(ctx context.Context, req *sdk.CallToolRequest, in setCaptureProfileInput) (*sdk.CallToolResult, captureProfileOutput, error) {
	p, ok := findCaptureProfile(s.svc.CaptureProfiles(), in.Profile)
	if !ok {
		return nil, captureProfileOutput{}, fmt.Errorf("no capture scope profile has the id or name %q; get_status lists them", truncate(in.Profile, maxFieldChars))
	}
	msg := fmt.Sprintf("Switch Sniffy's capture scope to %q (%s)? Traffic outside it won't be recorded.", profileName(p), captureProfileSummary(p))
	ask, err := confirmRequired(req, msg, errors.New("switching the capture scope needs the user's confirmation, which this client can't show; "+
		"nothing was switched. Ask the user to switch it in Sniffy"))
	if ask != nil || err != nil {
		return ask, captureProfileOutput{}, err
	}
	active, err := s.svc.SetActiveCaptureProfile(p.ID)
	if err != nil {
		return nil, captureProfileOutput{}, err
	}
	noteObject(ctx, active.ID)
	return nil, captureProfileOutput{ID: active.ID, Name: profileName(active), Summary: captureProfileSummary(active)}, nil
}

// findCaptureProfile 按 ID 或名称（不区分大小写）找方案，all 是内置方案。
func findCaptureProfile(all service.CaptureProfiles, key string) (service.CaptureProfile, bool) {
	key = strings.TrimSpace(key)
	for _, p := range all.Profiles {
		if p.ID == key {
			return p, true
		}
	}
	for _, p := range all.Profiles {
		if !p.Builtin() && strings.EqualFold(p.Name, key) {
			return p, true
		}
	}
	return service.CaptureProfile{}, false
}

func profileName(p service.CaptureProfile) string {
	if p.Builtin() {
		return "all"
	}
	return truncate(p.Name, maxFieldChars)
}

// captureProfileSummary 用一句话说明方案的范围，名单长时只列前几项。
func captureProfileSummary(p service.CaptureProfile) string {
	var parts []string
	switch p.AppMode {
	case "include":
		parts = append(parts, "only apps "+listHead(p.Apps))
	case "exclude":
		parts = append(parts, "all apps except "+listHead(p.Apps))
	}
	if len(p.Hosts) > 0 {
		parts = append(parts, "only hosts "+listHead(p.Hosts))
	}
	if len(parts) == 0 {
		return "everything"
	}
	return strings.Join(parts, "; ")
}

func listHead(items []string) string {
	const shown = 5
	if len(items) == 0 {
		return "(none)"
	}
	head := make([]string, 0, shown)
	for _, it := range items[:min(len(items), shown)] {
		head = append(head, truncate(it, maxFieldChars))
	}
	text := strings.Join(head, ", ")
	if len(items) > shown {
		text += fmt.Sprintf(" and %d more", len(items)-shown)
	}
	return text
}

// captureScopeState 是 get_status 里抓取范围的一行：当前方案与可切换的其它方案。
func (s *Server) captureScopeState() string {
	all := s.svc.CaptureProfiles()
	var active service.CaptureProfile
	var others []string
	for _, p := range all.Profiles {
		if p.ID == all.Active {
			active = p
			continue
		}
		others = append(others, fmt.Sprintf("%q", profileName(p)))
	}
	line := fmt.Sprintf("capture scope: %q, %s", profileName(active), captureProfileSummary(active))
	if !active.Unrestricted() {
		line += "; traffic outside it passes through unrecorded"
	}
	if len(others) > 0 {
		line += "; other profiles: " + strings.Join(others, ", ")
	}
	return line
}
