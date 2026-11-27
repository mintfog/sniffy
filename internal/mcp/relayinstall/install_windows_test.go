// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package relayinstall

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// runningEnv 让测试二进制的副本充当运行中的中继：只睡着，等被杀掉。
const runningEnv = "SNIFFY_RELAYINSTALL_RUNNING"

func TestMain(m *testing.M) {
	if os.Getenv(runningEnv) == "1" {
		time.Sleep(time.Minute)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// TestReplaceRunningRelayOnWindows：真的运行着旧中继时，新的照样装上去，旧的挪开后等它退出再清理。
func TestReplaceRunningRelayOnWindows(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	target := filepath.Join(dir, "bin", "sniffy-mcp.exe")
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, data, 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(target)
	cmd.Env = append(os.Environ(), runningEnv+"=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := false
	stop := func() {
		if !exited {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			exited = true
		}
	}
	t.Cleanup(stop)

	bundled := filepath.Join(dir, "sniffy-mcp.exe")
	write(t, bundled, "new")
	if err := Install(bundled, target); err != nil {
		t.Fatalf("运行中的中继应能被替换: %v", err)
	}
	if read(t, target) != "new" {
		t.Fatal("新中继没有就位")
	}
	if old := movedAway(t, target); len(old) != 1 {
		t.Fatalf("运行中的旧中继应挪开留着，实际 %v", old)
	}

	Cleanup(target)
	if old := movedAway(t, target); len(old) != 1 {
		t.Fatalf("旧中继还在运行，Cleanup 不应删掉它，实际 %v", old)
	}
	stop()
	Cleanup(target)
	if old := movedAway(t, target); len(old) != 0 {
		t.Fatalf("旧中继退出后应被清理，实际 %v", old)
	}
}

func movedAway(t *testing.T, target string) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Dir(target))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), filepath.Base(target)+oldSuffix) {
			names = append(names, e.Name())
		}
	}
	return names
}
