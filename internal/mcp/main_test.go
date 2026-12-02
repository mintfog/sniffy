// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package mcp

import (
	"flag"
	"io"
	"log"
	"os"
	"testing"
	"time"
)

// fakeRelayEnv 让测试二进制的副本充当中继：只睡着，等被杀掉。
const fakeRelayEnv = "SNIFFY_MCP_FAKE_RELAY"

// TestMain 在不加 -v 时丢掉日志：每次连接、调用与审计各记一条，测试失败时整包的输出会被它们淹没。
func TestMain(m *testing.M) {
	if os.Getenv(fakeRelayEnv) == "1" {
		time.Sleep(time.Minute)
		os.Exit(0)
	}
	flag.Parse()
	if !testing.Verbose() {
		log.SetOutput(io.Discard)
	}
	os.Exit(m.Run())
}
