// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package mcp

import (
	"context"
	"fmt"
	"os"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mintfog/sniffy/internal/service"
)

// 资源主要给用户在客户端里用 @ 引用，内容与对应工具的输出相同，经同一套脱敏，不接受 reveal。
// resources/list 只列参考文档与根证书，会话与插件经资源模板访问。
const (
	referenceURIPrefix = "sniffy://reference/"
	sessionURIPrefix   = "sniffy://sessions/"
	pluginURIPrefix    = "sniffy://plugins/"
	caURI              = "sniffy://ca.pem"
)

var referenceTitles = map[string]string{
	"plugin_api":    "Sniffy plugin API",
	"rules":         "Sniffy rewrite rules",
	"search":        "Searching sessions in Sniffy",
	"capture_setup": "Capturing a program's traffic with Sniffy",
}

func (s *Server) addResources() {
	for _, t := range referenceTopics {
		s.sdk.AddResource(&sdk.Resource{
			URI: referenceURIPrefix + t.name, Name: t.name, Title: referenceTitles[t.name], MIMEType: "text/markdown",
			Description: "The same text as get_reference with topic " + t.name + ".",
		}, s.readReferenceResource)
	}
	if s.caFile != nil {
		s.sdk.AddResource(&sdk.Resource{
			URI: caURI, Name: "ca.pem", Title: "Sniffy root certificate", MIMEType: "application/x-pem-file",
			Description: "The public root certificate that programs must trust for Sniffy to decrypt their HTTPS, in PEM.",
		}, s.readCAResource)
	}
	s.sdk.AddResourceTemplate(&sdk.ResourceTemplate{
		URITemplate: sessionURIPrefix + "{id}", Name: "session", Title: "Captured HTTP session", MIMEType: "text/plain",
		Description: "The same text as get_session: request line, status, timing, headers and body previews, credentials redacted.",
	}, s.readSessionResource)
	s.sdk.AddResourceTemplate(&sdk.ResourceTemplate{
		URITemplate: sessionURIPrefix + "{id}/{side}/body", Name: "session_body", Title: "Body of a captured HTTP session", MIMEType: "text/plain",
		Description: "The same text as read_body in text mode from the start; side is request or response.",
	}, s.readSessionResource)
	if s.plugins != nil {
		s.sdk.AddResourceTemplate(&sdk.ResourceTemplate{
			URITemplate: pluginURIPrefix + "{id}/source", Name: "plugin_source", Title: "Sniffy plugin source", MIMEType: "text/plain",
			Description: "The source code of an installed plugin, marked as captured content, the same as the source part of get_plugins.",
		}, s.readPluginResource)
	}
}

func textResource(uri, mime, text string) *sdk.ReadResourceResult {
	return &sdk.ReadResourceResult{Contents: []*sdk.ResourceContents{{URI: uri, MIMEType: mime, Text: text}}}
}

func (s *Server) readReferenceResource(_ context.Context, req *sdk.ReadResourceRequest) (*sdk.ReadResourceResult, error) {
	uri := req.Params.URI
	text, err := referenceText(strings.TrimPrefix(uri, referenceURIPrefix))
	if err != nil {
		return nil, sdk.ResourceNotFoundError(uri)
	}
	return textResource(uri, "text/markdown", fitReference(text)), nil
}

func (s *Server) readCAResource(_ context.Context, req *sdk.ReadResourceRequest) (*sdk.ReadResourceResult, error) {
	path, err := s.caFile()
	if err != nil {
		return nil, fmt.Errorf("the root certificate isn't available: %v", err)
	}
	pem, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("couldn't read the root certificate: %v", err)
	}
	return textResource(req.Params.URI, "application/x-pem-file", string(pem)), nil
}

// readSessionResource 读 sniffy://sessions/{id} 与 sniffy://sessions/{id}/{side}/body 两种地址。
func (s *Server) readSessionResource(ctx context.Context, req *sdk.ReadResourceRequest) (*sdk.ReadResourceResult, error) {
	uri := req.Params.URI
	parts := strings.Split(strings.TrimPrefix(uri, sessionURIPrefix), "/")
	switch {
	case len(parts) == 1 && parts[0] != "":
		text, err := s.sessionText(sessionInput{ID: parts[0]})
		if err != nil {
			return nil, err
		}
		return textResource(uri, "text/plain", text), nil
	case len(parts) == 3 && parts[0] != "" && parts[2] == "body" &&
		(parts[1] == service.BodySideRequest || parts[1] == service.BodySideResponse):
		release, err := s.acquireHeavy(ctx)
		if err != nil {
			return nil, err
		}
		defer release()
		in := bodyInput{ID: parts[0], Side: parts[1], Mode: service.BodyModeText}
		res, err := s.svc.ReadAgentBody(in.ID, service.BodyReadRequest{Side: in.Side, Mode: in.Mode})
		if err != nil {
			return nil, err
		}
		return textResource(uri, "text/plain", bodyText(in, res)), nil
	}
	return nil, sdk.ResourceNotFoundError(uri)
}

func (s *Server) readPluginResource(_ context.Context, req *sdk.ReadResourceRequest) (*sdk.ReadResourceResult, error) {
	uri := req.Params.URI
	id, ok := strings.CutSuffix(strings.TrimPrefix(uri, pluginURIPrefix), "/source")
	if !ok || id == "" || strings.Contains(id, "/") {
		return nil, sdk.ResourceNotFoundError(uri)
	}
	info, source, err := s.plugins.Detail(id)
	if err != nil {
		return nil, pluginError(id, err)
	}
	if info.Error != "" {
		return nil, loadFailure(id, info.Error)
	}
	return textResource(uri, "text/plain", fitText(captured(source), maxOutputChars, "the source is cut")), nil
}
