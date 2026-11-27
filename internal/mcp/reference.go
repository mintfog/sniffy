// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package mcp

import (
	"context"
	"embed"
	"fmt"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mintfog/sniffy/internal/service"
)

// reference 里的插件、规则与接入文档由官网文档转换而来，TestReferenceMatchesSite 检查两边一致。
//
//go:embed reference/*.md
var reference embed.FS

// referenceTopics 是主题与官网文档的对应，search 没有对应的页面，由 searchReference 生成。
var referenceTopics = []struct {
	name  string
	pages []string
}{
	{"plugin_api", []string{"plugins.mdx"}},
	{"rules", []string{"rules.mdx"}},
	{"search", nil},
	{"capture_setup", []string{"capture.mdx", "https.mdx"}},
}

type referenceInput struct {
	Topic string `json:"topic" jsonschema:"plugin_api, rules, search or capture_setup"`
}

var getReferenceTool = &sdk.Tool{
	Name:  "get_reference",
	Title: "Read Sniffy reference docs",
	Description: "Read Sniffy documentation: plugin_api (JavaScript plugin hooks, the flow object, host APIs and limits), rules (rewrite rule conditions and actions), " +
		"search (search_sessions fields, operators and filters) or capture_setup (routing a program through Sniffy and trusting its root certificate).",
	InputSchema: referenceInputSchema(),
	Annotations: readOnly(),
}

func referenceInputSchema() *jsonschema.Schema {
	sch := mustSchema[referenceInput]()
	names := make([]string, len(referenceTopics))
	for i, t := range referenceTopics {
		names[i] = t.name
	}
	setEnum(sch, "topic", names...)
	return sch
}

func (s *Server) getReference(_ context.Context, _ *sdk.CallToolRequest, in referenceInput) (*sdk.CallToolResult, any, error) {
	text, err := referenceText(in.Topic)
	if err != nil {
		return nil, nil, err
	}
	return textResult(fitReference(text)), nil, nil
}

// fitReference 把参考文档限在输出上限内，get_reference 与参考文档资源共用。
func fitReference(text string) string {
	return fitText(text, maxOutputChars, "the full page is on https://gosniffy.com/en/docs/")
}

func referenceText(topic string) (string, error) {
	switch topic {
	case "search":
		return searchReference(), nil
	case "capture_setup":
		doc, err := reference.ReadFile("reference/capture_setup.md")
		return string(doc) + "\n" + captureEnvReference(), err
	}
	for _, t := range referenceTopics {
		if t.name == topic {
			doc, err := reference.ReadFile("reference/" + topic + ".md")
			return string(doc), err
		}
	}
	return "", fmt.Errorf("unknown topic %q; use plugin_api, rules, search or capture_setup", topic)
}

// searchFieldDocs 说明 search_sessions 的每个条件字段，TestSearchReferenceCoversFields 检查没有遗漏。
var searchFieldDocs = map[string]string{
	"all":        "URL, host, method, status, business code and message, process, response Content-Type and all headers; not bodies",
	"url":        "the full request URL",
	"host":       "the host as the request named it, with the port when it is not the default (localhost:3000)",
	"path":       "the path and query string",
	"method":     "the request method",
	"status":     "the response status code, such as 404",
	"bizCode":    "the business status code read from the response body",
	"bizMessage": "the business status message",
	"reqType":    "the request Content-Type",
	"resType":    "the response Content-Type",
	"reqHeader":  "each request header as one `Name: value` line",
	"resHeader":  "each response header as one `Name: value` line",
	"reqBody":    "the request body, decoded to text; at most 256 KiB per body",
	"resBody":    "the response body, decoded to text; at most 256 KiB per body",
	"process":    "the name of the process that sent the request",
	"clientIP":   "the client address",
	"execution":  "the name of a rule or plugin that ran on the session",
	"error":      "the error text of a failed request as stored, which is in Chinese where Sniffy wrote it; get_session translates the common messages and marks the rest as untranslated, so match the underlying error (for example tls or EOF)",
}

var searchOpDocs = map[string]string{
	"contains":    "the field contains the value",
	"notContains": "the field does not contain the value",
	"equals":      "the whole field equals the value",
	"notEquals":   "the whole field differs from the value",
	"startsWith":  "the field starts with the value",
	"endsWith":    "the field ends with the value",
	"wildcard":    "the whole field matches a pattern where * is any text and ? one character",
	"notWildcard": "the whole field does not match the pattern",
	"regex":       "the field matches an RE2 regular expression anywhere",
	"notRegex":    "the field does not match the regular expression",
}

func searchReference() string {
	var b strings.Builder
	b.WriteString("# Searching captured sessions\n\n")
	b.WriteString("search_sessions combines conditions with `and` (default) or `or`, then applies the quick filters with `and`. " +
		"Matching ignores ASCII case. A condition whose value is blank is ignored. " +
		"WebSocket and stream sessions support the url, host, path, method, status, process and all fields.\n\n## Fields\n\n")
	for _, f := range service.SearchFields {
		fmt.Fprintf(&b, "- `%s`: %s\n", f, searchFieldDocs[f])
	}
	b.WriteString("\n## Operators\n\n")
	for _, op := range service.SearchOps {
		fmt.Fprintf(&b, "- `%s`: %s\n", op, searchOpDocs[op])
	}
	fmt.Fprintf(&b, "\n## Quick filters\n\n"+
		"- `protocol`: %s (`ws` selects WebSocket connections, the same as `kind` `websocket`)\n- `httpVersion`: %s\n- `content`: %s (the response content class)\n- `status`: %s (`error` means no response was received)\n"+
		"- `since`, `until`: an RFC3339 time or a duration ago such as `15m`\n"+
		"- `process`: the whole process name, case-insensitive, `.exe` optional (for part of a name use the `process` field with `contains`); `modified`, `blocked`, `mocked`, `pending`, `bizFailed`: flags\n\n",
		strings.Join(service.ProtocolFilters, ", "), strings.Join(service.VersionFilters, ", "),
		strings.Join(service.ContentFilters, ", "), strings.Join(service.StatusFilters, ", "))
	b.WriteString("## Budget\n\nBody conditions scan at most 256 KiB of each body and 64 MiB or 2 seconds in total per call. " +
		"When the budget runs out the result is marked incomplete; pass nextCursor back to continue. " +
		"Put cheap conditions such as host first when combining with `and`.\n\n" +
		"## Examples\n\n" +
		"- Failed API calls in the last 15 minutes: `status=4xx` or `5xx`, `since=15m`, condition `host contains api.`\n" +
		"- Requests carrying a given header: condition `reqHeader regex ^x-trace-id:`\n" +
		"- Responses mentioning an order number: condition `resBody contains A1234`\n")
	return b.String()
}

// captureEnvReference 与 get_status 给出的环境变量同源。
func captureEnvReference() string {
	var b strings.Builder
	b.WriteString("## Environment variables for one command\n\n" +
		"get_status prints these with the proxy address and the exported certificate path filled in, in the syntax of the shell Sniffy runs on.\n\n")
	for _, e := range captureEnv {
		fmt.Fprintf(&b, "- `%s`: %s\n", e.name, e.note)
	}
	return b.String()
}
