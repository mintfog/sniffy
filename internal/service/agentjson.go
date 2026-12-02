// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package service

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// firstJSONValue 返回文本里的第一个 JSON 值；more 报告其后是否还有值（NDJSON）。
func firstJSONValue(doc []byte) (value json.RawMessage, more bool, err error) {
	dec := json.NewDecoder(bytes.NewReader(doc))
	if err := dec.Decode(&value); err != nil {
		return nil, false, agentErrorf("body is not valid JSON: %v; use text mode", err)
	}
	return value, dec.More(), nil
}

// jsonPointer 按 RFC 6901 取子树。指针为空时返回整个文本，可能是连续的多个值。
func jsonPointer(doc []byte, pointer string) ([]byte, error) {
	if pointer == "" {
		return doc, nil
	}
	if pointer[0] != '/' {
		return nil, agentErrorf("pointer %q must be empty or start with /", pointer)
	}
	cur, _, err := firstJSONValue(doc)
	if err != nil {
		return nil, err
	}
	walked := ""
	for _, token := range strings.Split(pointer[1:], "/") {
		token = strings.ReplaceAll(strings.ReplaceAll(token, "~1", "/"), "~0", "~")
		if cur, err = jsonChild(cur, token, walked); err != nil {
			return nil, err
		}
		walked += "/" + escapePointerToken(token)
	}
	return cur, nil
}

func escapePointerToken(token string) string {
	return strings.ReplaceAll(strings.ReplaceAll(token, "~", "~0"), "/", "~1")
}

// jsonChild 取对象的成员或数组的元素；找不到时说明对象的键数或数组的长度。
func jsonChild(value json.RawMessage, token, at string) (json.RawMessage, error) {
	switch jsonKind(value) {
	case "object":
		var members map[string]json.RawMessage
		if err := json.Unmarshal(value, &members); err != nil {
			return nil, agentErrorf("body is not valid JSON: %v", err)
		}
		child, ok := members[token]
		if !ok {
			// 键名来自抓到的内容，不写进错误文本，改为提示用 shape 模式查看。
			return nil, agentErrorf("no key %q at %q, which has %d keys; use shape mode with this pointer to list them", token, pointerOrRoot(at), len(members))
		}
		return child, nil
	case "array":
		var elems []json.RawMessage
		if err := json.Unmarshal(value, &elems); err != nil {
			return nil, agentErrorf("body is not valid JSON: %v", err)
		}
		i, err := strconv.Atoi(token)
		if err != nil || i < 0 || i >= len(elems) || (len(token) > 1 && token[0] == '0') {
			return nil, agentErrorf("%q is not an index of the array at %q, which has %d elements", token, pointerOrRoot(at), len(elems))
		}
		return elems[i], nil
	}
	return nil, agentErrorf("%q is a %s and has no children", pointerOrRoot(at), jsonKind(value))
}

func pointerOrRoot(p string) string {
	if p == "" {
		return "/"
	}
	return p
}

func jsonKind(value []byte) string {
	value = bytes.TrimLeft(value, " \t\r\n")
	if len(value) == 0 {
		return "empty"
	}
	switch value[0] {
	case '{':
		return "object"
	case '[':
		return "array"
	case '"':
		return "string"
	case 't', 'f':
		return "bool"
	case 'n':
		return "null"
	}
	return "number"
}

// jsonIndent 逐个格式化连续的 JSON 值，值之间空一行。
func jsonIndent(dst *bytes.Buffer, doc []byte) error {
	dec := json.NewDecoder(bytes.NewReader(doc))
	for first := true; ; first = false {
		var value json.RawMessage
		err := dec.Decode(&value)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if !first {
			dst.WriteString("\n\n")
		}
		if err := json.Indent(dst, value, "", "  "); err != nil {
			return err
		}
	}
}

// 结构视图的规模上限：只展开数组的第一个元素，深层与过多的键只计数；键名与示例值截短，
// 以 URL、哈希为键的对象也不会撑大输出。
const (
	shapeMaxDepth    = 8
	shapeMaxKeys     = 40
	shapeKeyRunes    = 80
	shapeSampleRunes = 40
	shapeMaxLines    = 300
	shapeMaxBytes    = 24 << 10
)

// shapeNode 是结构视图里的一个值。
type shapeNode struct {
	kind   string
	count  int // 对象的键数或数组的长度
	sample string
	strLen int
	fields []shapeField
	// elem 是数组第一个元素的结构；elemKinds 是全部元素出现过的类型，按首次出现排序。
	elem      *shapeNode
	elemKinds []string
}

type shapeField struct {
	key  string
	node *shapeNode
}

// jsonShape 描述 value 的结构：键、类型、数组长度与截断的示例值。
func jsonShape(value []byte) (string, error) {
	dec := json.NewDecoder(bytes.NewReader(value))
	dec.UseNumber()
	root, err := buildShape(dec, 0)
	if err != nil {
		return "", agentErrorf("body is not valid JSON: %v; use text mode", err)
	}
	var w shapeWriter
	w.node("", root, 0)
	extra := 0
	for dec.More() {
		if _, err := skipValueKind(dec); err != nil {
			break
		}
		extra++
	}
	if extra > 0 {
		w.line(0, fmt.Sprintf("… %d more top-level values", extra))
	}
	return w.String(), nil
}

