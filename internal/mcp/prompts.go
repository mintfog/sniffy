// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package mcp

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// maxPromptArgChars 是提示词参数的长度上限，参数只是用户消息里的一段话。
const maxPromptArgChars = 2000

// needsChanges 写在要用修改档或发请求档工具的提示词里：工具没注册时模型看不到它，由用户去开。
const needsChanges = "If a tool named here isn't available, tell me which permission to turn on in Sniffy's MCP settings and stop there."

// promptDef 是一个提示词与它生成用户消息的方法。参数只作为用户消息的内容，不进说明、不改流程。
type promptDef struct {
	prompt *sdk.Prompt
	text   func(args map[string]string) string
	// reference 是随消息附上的参考文档主题，没有时为空。
	reference string
}

var prompts = []promptDef{
	{
		prompt: &sdk.Prompt{
			Name: "analyze_failures", Title: "Analyze failed requests",
			Description: "Find the requests that failed and group them by cause.",
			Arguments: []*sdk.PromptArgument{
				{Name: "host", Description: "only requests to this host"},
				{Name: "since", Description: "only requests since this RFC3339 time or duration ago, such as 30m"},
			},
		},
		text: func(a map[string]string) string {
			var scope []string
			if a["host"] != "" {
				scope = append(scope, "to the host "+quoteArg(a["host"]))
			}
			if a["since"] != "" {
				scope = append(scope, "since "+quoteArg(a["since"]))
			}
			return "Find the requests Sniffy captured " + joinScope(scope) + "that failed, and group them by cause.\n\n" +
				"1. Run summarize_traffic sorted by errors to see which endpoints fail most.\n" +
				"2. Search with search_sessions using status 4xx, 5xx and error (no response), and bizFailed for business errors; page with nextCursor.\n" +
				"3. Open one or two sessions per group with get_session, and read error bodies with read_body when the preview isn't enough. compare_sessions shows how a failing request differs from a working one.\n" +
				"4. Report each cause with its status or error, the endpoints, the count, the first and last time, an example session id and the likely fix. " +
				"Say whether it looks like a client, server, network or TLS problem."
		},
	},
	{
		prompt: &sdk.Prompt{
			Name: "document_api", Title: "Document an API",
			Description: "Draft an OpenAPI description from the captured traffic to one host.",
			Arguments:   []*sdk.PromptArgument{{Name: "host", Description: "the API's host, as Sniffy shows it", Required: true}},
		},
		text: func(a map[string]string) string {
			return "Draft an OpenAPI 3.1 description in YAML of the API at the host " + quoteArg(a["host"]) + " from the traffic Sniffy captured.\n\n" +
				"1. Run summarize_traffic grouped by endpoint with a host condition to list the endpoints and their path templates.\n" +
				"2. For each endpoint, open a successful example with get_session; for a large JSON body use read_body in shape mode. Look at a failing example too when there is one.\n" +
				"3. Infer path and query parameters, request and response schemas and status codes. Mark a field optional when some responses lack it.\n" +
				"4. Describe authentication by header or parameter name only; credentials are redacted, so never write their values.\n" +
				"5. Note the endpoints seen only once, and say that the draft covers only what was captured."
		},
	},
	{
		prompt: &sdk.Prompt{
			Name: "mock_endpoint", Title: "Mock an endpoint",
			Description: "Make a rule that answers like a captured session, then check that it works.",
			Arguments:   []*sdk.PromptArgument{{Name: "session_id", Description: "the captured HTTP session to copy", Required: true}},
		},
		text: func(a map[string]string) string {
			return "Mock the endpoint of the captured session " + quoteArg(a["session_id"]) + " with a Sniffy rule, then check that it works.\n\n" +
				"1. Show the session with get_session so we both see the response that will be copied.\n" +
				"2. Create the rule with create_rule using fromSession with that id and kind mock, and a ttlMinutes unless I ask for a lasting one. Ask me before changing the status or body.\n" +
				"3. Check it: send the same request with send_request, or ask me to repeat it in the app, then confirm with search_sessions using the mocked filter.\n" +
				"4. Tell me the rule's name and how to remove it with delete_rule.\n\n" + needsChanges
		},
	},
	{
		prompt: &sdk.Prompt{
			Name: "write_plugin", Title: "Write a plugin",
			Description: "Write a JavaScript plugin, test it on captured traffic, then save, enable and verify it.",
			Arguments:   []*sdk.PromptArgument{{Name: "goal", Description: "what the plugin should do", Required: true}},
		},
		text: func(a map[string]string) string {
			return "Write a Sniffy JavaScript plugin that does this: " + quoteArg(a["goal"]) + "\n\n" +
				"1. Read the plugin API reference attached below before writing any code; if it isn't attached, read get_reference with topic plugin_api.\n" +
				"2. Find a captured session it should act on with search_sessions, or ask me to produce one.\n" +
				"3. Run the code with test_plugin on that session and fix it until the result is right. Nothing on live traffic changes yet.\n" +
				"4. Save it with create_plugin; it is installed disabled. Then turn it on with update_plugin and enabled true, which I'll confirm.\n" +
				"5. Verify on new traffic with wait_for_sessions or search_sessions, and read its logs with get_plugins.\n\n" + needsChanges
		},
		reference: "plugin_api",
	},
	{
		prompt: &sdk.Prompt{
			Name: "debug_with_breakpoint", Title: "Debug with a breakpoint",
			Description: "Pause matching requests with a temporary breakpoint, inspect or change them, and let them go.",
			Arguments:   []*sdk.PromptArgument{{Name: "url_pattern", Description: "URL or pattern with * wildcards to pause on", Required: true}},
		},
		text: func(a map[string]string) string {
			return "Pause the requests matching " + quoteArg(a["url_pattern"]) + " with a temporary Sniffy breakpoint so we can look at them.\n\n" +
				"1. Add it with add_breakpoint; say whether it pauses the request, the response or both, and when it expires.\n" +
				"2. Tell me to trigger the request, then wait with wait_for_breakpoint.\n" +
				"3. Show me what was paused and suggest a change if one would help. Apply only what I agree to with resolve_breakpoint, or continue it unchanged.\n" +
				"4. Delete the breakpoint with delete_breakpoint when we're done.\n\n" + needsChanges
		},
	},
}

