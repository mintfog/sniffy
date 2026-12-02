// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package relayinstall

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestInstallAndInspect：没装时 missing，装上后 current 且可执行，随包的变了是 outdated。
func TestInstallAndInspect(t *testing.T) {
	dir := t.TempDir()
	bundled, target := filepath.Join(dir, "app", "sniffy-mcp"), filepath.Join(dir, "home", ".sniffy", "bin", "sniffy-mcp")
	write(t, bundled, "v1")
	if st := Inspect(bundled, target); st.State != StateMissing || !st.Bundled || st.Path != target || st.Error != "" {
		t.Fatalf("没装时: %+v", st)
	}
	if err := Install(bundled, target); err != nil {
		t.Fatal(err)
	}
	if st := Inspect(bundled, target); st.State != StateCurrent {
		t.Fatalf("装上后: %+v", st)
	}
	info, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o111 == 0 {
		t.Fatalf("装上的中继应可执行: %v", info.Mode())
	}
	write(t, bundled, "v2")
	if st := Inspect(bundled, target); st.State != StateOutdated {
		t.Fatalf("同样大小、内容不同时: %+v", st)
	}
	write(t, bundled, "v10")
	if st := Inspect(bundled, target); st.State != StateOutdated {
		t.Fatalf("大小不同时: %+v", st)
	}
	if st := Inspect("", target); st.State != StateInstalled || st.Bundled {
		t.Fatalf("开发构建: %+v", st)
	}
	if err := Install("", target); err == nil {
		t.Fatal("没有随包的中继时应报错")
	}
	tmps, _ := filepath.Glob(filepath.Join(filepath.Dir(target), ".sniffy-mcp-*"))
	if len(tmps) != 0 {
		t.Fatalf("不应留下临时文件: %v", tmps)
	}
}

