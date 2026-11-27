// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"strings"
	"sync"
	"time"
	"unicode"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mintfog/sniffy/internal/service"
)

// auditCapacity 是内存里保留的审计条目数，供设置页的「MCP 活动」列表展示。
const auditCapacity = 500

// maxAuditArgsChars 是审计里参数摘要的长度上限。
const maxAuditArgsChars = 600

// 审计条目的结果。
const (
	AuditOK       = "ok"
	AuditError    = "error"
	AuditDeclined = "declined"
)

// AuditEntry 是修改档与发请求档的一次调用。
type AuditEntry struct {
	Time          time.Time `json:"time"`
	Client        string    `json:"client"`
	ClientVersion string    `json:"clientVersion,omitempty"`
	// Transport 是 socket 或 http；经 socket 连接时 PID 是对端进程。
	Transport string `json:"transport"`
	PID       int    `json:"pid,omitempty"`
	Tool      string `json:"tool"`
	// Args 是脱敏后的参数摘要。
	Args    string   `json:"args"`
	Result  string   `json:"result"`
	Error   string   `json:"error,omitempty"`
	Objects []string `json:"objects,omitempty"`
}

// auditLog 是最近的审计条目，旧的先被挤掉。
type auditLog struct {
	mu       sync.Mutex
	entries  []AuditEntry
	next     int
	onRecord func()
}

func (a *auditLog) record(e AuditEntry) {
	a.mu.Lock()
	if len(a.entries) < auditCapacity {
		a.entries = append(a.entries, e)
	} else {
		a.entries[a.next] = e
		a.next = (a.next + 1) % auditCapacity
	}
	notify := a.onRecord
	a.mu.Unlock()
	log.Printf("MCP 审计：%s %s 经 %s 调用 %s，结果 %s%s，对象 %s，参数 %s",
		e.Client, e.ClientVersion, e.Transport, e.Tool, e.Result, prefixed("：", e.Error), orNone(e.Objects), e.Args)
	if notify != nil {
		notify()
	}
}

// list 返回审计条目，最新的在前。
func (a *auditLog) list() []AuditEntry {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]AuditEntry, 0, len(a.entries))
	for i := len(a.entries) - 1; i >= 0; i-- {
		out = append(out, a.entries[(a.next+i)%len(a.entries)])
	}
	return out
}

func (a *auditLog) setOnRecord(fn func()) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.onRecord = fn
}

func prefixed(prefix, s string) string {
	if s == "" {
		return ""
	}
	return prefix + s
}

func orNone(ids []string) string {
	if len(ids) == 0 {
		return "无"
	}
	return strings.Join(ids, ", ")
}

// Activity 返回最近的审计条目，最新的在前。
func (s *Server) Activity() []AuditEntry { return s.audit.list() }

// auditKey 是 context 里记录本次调用涉及的对象的键。
type auditKey struct{}

type auditObjects struct{ ids []string }

// noteObject 把创建或改动的对象记进本次调用的审计。
func noteObject(ctx context.Context, id string) {
	if objs, ok := ctx.Value(auditKey{}).(*auditObjects); ok && id != "" {
		objs.ids = append(objs.ids, id)
	}
}

// auditSummarizer 由需要专门脱敏的参数实现，例如规则里的头值要按头名脱敏。
type auditSummarizer interface {
	auditSummary(r *service.AgentRedactor) string
}

// defineAudited 注册一个每次调用都记审计的工具。问用户确认的那一轮不记，用户答复后的那一轮记结果。
func defineAudited[In, Out any](s *Server, t tier, tool *sdk.Tool, h sdk.ToolHandlerFor[In, Out]) toolDef {
	return defineTool(t, tool, func(ctx context.Context, req *sdk.CallToolRequest, in In) (*sdk.CallToolResult, Out, error) {
		objs := &auditObjects{}
		res, out, err := h(context.WithValue(ctx, auditKey{}, objs), req, in)
		if res != nil && res.InputRequests != nil {
			return res, out, err
		}
		e := s.auditEntry(req, tool.Name, in)
		e.Objects = objs.ids
		e.Result, e.Error = auditResult(res, err)
		s.audit.record(e)
		return res, out, err
	})
}

func (s *Server) auditEntry(req *sdk.CallToolRequest, toolName string, in any) AuditEntry {
	e := AuditEntry{Time: time.Now(), Client: "unknown", Transport: "http", Tool: toolName, Args: auditArgs(in)}
	if req == nil {
		return e
	}
	if info := req.ClientInfo(); info != nil {
		e.Client, e.ClientVersion = clientLabel(info.Name), clientLabel(info.Version)
	}
	if pid, ok := s.peers.Load(req.Session); ok {
		e.Transport, e.PID = "socket", pid.(int)
	}
	return e
}

func auditResult(res *sdk.CallToolResult, err error) (result, detail string) {
	switch {
	case errors.Is(err, errDeclined):
		return AuditDeclined, ""
	case err != nil:
		return AuditError, truncate(err.Error(), maxFieldChars)
	case res != nil && res.IsError:
		return AuditError, ""
	}
	return AuditOK, ""
}

// auditArgs 是脱敏、截短后的参数。没有专门摘要的参数按 JSON 字段名脱敏。
func auditArgs(in any) string {
	r := service.NewAgentRedactor(nil, false)
	if s, ok := in.(auditSummarizer); ok {
		return truncate(s.auditSummary(r), maxAuditArgsChars)
	}
	b, err := json.Marshal(in)
	if err != nil {
		return ""
	}
	text, ok := r.WSText(string(b))
	if !ok {
		return ""
	}
	return truncate(text, maxAuditArgsChars)
}

// clientLabel 整理客户端自报的名称或版本：去掉控制字符，限制长度。它会写进规则的来源与日志。
func clientLabel(s string) string {
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s))
	if s == "" {
		return "unknown"
	}
	return truncate(s, 64)
}

// createdBy 是本次调用创建的对象的来源，形如 mcp:Claude Code。
func createdBy(req *sdk.CallToolRequest) string {
	name := "unknown"
	if req != nil {
		if info := req.ClientInfo(); info != nil {
			name = clientLabel(info.Name)
		}
	}
	return service.AgentSourcePrefix + name
}
