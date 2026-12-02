// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package mcp

import (
	"slices"
	"strings"
	"testing"
)

// TestLineBufferSplitsAcrossCalls：跨两次读的帧拼起来再切。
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
