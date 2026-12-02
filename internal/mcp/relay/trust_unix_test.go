// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

//go:build !windows

package relay

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestRunRefusesUntrustedDir：别的用户能写的目录里的 socket 可能是别人放的，中继不连。
func TestRunRefusesUntrustedDir(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o777); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "mcp.sock")
	ln := listen(t, path)
	received := make(chan []byte, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		_ = c.SetReadDeadline(time.Now().Add(time.Second))
		b, _ := io.ReadAll(c)
		received <- b
	}()
	var stdout, stderr bytes.Buffer
	code := Run(path, time.Second, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize"}`+"\n"), &stdout, &stderr)
	if code != 1 || !strings.Contains(stderr.String(), "other users can write") {
		t.Fatalf("code %d, stderr %q", code, stderr.String())
	}
	if b := <-received; len(b) != 0 {
		t.Fatalf("核对通过前不应转发: %q", b)
	}
}

// TestCheckSocketDirOwner：属主是别的用户的目录不可信。只有 root 能把目录交给别的用户。
func TestCheckSocketDirOwner(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("需要 root 才能改目录的属主")
	}
	dir := privateDir(t)
	if err := os.Chown(dir, 65534, -1); err != nil {
		t.Fatal(err)
	}
	if err := checkSocketDir(dir); err == nil || !strings.Contains(err.Error(), "belongs to another user") {
		t.Fatalf("err = %v", err)
	}
	if err := checkSocketDir(privateDir(t)); err != nil {
		t.Fatal(err)
	}
}
