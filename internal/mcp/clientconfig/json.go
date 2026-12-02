// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package clientconfig

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
)

// utf8BOM 可能出现在 Windows 上编辑器保存的配置开头，解析前去掉，写回时保留。
var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

var errNotObject = errors.New("顶层不是 JSON 对象")

// jsonFormat 是 servers 放在顶层 key 之下的 JSON 配置。
type jsonFormat struct {
	key   string
	entry func(relay string) any
}

// readJSONCommand 取 key 之下 sniffy 的 command。
func readJSONCommand(key string) func([]byte) (string, bool, error) {
	return func(data []byte) (string, bool, error) {
		raw, err := jsonEntry(data, key)
		if err != nil || raw == nil {
			return "", false, err
		}
		var entry struct {
			Command string `json:"command"`
		}
		// sniffy 写成了别的结构时按「有但不是当前中继」处理，写入时整条替换。
		_ = json.Unmarshal(raw, &entry)
		return entry.Command, true, nil
	}
}

// jsonEntry 取 key 之下 sniffy 的原始条目，没有时为 nil。
func jsonEntry(data []byte, key string) (json.RawMessage, error) {
	data = bytes.TrimPrefix(data, utf8BOM)
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, nil
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	var servers map[string]json.RawMessage
	if raw, ok := doc[key]; ok && !isNull(raw) {
		if err := json.Unmarshal(raw, &servers); err != nil {
			return nil, fmt.Errorf("%s: %w", key, err)
		}
	}
	return servers[ServerName], nil
}

// write 把 sniffy 合并进 path：只改 sniffy 所在的片段，其余内容逐字节保留，新加的部分照文件原有的缩进与换行。
// path 是符号链接时写到它指向的文件，免得把 dotfiles 仓库里链接过来的配置换成普通文件。
func (f *jsonFormat) write(path, relay string) error {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	data, mode, err := readConfig(path)
	if err != nil {
		return err
	}
	bom := bytes.HasPrefix(data, utf8BOM)
	out, err := f.merge(bytes.TrimPrefix(data, utf8BOM), relay)
	if err != nil {
		return fmt.Errorf("解析 %s: %w", filepath.Base(path), err)
	}
	if bom {
		out = append(append([]byte{}, utf8BOM...), out...)
	}
	return writeAtomic(path, out, mode)
}

// readConfig 读配置与它的权限；不存在时为空，新文件只给当前用户读写：其他 MCP 服务的配置里常有 token。
func readConfig(path string) ([]byte, fs.FileMode, error) {
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, 0o600, nil
	}
	if err != nil {
		return nil, 0, err
	}
	data, err := os.ReadFile(path)
	return data, info.Mode().Perm(), err
}

func (f *jsonFormat) merge(data []byte, relay string) ([]byte, error) {
	entry, err := marshal(f.entry(relay))
	if err != nil {
		return nil, err
	}
	servers := pair(ServerName, entry)
	if len(bytes.TrimSpace(data)) == 0 {
		return fresh(f.key, servers), nil
	}
	doc, err := decodeObject(data, 0, len(data))
	if err != nil {
		return nil, err
	}
	if len(doc.members) == 0 {
		return fresh(f.key, servers), nil
	}
	e := newEditor(data)
	m, ok := doc.lookup(f.key)
	if !ok {
		return e.insert(doc, f.key, servers), nil
	}
	if isNull(m.value) {
		return e.replace(doc, m, servers), nil
	}
	inner, err := decodeObject(data, m.start, m.end)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", f.key, err)
	}
	if len(inner.members) == 0 {
		return e.replace(doc, m, servers), nil
	}
	if old, ok := inner.lookup(ServerName); ok {
		return e.replace(inner, old, entry), nil
	}
	return e.insert(inner, ServerName, entry), nil
}

// fresh 生成只有 key 之下 servers 的新配置，空文件与空对象没有可照搬的格式，用两空格缩进。
func fresh(key string, servers json.RawMessage) []byte {
	var out bytes.Buffer
	_ = json.Indent(&out, pair(key, servers), "", "  ")
	out.WriteByte('\n')
	return out.Bytes()
}

func pair(key string, value json.RawMessage) json.RawMessage {
	k, _ := marshal(key)
	return slices.Concat([]byte("{"), k, []byte(":"), value, []byte("}"))
}

// object 是解析出的 JSON 对象，位置都是在整份配置里的字节偏移。
type object struct {
	members     []member
	open, close int
}

// member 是对象的一个成员，start、end 是值的范围。
type member struct {
	key        string
	value      json.RawMessage
	start, end int
}

