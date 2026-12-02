// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package mcp

// 工具的档位，与设置里的开关对应。
const (
	TierRead    = "read"
	TierModify  = "modify"
	TierNetwork = "network"
)

// ToolInfo 是一个工具。档位没开启的工具不注册，客户端看不到它。
type ToolInfo struct {
	Name  string `json:"name"`
	Title string `json:"title"`
	Tier  string `json:"tier"`
}

// PromptInfo 是一个提示词，客户端里通常以斜杠命令出现。
type PromptInfo struct {
	Name        string           `json:"name"`
	Title       string           `json:"title"`
	Description string           `json:"description"`
	Arguments   []PromptArgument `json:"arguments,omitempty"`
}

// PromptArgument 是提示词的一个参数。
type PromptArgument struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Required    bool   `json:"required,omitempty"`
}

// Catalog 是 MCP 提供的全部工具（不论档位是否开启）与提示词，供管理页列出。
type Catalog struct {
	Tools   []ToolInfo   `json:"tools"`
	Prompts []PromptInfo `json:"prompts"`
}

func (t tier) String() string {
	switch t {
	case tierModify:
		return TierModify
	case tierNetwork:
		return TierNetwork
	}
	return TierRead
}

// Catalog 返回全部工具与提示词，顺序与注册时一致。
func (s *Server) Catalog() Catalog {
	c := Catalog{Tools: make([]ToolInfo, 0, len(s.tools)), Prompts: make([]PromptInfo, 0, len(prompts))}
	for _, t := range s.tools {
		c.Tools = append(c.Tools, ToolInfo{Name: t.name, Title: t.title, Tier: t.tier.String()})
	}
	for _, p := range prompts {
		info := PromptInfo{Name: p.prompt.Name, Title: p.prompt.Title, Description: p.prompt.Description}
		for _, a := range p.prompt.Arguments {
			info.Arguments = append(info.Arguments, PromptArgument{Name: a.Name, Description: a.Description, Required: a.Required})
		}
		c.Prompts = append(c.Prompts, info)
	}
	return c
}
