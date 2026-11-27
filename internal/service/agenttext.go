// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package service

import (
	"slices"
	"sync"
	"weak"

	"github.com/mintfog/sniffy/internal/flow"
)

const (
	// agentTextCacheBytes 是缓存的转码、脱敏文本的总长度上限，至少放得下一段 maxSanitizeBodyBytes 的正文。
	agentTextCacheBytes = 64 << 20
	// agentTextCacheMinBytes 以下的文本重算很快，不进缓存；条目因此至多 64 个，线性查找足够。
	agentTextCacheMinBytes = 1 << 20
)

// agentTextKey 标识一段转码、脱敏后的正文文本。Flow 用弱指针，缓存不会让会话本身留在内存里；
// 删除、清空会话时随之丢掉它的文本，被淘汰的会话回收后，它的文本在下一次存取时丢掉。
type agentTextKey struct {
	flow   weak.Pointer[flow.Flow]
	side   string
	size   int64
	path   string
	redact bool
	fields string
}

// agentTextCache 保留最近用过的几段整段文本。Agent 分块读完一段几十 MiB 的结构化正文要调用上千次，
// 每次重新解析、脱敏会反复分配数百 MiB。
type agentTextCache struct {
	mu      sync.Mutex
	minSize int
	maxSize int
	size    int
	entries []agentTextEntry // 最近用过的在末尾
}

type agentTextEntry struct {
	key  agentTextKey
	text string
}

func newAgentTextCache(minSize, maxSize int) *agentTextCache {
	return &agentTextCache{minSize: minSize, maxSize: maxSize}
}

func (c *agentTextCache) get(key agentTextKey) (string, bool) {
	if c == nil {
		return "", false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.dropLocked(func(e agentTextEntry) bool { return e.key.flow.Value() == nil })
	for i, e := range c.entries {
		if e.key == key {
			copy(c.entries[i:], c.entries[i+1:])
			c.entries[len(c.entries)-1] = e
			return e.text, true
		}
	}
	return "", false
}

func (c *agentTextCache) put(key agentTextKey, text string) {
	if c == nil || len(text) < c.minSize || len(text) > c.maxSize {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.dropLocked(func(e agentTextEntry) bool { return e.key == key || e.key.flow.Value() == nil })
	for len(c.entries) > 0 && c.size+len(text) > c.maxSize {
		c.size -= len(c.entries[0].text)
		c.entries = slices.Delete(c.entries, 0, 1)
	}
	c.entries = append(c.entries, agentTextEntry{key: key, text: text})
	c.size += len(text)
}

// drop 丢掉 f 的文本；f 为 nil 时清空。
func (c *agentTextCache) drop(f *flow.Flow) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.dropLocked(func(e agentTextEntry) bool { return f == nil || e.key.flow == weak.Make(f) })
}

func (c *agentTextCache) dropLocked(match func(agentTextEntry) bool) {
	c.entries = slices.DeleteFunc(c.entries, func(e agentTextEntry) bool {
		if match(e) {
			c.size -= len(e.text)
			return true
		}
		return false
	})
}

// cacheTexts 让 b 的转码、脱敏结果进 c 缓存。
func (b *agentBody) cacheTexts(c *agentTextCache, f *flow.Flow, side string) *agentBody {
	b.texts = c
	b.key = agentTextKey{flow: weak.Make(f), side: side, size: b.size, path: b.path}
	return b
}
