// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package socketpath

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
)

func TestPathOverride(t *testing.T) {
	abs := filepath.Join(t.TempDir(), "x", "..", "custom.sock")
	t.Setenv(EnvVar, abs)
	got, err := Path()
	if err != nil || got != filepath.Clean(abs) {
		t.Fatalf("Path() = %q, %v; want %q", got, err, filepath.Clean(abs))
	}
	t.Setenv(EnvVar, "relative.sock")
	if _, err := Path(); err == nil {
		t.Fatal("a relative override must be rejected")
	}
}

func TestPathDefault(t *testing.T) {
	t.Setenv(EnvVar, "")
	base := t.TempDir()
	var want string
	switch runtime.GOOS {
	case "windows":
		t.Setenv("TEMP", base)
		want = filepath.Join(base, "sniffy", "mcp.sock")
	case "darwin":
		t.Setenv("TMPDIR", base)
		want = filepath.Join(base, "sniffy", "mcp.sock")
	default:
		t.Setenv("XDG_RUNTIME_DIR", base)
		want = filepath.Join(base, "sniffy", "mcp.sock")
	}
	if got, err := Path(); err != nil || got != want {
		t.Fatalf("Path() = %q, %v; want %q", got, err, want)
	}
	if runtime.GOOS == "linux" {
		t.Setenv("XDG_RUNTIME_DIR", "")
		want := "/tmp/sniffy-" + strconv.Itoa(os.Getuid()) + "/mcp.sock"
		if got, err := Path(); err != nil || got != want {
			t.Fatalf("Path() without XDG_RUNTIME_DIR = %q, %v; want %q", got, err, want)
		}
	}
}
