// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package mcp

import (
	"maps"
	"slices"
	"strings"
	"testing"
)

// TestTrackFrame：请求记下，答复与取消通知去掉，通知与服务端发出的请求不算。
func TestTrackFrame(t *testing.T) {
	pending := map[string]bool{}
	in := func(s string) { trackFrame([]byte(s), pending, true) }
	out := func(s string) { trackFrame([]byte(s), pending, false) }
	in(`{"jsonrpc":"2.0","id":1,"method":"tools/call"}`)
	in(`{"jsonrpc":"2.0","id":"a","method":"tools/call"}`)
	in(`{"jsonrpc":"2.0","id":3,"method":"tools/list"}`)
	in(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	in(`{"jsonrpc":"2.0","id":9,"result":{}}`)
	out(`{"jsonrpc":"2.0","id":7,"method":"roots/list"}`)
	out(`{"jsonrpc":"2.0","id": 1,"result":{}}`)
	in(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":"a"}}`)
	in(`not json`)
	if got := slices.Sorted(maps.Keys(pending)); !slices.Equal(got, []string{"3"}) {
		t.Fatalf("未答复的请求 = %v", got)
	}
}

// TestLineBufferSplitsAcrossCalls：跨两次读写的帧拼起来再切。
func TestLineBufferSplitsAcrossCalls(t *testing.T) {
	var l lineBuffer
	var got []string
	for _, chunk := range []string{`{"a":`, `1}` + "\n" + `{"b"`, `:2}` + "\n\n"} {
		for _, line := range l.lines([]byte(chunk)) {
			got = append(got, string(line))
		}
	}
	if want := []string{`{"a":1}`, `{"b":2}`, ``}; !slices.Equal(got, want) {
		t.Fatalf("lines = %q, want %q", got, want)
	}
	if strings.Contains(string(l.partial), "b") {
		t.Fatalf("残留 %q", l.partial)
	}
}
