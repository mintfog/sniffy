// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package mcp

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mintfog/sniffy/internal/service"
)

var errNoExportDir = errors.New("exporting files is not available in this Sniffy")

type setRecordingInput struct {
	Recording bool `json:"recording" jsonschema:"true records new traffic, false stops recording it"`
}

type setRecordingOutput struct {
	Recording bool `json:"recording"`
	// Changed 为假表示开关本来就是这个状态。
	Changed bool `json:"changed"`
}

type clearSessionsOutput struct {
	HTTP      int `json:"http"`
	WebSocket int `json:"websocket"`
	Stream    int `json:"stream"`
}

type exportHARInput struct {
	IDs []string `json:"ids,omitempty" jsonschema:"HTTP or WebSocket session ids to export, in this order; leave out to export every session matching the filters, oldest first"`
	filterInput
	Reveal bool `json:"reveal,omitempty" jsonschema:"write credentials unredacted; works only when the user has allowed it in Sniffy"`
}

type exportHAROutput struct {
	Path     string `json:"path"`
	Sessions int    `json:"sessions"`
	// Redacted 是替换掉的凭据个数，Unparsed 是没法按字段脱敏而整段省略的正文个数。
	Redacted int `json:"redacted"`
	Unparsed int `json:"unparsed,omitempty"`
}

var setRecordingTool = &sdk.Tool{
	Name:  "set_recording",
	Title: "Turn recording on or off",
	Description: "Turn recording of new traffic on or off, the same switch as in Sniffy's toolbar. While it is off, traffic still passes through Sniffy " +
		"and rules, plugins and breakpoints still apply, but new sessions are not recorded; requests from send_request are recorded either way.",
	InputSchema: mustSchema[setRecordingInput](),
	Annotations: &sdk.ToolAnnotations{DestructiveHint: new(false), IdempotentHint: true, OpenWorldHint: new(false)},
}

var clearSessionsTool = &sdk.Tool{
	Name:        "clear_sessions",
	Title:       "Clear captured sessions",
	Description: "Delete every captured HTTP, WebSocket and stream session from Sniffy, after the user confirms when the client supports it. This can't be undone; export_har keeps a copy first.",
	InputSchema: mustSchema[struct{}](),
	Annotations: &sdk.ToolAnnotations{DestructiveHint: new(true), IdempotentHint: true, OpenWorldHint: new(false)},
}

var exportHARTool = &sdk.Tool{
	Name:  "export_har",
	Title: "Export sessions to a HAR file",
	Description: "Write sessions to a new HAR 1.2 file in a Sniffy folder, usually under the user's Downloads folder, and return its path. " +
		"Give ids, or filters like search_sessions (kind http or websocket) to export everything that matches. " +
		"Credentials are redacted the same way as in Sniffy's own export unless reveal is set and the user has allowed it.",
	InputSchema: exportHARSchema(),
	Annotations: &sdk.ToolAnnotations{DestructiveHint: new(false), OpenWorldHint: new(false)},
}

func exportHARSchema() *jsonschema.Schema {
	sch := mustSchema[exportHARInput]()
	setFilterSchema(sch)
	setEnum(sch, "kind", service.QueryKindHTTP, service.QueryKindWebSocket)
	return sch
}

func (s *Server) setRecording(_ context.Context, _ *sdk.CallToolRequest, in setRecordingInput) (*sdk.CallToolResult, setRecordingOutput, error) {
	changed := s.svc.IsRecording() != in.Recording
	if in.Recording {
		s.svc.StartRecording()
	} else {
		s.svc.StopRecording()
	}
	return nil, setRecordingOutput{Recording: in.Recording, Changed: changed}, nil
}

func (s *Server) clearSessions(_ context.Context, req *sdk.CallToolRequest, _ struct{}) (*sdk.CallToolResult, clearSessionsOutput, error) {
	n := s.svc.SessionCounts()
	ask, err := confirm(req, fmt.Sprintf("Delete all captured sessions from Sniffy (%d HTTP, %d WebSocket, %d streams)? This can't be undone.", n.HTTP, n.WebSocket, n.Stream))
	if ask != nil || err != nil {
		return ask, clearSessionsOutput{}, err
	}
	s.svc.ClearSessions()
	return nil, clearSessionsOutput{HTTP: n.HTTP, WebSocket: n.WebSocket, Stream: n.Stream}, nil
}

