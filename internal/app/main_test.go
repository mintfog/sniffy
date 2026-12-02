// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package app

import (
	"flag"
	"io"
	"log"
	"os"
	"testing"
)

// TestMain 在不加 -v 时丢掉日志：引擎与 MCP 每步都记一条，测试失败时整包的输出会被它们淹没。
func TestMain(m *testing.M) {
	flag.Parse()
	if !testing.Verbose() {
		log.SetOutput(io.Discard)
	}
	os.Exit(m.Run())
}
