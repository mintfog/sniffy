// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

//go:build !windows

package platform

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRestrictToOwner(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "d")
	file := filepath.Join(t.TempDir(), "f")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]os.FileMode{dir: 0o700, file: 0o600} {
		if err := RestrictToOwner(path); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != want {
			t.Errorf("%s 权限 %o，应为 %o", path, got, want)
		}
	}
}

func TestOwnedByCurrentUser(t *testing.T) {
	t.Parallel()
	if owned, err := OwnedByCurrentUser(t.TempDir()); err != nil || !owned {
		t.Fatalf("新建的目录应属于当前用户: %v, %v", owned, err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink("/", link); err != nil {
		t.Fatal(err)
	}
	// 看的是链接本身，不是它指向的目录。
	if owned, err := OwnedByCurrentUser(link); err != nil || !owned {
		t.Fatalf("链接本身属于当前用户: %v, %v", owned, err)
	}
	if os.Getuid() != 0 {
		if owned, err := OwnedByCurrentUser("/"); err != nil || owned {
			t.Fatalf("/ 不属于当前用户: %v, %v", owned, err)
		}
	}
}

func TestOwnerOnly(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for perm, want := range map[os.FileMode]bool{0o700: true, 0o750: false, 0o701: false} {
		if err := os.Chmod(dir, perm); err != nil {
			t.Fatal(err)
		}
		if got, err := OwnerOnly(dir); err != nil || got != want {
			t.Errorf("%04o: OwnerOnly = %v, %v", perm, got, err)
		}
	}
}