// decodeObject 解析 data[start:end] 里的 JSON 对象，要求它之后没有别的内容。
func decodeObject(data []byte, start, end int) (object, error) {
	dec := json.NewDecoder(bytes.NewReader(data[start:end]))
	offset := func() int { return start + int(dec.InputOffset()) }
	tok, err := dec.Token()
	if err != nil {
		return object{}, err
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return object{}, errNotObject
	}
	obj := object{open: offset() - 1}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return object{}, err
		}
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return object{}, err
		}
		// RawMessage 就是值本身的字节，不含前后的空白。
		end := offset()
		obj.members = append(obj.members, member{key: tok.(string), value: value, start: end - len(value), end: end})
	}
	if _, err := dec.Token(); err != nil {
		return object{}, err
	}
	obj.close = offset() - 1
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return object{}, errors.New("JSON 对象之后还有内容")
	}
	return obj, nil
}

func (o object) lookup(key string) (member, bool) {
	for _, m := range o.members {
		if m.key == key {
			return m, true
		}
	}
	return member{}, false
}

// editor 在配置原文上替换或插入片段。分行写的对象里，新内容按所在行的缩进、文件的缩进单位与换行符排版；
// 写在一行里的对象，新内容也写成紧凑的一行。
type editor struct {
	data []byte
	unit string
	nl   string
}

func newEditor(data []byte) editor {
	nl := "\n"
	if bytes.Contains(data, []byte("\r\n")) {
		nl = "\r\n"
	}
	return editor{data: data, unit: indentUnit(data), nl: nl}
}

// indentUnit 取第一个缩进行的缩进作为缩进单位：第一个缩进行就是顶层成员所在的行。没有缩进行时用两个空格。
func indentUnit(data []byte) string {
	for line := range bytes.Lines(data) {
		body := bytes.TrimLeft(line, " \t")
		if len(body) < len(line) && len(bytes.TrimSpace(body)) > 0 {
			return string(line[:len(line)-len(body)])
		}
	}
	return "  "
}

// lineIndent 返回 pos 所在行开头的缩进。
func (e editor) lineIndent(pos int) string {
	begin := bytes.LastIndexByte(e.data[:pos], '\n') + 1
	end := begin
	for end < pos && (e.data[end] == ' ' || e.data[end] == '\t') {
		end++
	}
	return string(e.data[begin:end])
}

func (e editor) multiline(o object) bool {
	return bytes.IndexByte(e.data[o.open:o.close], '\n') >= 0
}

// format 排版要写进 o 里的值，prefix 是值所在行的缩进。
func (e editor) format(o object, v json.RawMessage, prefix string) []byte {
	var b bytes.Buffer
	if e.multiline(o) {
		_ = json.Indent(&b, v, prefix, e.unit)
	} else {
		_ = json.Compact(&b, v)
	}
	return bytes.ReplaceAll(b.Bytes(), []byte("\n"), []byte(e.nl))
}

// replace 把 o 的成员 m 的值换成 v。
func (e editor) replace(o object, m member, v json.RawMessage) []byte {
	return e.splice(m.start, m.end, e.format(o, v, e.lineIndent(m.start)))
}

// insert 把 key 追加为 o 的最后一个成员，o 至少有一个成员。
func (e editor) insert(o object, key string, v json.RawMessage) []byte {
	last := o.members[len(o.members)-1]
	k, _ := marshal(key)
	var b bytes.Buffer
	b.WriteByte(',')
	if e.multiline(o) {
		prefix := e.lineIndent(last.start)
		b.WriteString(e.nl + prefix)
		b.Write(k)
		b.WriteString(": ")
		b.Write(e.format(o, v, prefix))
	} else {
		b.Write(k)
		b.WriteByte(':')
		b.Write(e.format(o, v, ""))
	}
	return e.splice(last.end, last.end, b.Bytes())
}

func (e editor) splice(start, end int, text []byte) []byte {
	return slices.Concat(e.data[:start], text, e.data[end:])
}

// marshal 不转义 <、>、&：路径与键原样写回，不变成 \u003c 之类。
func marshal(v any) (json.RawMessage, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(b.Bytes(), "\n"), nil
}

func isNull(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

// writeAtomic 先写同目录的临时文件再改名替换，客户端不会读到写了一半的配置。
func writeAtomic(path string, data []byte, mode fs.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".sniffy-*")
	if err != nil {
		return err
	}
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Chmod(mode)
	}
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
		return fmt.Errorf("写入 %s: %w", path, err)
	}
	return nil
}