// TestInspector：两份中继的大小与修改时间没变时沿用上次的结论，任一份变了就重新比对。
func TestInspector(t *testing.T) {
	dir := t.TempDir()
	bundled, target := filepath.Join(dir, "app", "sniffy-mcp"), filepath.Join(dir, "bin", "sniffy-mcp")
	write(t, bundled, "v1")
	in := NewInspector(bundled, target)
	if st := in.Inspect(); st.State != StateMissing {
		t.Fatalf("没装时: %+v", st)
	}
	if err := Install(bundled, target); err != nil {
		t.Fatal(err)
	}
	if st := in.Inspect(); st.State != StateCurrent {
		t.Fatalf("装上后: %+v", st)
	}

	// 内容变了而大小与修改时间照旧：沿用结论，说明没有重新读文件。
	info, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	write(t, target, "v2")
	if err := os.Chtimes(target, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if st := in.Inspect(); st.State != StateCurrent {
		t.Fatalf("文件信息没变时应沿用结论: %+v", st)
	}

	later := info.ModTime().Add(time.Second)
	if err := os.Chtimes(target, later, later); err != nil {
		t.Fatal(err)
	}
	if st := in.Inspect(); st.State != StateOutdated {
		t.Fatalf("已安装的变了: %+v", st)
	}
	write(t, bundled, "v2")
	if err := os.Chtimes(bundled, later.Add(time.Second), later.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if st := in.Inspect(); st.State != StateCurrent {
		t.Fatalf("随包的变了: %+v", st)
	}
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	if st := in.Inspect(); st.State != StateMissing {
		t.Fatalf("删掉后: %+v", st)
	}
}

// TestSync：只替换已安装且不一致的，没安装过的不装。
func TestSync(t *testing.T) {
	dir := t.TempDir()
	bundled, target := filepath.Join(dir, "sniffy-mcp"), filepath.Join(dir, "bin", "sniffy-mcp")
	write(t, bundled, "v1")
	if replaced, err := Sync(bundled, target); replaced || err != nil {
		t.Fatalf("没安装过时不应装: %v %v", replaced, err)
	}
	if _, err := os.Stat(target); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("没安装过时不应装: %v", err)
	}
	write(t, target, "v1")
	if replaced, err := Sync(bundled, target); replaced || err != nil {
		t.Fatalf("一致时不应替换: %v %v", replaced, err)
	}
	write(t, bundled, "v2")
	if replaced, err := Sync(bundled, target); !replaced || err != nil || read(t, target) != "v2" {
		t.Fatalf("不一致时应替换: %v %v", replaced, err)
	}
	if replaced, err := Sync("", target); replaced || err != nil {
		t.Fatalf("开发构建不应替换: %v %v", replaced, err)
	}
}

// TestReplaceRunningRelay：模拟 Windows 上运行中的 exe 不能被覆盖、只能改名，新的照样放上去；
// 挪开后放新文件也失败时把旧的放回去。
func TestReplaceRunningRelay(t *testing.T) {
	dir := t.TempDir()
	bundled, target := filepath.Join(dir, "sniffy-mcp"), filepath.Join(dir, "bin", "sniffy-mcp")
	write(t, bundled, "new")
	write(t, target, "old")
	t.Cleanup(func() { rename = os.Rename })

	var movedAway bool
	rename = func(src, dst string) error {
		if _, err := os.Stat(dst); err == nil {
			return errors.New("文件正在使用")
		}
		movedAway = movedAway || src == target
		return os.Rename(src, dst)
	}
	if err := Install(bundled, target); err != nil {
		t.Fatal(err)
	}
	if read(t, target) != "new" || !movedAway {
		t.Fatalf("应挪开旧的放上新的: %q，挪开 %v", read(t, target), movedAway)
	}

	write(t, bundled, "newer")
	rename = func(src, dst string) error {
		// 只拒绝把新文件放上去，把挪开的旧文件放回去照常成功。
		if dst == target && !strings.HasPrefix(src, target+oldSuffix) {
			return errors.New("文件正在使用")
		}
		return os.Rename(src, dst)
	}
	if err := Install(bundled, target); err == nil {
		t.Fatal("放不上新文件时应报错")
	}
	if read(t, target) != "new" {
		t.Fatalf("放不上新文件时应把旧的放回去: %q", read(t, target))
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(target), ".sniffy-mcp-*")); len(left) != 0 {
		t.Fatalf("失败时不应留下临时文件: %v", left)
	}
}

// TestCleanup：删掉挪开的旧中继，不碰中继本身。
func TestCleanup(t *testing.T) {
	// 目录名里的 [ 会被 Glob 当成字符类。
	target := filepath.Join(t.TempDir(), "kia [home]", "sniffy-mcp")
	write(t, target, "v1")
	write(t, target+oldSuffix+"a", "v0")
	write(t, target+oldSuffix+"b", "v0")
	write(t, filepath.Join(filepath.Dir(target), "other"+oldSuffix+"c"), "x")
	Cleanup(target)
	entries, _ := os.ReadDir(filepath.Dir(target))
	var left []string
	for _, e := range entries {
		left = append(left, e.Name())
	}
	if want := []string{"other" + oldSuffix + "c", "sniffy-mcp"}; !slices.Equal(left, want) {
		t.Fatalf("应只删掉挪开的旧中继，剩下 %v", left)
	}
	if read(t, target) != "v1" {
		t.Fatal("不应碰中继本身")
	}
}

func TestWSLPath(t *testing.T) {
	for in, want := range map[string]string{
		`C:\Users\kia\.sniffy\bin\sniffy-mcp.exe`: "/mnt/c/Users/kia/.sniffy/bin/sniffy-mcp.exe",
		`d:/tools/sniffy-mcp.exe`:                 "/mnt/d/tools/sniffy-mcp.exe",
		"/home/kia/.sniffy/bin/sniffy-mcp":        "",
		`\\server\share\sniffy-mcp.exe`:           "",
		`C:`:                                      "",
		`1:\x`:                                    "",
	} {
		if got := WSLPath(in); got != want {
			t.Errorf("WSLPath(%q) = %q，应为 %q", in, got, want)
		}
	}
}