func buildShape(dec *json.Decoder, depth int) (*shapeNode, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch t := tok.(type) {
	case json.Delim:
		if t == '{' {
			return buildObjectShape(dec, depth)
		}
		return buildArrayShape(dec, depth)
	case string:
		return &shapeNode{kind: "string", sample: truncateRunes(t, shapeSampleRunes), strLen: len(t)}, nil
	case json.Number:
		return &shapeNode{kind: "number", sample: t.String()}, nil
	case bool:
		return &shapeNode{kind: "bool", sample: strconv.FormatBool(t)}, nil
	}
	return &shapeNode{kind: "null"}, nil
}

func buildObjectShape(dec *json.Decoder, depth int) (*shapeNode, error) {
	n := &shapeNode{kind: "object"}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		n.count++
		if depth >= shapeMaxDepth || len(n.fields) >= shapeMaxKeys {
			if _, err := skipValueKind(dec); err != nil {
				return nil, err
			}
			continue
		}
		child, err := buildShape(dec, depth+1)
		if err != nil {
			return nil, err
		}
		n.fields = append(n.fields, shapeField{key: tok.(string), node: child})
	}
	_, err := dec.Token()
	return n, err
}

func buildArrayShape(dec *json.Decoder, depth int) (*shapeNode, error) {
	n := &shapeNode{kind: "array"}
	for dec.More() {
		n.count++
		kind, err := n.readElem(dec, depth)
		if err != nil {
			return nil, err
		}
		n.addElemKind(kind)
	}
	_, err := dec.Token()
	return n, err
}

// readElem 读入数组的下一个元素：第一个元素展开结构，其余只记类型。
func (n *shapeNode) readElem(dec *json.Decoder, depth int) (string, error) {
	if n.count > 1 || depth >= shapeMaxDepth {
		return skipValueKind(dec)
	}
	elem, err := buildShape(dec, depth+1)
	if err != nil {
		return "", err
	}
	n.elem = elem
	return elem.kind, nil
}

func (n *shapeNode) addElemKind(kind string) {
	for _, k := range n.elemKinds {
		if k == kind {
			return
		}
	}
	n.elemKinds = append(n.elemKinds, kind)
}

// skipValueKind 跳过下一个值并返回它的类型。
func skipValueKind(dec *json.Decoder) (string, error) {
	tok, err := dec.Token()
	if err != nil {
		return "", err
	}
	switch tok {
	case json.Delim('{'), json.Delim('['):
		kind := "object"
		if tok == json.Delim('[') {
			kind = "array"
		}
		for depth := 1; depth > 0; {
			if tok, err = dec.Token(); err != nil {
				return "", err
			}
			switch tok {
			case json.Delim('{'), json.Delim('['):
				depth++
			case json.Delim('}'), json.Delim(']'):
				depth--
			}
		}
		return kind, nil
	}
	switch tok.(type) {
	case string:
		return "string", nil
	case json.Number, float64:
		return "number", nil
	case bool:
		return "bool", nil
	}
	return "null", nil
}

// shapeWriter 把结构树写成缩进的行，超过 shapeMaxLines 行或 shapeMaxBytes 字节后只写一行说明。
type shapeWriter struct {
	strings.Builder
	lines int
	full  bool
}

func (w *shapeWriter) line(indent int, text string) {
	if w.full {
		return
	}
	w.lines++
	if w.lines > shapeMaxLines || w.Len()+2*indent+len(text) > shapeMaxBytes {
		w.full = true
		w.WriteString("… shape truncated; describe a narrower part with a JSON Pointer\n")
		return
	}
	w.WriteString(strings.Repeat("  ", indent))
	w.WriteString(text)
	w.WriteByte('\n')
}

func (w *shapeWriter) node(label string, n *shapeNode, indent int) {
	w.line(indent, label+n.describe())
	for _, f := range n.fields {
		w.node(strconv.Quote(truncateRunes(f.key, shapeKeyRunes))+": ", f.node, indent+1)
	}
	if hidden := n.count - len(n.fields); n.kind == "object" && hidden > 0 {
		w.line(indent+1, fmt.Sprintf("… %d more keys", hidden))
	}
	if n.elem != nil && (n.elem.kind == "object" || n.elem.kind == "array") {
		w.node("[0]: ", n.elem, indent+1)
	}
}

func (n *shapeNode) describe() string {
	switch n.kind {
	case "object":
		return fmt.Sprintf("object{%d}", n.count)
	case "array":
		return n.describeArray()
	case "string":
		return fmt.Sprintf("string(len=%d) %s", n.strLen, strconv.Quote(n.sample))
	case "null":
		return "null"
	}
	return n.kind + " " + n.sample
}

func (n *shapeNode) describeArray() string {
	out := fmt.Sprintf("array[%d]", n.count)
	switch {
	case n.count == 0:
		return out
	case len(n.elemKinds) > 1:
		out += " of mixed " + strings.Join(n.elemKinds, "|")
	default:
		out += " of " + n.elemKinds[0]
	}
	if n.elem != nil && n.elem.kind != "object" && n.elem.kind != "array" {
		out += ", first: " + n.elem.describe()
	}
	return out
}
