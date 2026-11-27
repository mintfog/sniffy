// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package mcp

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// fakeRelayEnv 让测试二进制的副本充当中继：只睡着，等被杀掉。
const fakeRelayEnv = "SNIFFY_MCP_FAKE_RELAY"

func TestMain(m *testing.M) {
	if os.Getenv(fakeRelayEnv) == "1" {
		time.Sleep(time.Minute)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// TestClientProgramSkipsRelay：对端是被替换掉的中继时，照样认出它并显示拉起它的程序。
func TestClientProgramSkipsRelay(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	relay := filepath.Join(t.TempDir(), "sniffy-mcp")
	if err := os.WriteFile(relay, data, 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(relay)
	cmd.Env = append(os.Environ(), fakeRelayEnv+"=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	if err := os.Remove(relay); err != nil {
		t.Fatal(err)
	}
	self, _, _ = processInfo(os.Getpid())
	if got := clientProgram(cmd.Process.Pid); got != self {
		t.Fatalf("对端是中继时应显示拉起它的 %q，实际 %q", self, got)
	}
}
