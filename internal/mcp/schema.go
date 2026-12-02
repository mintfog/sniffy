// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package mcp

import (
	"github.com/google/jsonschema-go/jsonschema"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// mustSchema 由输入类型推导 schema，再由调用方补上枚举与范围。类型是包内固定的，推导失败是编程错误。
func mustSchema[T any]() *jsonschema.Schema {
	sch, err := jsonschema.For[T](nil)
	if err != nil {
		panic(err)
	}
	return sch
}

func setEnum(sch *jsonschema.Schema, prop string, values ...string) {
	enum := make([]any, len(values))
	for i, v := range values {
		enum[i] = v
	}
	sch.Properties[prop].Enum = enum
}

// readOnly 是读取档工具的标注：Claude Code 会并行执行这类工具，经 HTTP 断线后还会重试一次。
func readOnly() *sdk.ToolAnnotations {
	return &sdk.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: new(false)}
}