// quoteArg 把参数作为一段引用放进消息：换行压成空格，引号转义，参数因此只占引号里的一行。
func quoteArg(v string) string {
	return strconv.Quote(strings.Join(strings.Fields(v), " "))
}

func joinScope(scope []string) string {
	if len(scope) == 0 {
		return ""
	}
	return strings.Join(scope, " and ") + " "
}

func (s *Server) addPrompts() {
	for _, p := range prompts {
		s.sdk.AddPrompt(p.prompt, p.get)
	}
}

// get 生成提示词的消息：参数组成的用户消息，有参考文档时再附上它。
func (p promptDef) get(_ context.Context, req *sdk.GetPromptRequest) (*sdk.GetPromptResult, error) {
	args, err := promptArgs(p.prompt, req.Params.Arguments)
	if err != nil {
		return nil, err
	}
	messages := []*sdk.PromptMessage{{Role: "user", Content: &sdk.TextContent{Text: p.text(args)}}}
	if p.reference != "" {
		doc, err := referenceText(p.reference)
		if err != nil {
			return nil, err
		}
		messages = append(messages, &sdk.PromptMessage{Role: "user", Content: &sdk.EmbeddedResource{Resource: &sdk.ResourceContents{
			URI: referenceURIPrefix + p.reference, MIMEType: "text/markdown", Text: fitReference(doc),
		}}})
	}
	return &sdk.GetPromptResult{Description: p.prompt.Description, Messages: messages}, nil
}

// promptArgs 检查参数：必填的不能空，不认识的与过长的报错。
func promptArgs(p *sdk.Prompt, got map[string]string) (map[string]string, error) {
	args := map[string]string{}
	known := map[string]bool{}
	for _, a := range p.Arguments {
		known[a.Name] = true
		v := strings.TrimSpace(got[a.Name])
		if a.Required && v == "" {
			return nil, fmt.Errorf("prompt %s needs %s", p.Name, a.Name)
		}
		if utf8.RuneCountInString(v) > maxPromptArgChars {
			return nil, fmt.Errorf("%s is longer than %d characters", a.Name, maxPromptArgChars)
		}
		args[a.Name] = v
	}
	for name := range got {
		if !known[name] {
			return nil, fmt.Errorf("prompt %s has no argument %s", p.Name, name)
		}
	}
	return args, nil
}