func (s *Server) exportHAR(ctx context.Context, req *sdk.CallToolRequest, in exportHARInput) (*sdk.CallToolResult, exportHAROutput, error) {
	if s.export == nil {
		return nil, exportHAROutput{}, errNoExportDir
	}
	if ask, err := s.checkReveal(req, "export_har", in.Reveal); ask != nil || err != nil {
		return ask, exportHAROutput{}, err
	}
	release, err := s.acquireHeavy(ctx)
	if err != nil {
		return nil, exportHAROutput{}, err
	}
	defer release()
	ids, err := s.exportIDs(in)
	if err != nil {
		return nil, exportHAROutput{}, err
	}
	dir, err := s.export()
	if err != nil {
		return nil, exportHAROutput{}, fmt.Errorf("the export folder isn't available: %v", err)
	}
	path, stats, err := s.writeHAR(ctx, dir, ids, in.Reveal)
	if err != nil {
		return nil, exportHAROutput{}, err
	}
	noteObject(ctx, filepath.Base(path))
	return nil, exportHAROutput{Path: path, Sessions: len(ids), Redacted: stats.Redacted, Unparsed: stats.Unparsed}, nil
}

// exportIDs 是要导出的会话：给了 ids 时逐个核对还在不在，否则按条件从旧到新查出全部。
func (s *Server) exportIDs(in exportHARInput) ([]string, error) {
	if len(in.IDs) > 0 {
		for _, id := range in.IDs {
			if _, ok := s.svc.RawFlow(id); ok {
				continue
			}
			if _, ok := s.svc.WSSession(id); !ok {
				return nil, fmt.Errorf("session %q not found; it may have been evicted, and search_sessions lists the current ones", id)
			}
		}
		return in.IDs, nil
	}
	if err := in.resolveWS(); err != nil {
		return nil, err
	}
	if in.Kind == service.QueryKindStream {
		return nil, errors.New("HAR has no place for stream sessions; export kind http or websocket")
	}
	q, err := in.query()
	if err != nil {
		return nil, err
	}
	q.Sort, q.Limit = "oldest", 200
	query := func(q service.SessionQuery) ([]string, string, error) {
		res, err := s.svc.QuerySessions(q)
		return rowIDs(res.Rows, func(r service.SessionRow) string { return r.ID }), res.NextCursor, err
	}
	if in.Kind == service.QueryKindWebSocket {
		query = func(q service.SessionQuery) ([]string, string, error) {
			res, err := s.svc.QueryWSSessions(q)
			return rowIDs(res.Rows, func(r service.MessageSessionRow) string { return r.ID }), res.NextCursor, err
		}
	}
	var ids []string
	for {
		page, next, err := query(q)
		if err != nil {
			return nil, err
		}
		ids = append(ids, page...)
		if next == "" {
			break
		}
		q.Cursor = next
	}
	if len(ids) == 0 {
		return nil, errors.New("no sessions match; nothing was exported")
	}
	return ids, nil
}

func rowIDs[R any](rows []R, id func(R) string) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = id(r)
	}
	return out
}

// writeHAR 写到一个新建的文件里，独占地建，同一秒的几次导出不会写到同一个文件；写到一半失败时删掉它。
func (s *Server) writeHAR(ctx context.Context, dir string, ids []string, reveal bool) (string, service.SanitizeStats, error) {
	file, err := createFree(dir, "sniffy-mcp-"+time.Now().Format("20060102-150405"), ".har")
	if err != nil {
		return "", service.SanitizeStats{}, err
	}
	stats, err := s.svc.WriteSessionArchive(ctx, file, ids, service.ArchiveOptions{
		IncludeRequestBody: true, IncludeResponseBody: true, Sanitize: service.SanitizeOptions{Redact: !reveal},
	})
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(file.Name())
		return "", stats, fmt.Errorf("couldn't write the export file: %v", err)
	}
	return file.Name(), stats, nil
}

// createFree 在 dir 里新建一个还没被占用的文件，名字被占时依次加 -2、-3。
func createFree(dir, base, ext string) (*os.File, error) {
	for i := 1; i <= 100; i++ {
		name := base + ext
		if i > 1 {
			name = base + "-" + strconv.Itoa(i) + ext
		}
		file, err := os.OpenFile(filepath.Join(dir, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("couldn't create the export file: %v", err)
		}
		return file, nil
	}
	return nil, fmt.Errorf("too many exports named %s in %s", base, dir)
}
