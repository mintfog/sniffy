// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mintfog/sniffy/internal/core"
)

func writeConfigJSON(t *testing.T, dir string, v map[string]any) {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, configFileName), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestMigrateTunApps(t *testing.T) {
	for _, tc := range []struct {
		name       string
		legacy     map[string]any
		wantNames  []string
		wantActive string // 当前方案的名称，空为「全部」
		wantApps   [][]string
	}{
		{name: "全部抓取、名单为空", legacy: map[string]any{"tunAppMode": "all"}},
		{name: "全部抓取、两份名单都有", legacy: map[string]any{"tunAppMode": "all", "tunIncludeApps": []string{"chrome"}, "tunExcludeApps": []string{"steam"}},
			wantNames: []string{"只抓所选应用", "不抓所选应用"}, wantApps: [][]string{{"chrome"}, {"steam"}}},
		{name: "只抓名单", legacy: map[string]any{"tunAppMode": "include", "tunIncludeApps": []string{"chrome", "curl"}},
			wantNames: []string{"只抓所选应用"}, wantActive: "只抓所选应用", wantApps: [][]string{{"chrome", "curl"}}},
		{name: "名单除外，另一份名单也保留", legacy: map[string]any{"tunAppMode": "exclude", "tunIncludeApps": []string{"chrome"}, "tunExcludeApps": []string{"steam"}},
			wantNames: []string{"只抓所选应用", "不抓所选应用"}, wantActive: "不抓所选应用", wantApps: [][]string{{"chrome"}, {"steam"}}},
		{name: "只抓名单但名单为空", legacy: map[string]any{"tunAppMode": "include"},
			wantNames: []string{"只抓所选应用"}, wantActive: "只抓所选应用", wantApps: [][]string{nil}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			legacy := map[string]any{"port": 9090}
			for k, v := range tc.legacy {
				legacy[k] = v
			}
			writeConfigJSON(t, dir, legacy)
			saved, ok := LoadSaved(dir)
			if !ok || saved.Port != 9090 {
				t.Fatalf("LoadSaved = %+v, %v", saved, ok)
			}
			svc := New(nil, nil, dir, "")
			view := svc.CaptureProfiles()
			var names []string
			var apps [][]string
			for _, p := range view.Profiles[1:] {
				names = append(names, p.Name)
				apps = append(apps, p.Apps)
			}
			if !slices.Equal(names, tc.wantNames) || !slices.EqualFunc(apps, tc.wantApps, slices.Equal) {
				t.Fatalf("迁移出的方案 %q %q，期望 %q %q", names, apps, tc.wantNames, tc.wantApps)
			}
			active := svc.ActiveCaptureProfile()
			if (tc.wantActive == "" && !active.Builtin()) || (tc.wantActive != "" && active.Name != tc.wantActive) {
				t.Fatalf("当前方案 %+v，期望 %q", active, tc.wantActive)
			}
			data, _ := os.ReadFile(filepath.Join(dir, configFileName))
			if strings.Contains(string(data), "tunAppMode") || strings.Contains(string(data), "tunIncludeApps") {
				t.Fatalf("旧字段应已从文件里去掉: %s", data)
			}
			// 再加载一次不能重复迁移。
			if again := New(nil, nil, dir, "").CaptureProfiles(); len(again.Profiles) != len(view.Profiles) || again.Active != view.Active {
				t.Fatalf("重复加载后 %+v，期望 %+v", again, view)
			}
		})
	}
}

func TestLoadDropsInvalidCaptureProfiles(t *testing.T) {
	dir := t.TempDir()
	writeConfigJSON(t, dir, map[string]any{
		"captureProfile": "missing",
		"captureProfiles": []map[string]any{
			{"id": "a1", "name": "工作", "appMode": "include", "apps": []string{"chrome"}, "hosts": []string{"Example.COM"}},
			{"id": "a1", "name": "ID 重复"},
			{"id": "all", "name": "占用内置 ID"},
			{"id": "", "name": "没有 ID"},
			{"id": "b2", "name": "工作"},
			{"id": "c3", "name": "坏主机", "hosts": []string{"a b"}},
			{"id": "d4", "name": "坏模式", "appMode": "only"},
		},
	})
	svc := New(nil, nil, dir, "")
	view := svc.CaptureProfiles()
	if len(view.Profiles) != 2 || view.Active != AllCaptureProfileID {
		t.Fatalf("加载后 %+v", view)
	}
	if p := view.Profiles[1]; p.ID != "a1" || !slices.Equal(p.Hosts, []string{"example.com"}) {
		t.Fatalf("保留的方案未规整: %+v", p)
	}
}

func TestCaptureProfileCRUD(t *testing.T) {
	dir := t.TempDir()
	svc := New(nil, nil, dir, "")
	var applied []CaptureProfile
	svc.SetCaptureScopeApplier(func(p CaptureProfile) { applied = append(applied, p) })
	if len(applied) != 1 || !applied[0].Builtin() {
		t.Fatalf("注入时应下发一次「全部」: %+v", applied)
	}

	work, err := svc.SaveCaptureProfile(CaptureProfile{Name: " 工作 ", Hosts: []string{"https://API.example.com/x", "*.example.org"}})
	if err != nil || work.ID == "" || work.Name != "工作" || work.AppMode != "all" || !slices.Equal(work.Hosts, []string{"api.example.com", "*.example.org"}) {
		t.Fatalf("新建 = %+v, %v", work, err)
	}
	if len(applied) != 1 {
		t.Fatal("改非当前方案不应下发")
	}
	if _, err := svc.SaveCaptureProfile(CaptureProfile{Name: "工作"}); err == nil {
		t.Fatal("重名应当报错")
	}
	for _, bad := range []CaptureProfile{
		{Name: ""}, {Name: strings.Repeat("名", maxCaptureProfileName+1)}, {Name: "x", AppMode: "only"},
		{Name: "x", Apps: []string{"bin/curl"}}, {Name: "x", Hosts: []string{"a b"}},
	} {
		if _, err := svc.SaveCaptureProfile(bad); err == nil {
			t.Errorf("SaveCaptureProfile(%+v) 应当报错", bad)
		}
	}
	if _, err := svc.SaveCaptureProfile(CaptureProfile{ID: AllCaptureProfileID, Name: "x"}); !errors.Is(err, ErrCaptureProfileBuiltin) {
		t.Fatalf("修改内置方案: %v", err)
	}
	if _, err := svc.SaveCaptureProfile(CaptureProfile{ID: "nope", Name: "x"}); !errors.Is(err, ErrCaptureProfileNotFound) {
		t.Fatalf("修改不存在的方案: %v", err)
	}

	if p, err := svc.SetActiveCaptureProfile(work.ID); err != nil || p.ID != work.ID {
		t.Fatalf("切换 = %+v, %v", p, err)
	}
	work.Hosts = []string{"example.net"}
	if _, err := svc.SaveCaptureProfile(work); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetActiveCaptureProfile("nope"); !errors.Is(err, ErrCaptureProfileNotFound) {
		t.Fatalf("切到不存在的方案: %v", err)
	}
	if len(applied) != 3 || !slices.Equal(applied[2].Hosts, []string{"example.net"}) {
		t.Fatalf("切换与修改当前方案都应下发: %+v", applied)
	}
	// 下发的是副本。
	applied[2].Hosts[0] = "mutated"
	if svc.ActiveCaptureProfile().Hosts[0] != "example.net" {
		t.Fatal("下发的方案与存储共享了切片")
	}

	if reloaded := New(nil, nil, dir, "").ActiveCaptureProfile(); reloaded.ID != work.ID || !slices.Equal(reloaded.Hosts, []string{"example.net"}) {
		t.Fatalf("未持久化: %+v", reloaded)
	}

	if err := svc.DeleteCaptureProfile(AllCaptureProfileID); !errors.Is(err, ErrCaptureProfileBuiltin) {
		t.Fatalf("删内置方案: %v", err)
	}
	if err := svc.DeleteCaptureProfile(work.ID); err != nil {
		t.Fatal(err)
	}
	if !svc.ActiveCaptureProfile().Builtin() || len(applied) != 4 || !applied[3].Builtin() {
		t.Fatalf("删掉当前方案后应回到「全部」: %+v", applied)
	}
	if err := svc.DeleteCaptureProfile(work.ID); !errors.Is(err, ErrCaptureProfileNotFound) {
		t.Fatalf("重复删除: %v", err)
	}
}

func TestCaptureProfileLimit(t *testing.T) {
	svc := New(nil, nil, t.TempDir(), "")
	for i := range maxCaptureProfiles {
		if _, err := svc.SaveCaptureProfile(CaptureProfile{Name: fmt.Sprintf("p%d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := svc.SaveCaptureProfile(CaptureProfile{Name: "one more"}); err == nil {
		t.Fatal("超过方案上限应当报错")
	}
	if _, err := svc.SetAppCaptured(filepath.Join(os.TempDir(), "curl"), "curl", true); err == nil {
		t.Fatal("方案已满时右键新建方案应当报错")
	}
}

// 切换到白名单不同的方案时，开着的系统代理要重设（PAC 地址带着白名单摘要）；白名单相同时不动。
func TestCaptureProfileReappliesSystemProxy(t *testing.T) {
	svc := New(nil, nil, t.TempDir(), "")
	svc.UpdateConfig(map[string]any{"systemProxy": true})
	sets := 0
	svc.SetSystemProxyApplier(func(on bool) error {
		if on {
			sets++
		}
		return nil
	})
	a, _ := svc.SaveCaptureProfile(CaptureProfile{Name: "a", Hosts: []string{"example.com"}})
	b, _ := svc.SaveCaptureProfile(CaptureProfile{Name: "b", AppMode: "include", Apps: []string{"chrome"}, Hosts: []string{"example.com"}})
	_, _ = svc.SetActiveCaptureProfile(a.ID)
	_, _ = svc.SetActiveCaptureProfile(b.ID)
	_, _ = svc.SetActiveCaptureProfile(AllCaptureProfileID)
	if sets != 2 {
		t.Fatalf("重设系统代理 %d 次，期望 2", sets)
	}
	svc.UpdateConfig(map[string]any{"systemProxy": false})
	sets = 0
	_, _ = svc.SetActiveCaptureProfile(a.ID)
	if sets != 0 {
		t.Fatal("系统代理关着时不应设置")
	}
}

// 切换方案后重设系统代理失败：撤销接管、关闭开关并通知界面，方案照常切换。
func TestCaptureProfileSystemProxyFailure(t *testing.T) {
	bus := core.NewEventBus()
	events, unsubscribe := bus.Subscribe()
	defer unsubscribe()
	svc := New(nil, bus, t.TempDir(), "")
	svc.UpdateConfig(map[string]any{"systemProxy": true})
	var applied []bool
	svc.SetSystemProxyApplier(func(on bool) error {
		applied = append(applied, on)
		if on {
			return errors.New("networksetup 失败")
		}
		return nil
	})
	a, _ := svc.SaveCaptureProfile(CaptureProfile{Name: "a", Hosts: []string{"example.com"}})
	if _, err := svc.SetActiveCaptureProfile(a.ID); err != nil {
		t.Fatalf("方案切换应当成功：%v", err)
	}
	if !slices.Equal(applied, []bool{true, false}) {
		t.Fatalf("系统代理设置顺序 %v，期望先接管失败再撤销", applied)
	}
	if svc.Config().SystemProxy {
		t.Fatal("重设失败后开关应当关闭")
	}
	if svc.ActiveCaptureProfile().ID != a.ID {
		t.Fatal("方案应当已切换")
	}
	for {
		select {
		case e := <-events:
			if e.Type == core.EventSystemProxy {
				if e.Payload != false {
					t.Fatalf("事件载荷 %v，期望 false", e.Payload)
				}
				return
			}
		default:
			t.Fatal("没有发出系统代理开关变化的事件")
		}
	}
}

// TestSetAppCaptured 覆盖会话右键的「只抓 / 不抓这个应用」对当前方案的改动。
func TestSetAppCaptured(t *testing.T) {
	// 各平台都是绝对路径：chromeDir 下是这条会话的进程 chrome。
	googleDir := filepath.Join(os.TempDir(), "sniffy-apps-google")
	chromeDir := filepath.Join(googleDir, "chrome")
	chrome := filepath.Join(chromeDir, "chrome")
	type state struct {
		mode string
		apps []string
	}
	for _, tc := range []struct {
		name    string
		before  state
		capture bool
		want    state
	}{
		{name: "只抓名单时只抓", before: state{"include", []string{"curl"}}, capture: true, want: state{"include", []string{"curl", "chrome"}}},
		{name: "已在只抓名单里，写法不同也不重复加", before: state{"include", []string{chromeDir}}, capture: true, want: state{"include", []string{chromeDir}}},
		{name: "只抓名单时不抓，移出选中它的全部项", before: state{"include", []string{"chrome", "curl", googleDir}}, capture: false, want: state{"include", []string{"curl"}}},
		{name: "排除名单时不抓", before: state{"exclude", []string{"steam"}}, capture: false, want: state{"exclude", []string{"steam", "chrome"}}},
		{name: "排除名单时只抓，移出选中它的项", before: state{"exclude", []string{"steam", "chrome"}}, capture: true, want: state{"exclude", []string{"steam"}}},
		{name: "不限应用时只抓，旧名单不生效", before: state{"all", []string{"steam"}}, capture: true, want: state{"include", []string{"chrome"}}},
		{name: "不限应用时不抓", before: state{"all", nil}, capture: false, want: state{"exclude", []string{"chrome"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := New(nil, nil, t.TempDir(), "")
			p, err := svc.SaveCaptureProfile(CaptureProfile{Name: "p", AppMode: tc.before.mode, Apps: tc.before.apps, Hosts: []string{"example.com"}})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := svc.SetActiveCaptureProfile(p.ID); err != nil {
				t.Fatal(err)
			}
			var applied CaptureProfile
			svc.SetCaptureScopeApplier(func(p CaptureProfile) { applied = p })
			change, err := svc.SetAppCaptured(chrome, "chrome", tc.capture)
			if err != nil || change.App != "chrome" || change.Created {
				t.Fatalf("SetAppCaptured = %+v, %v", change, err)
			}
			got := state{change.Profile.AppMode, change.Profile.Apps}
			if got.mode != tc.want.mode || !slices.Equal(got.apps, tc.want.apps) || !slices.Equal(change.Profile.Hosts, []string{"example.com"}) {
				t.Fatalf("改后 %+v，期望 %+v", change.Profile, tc.want)
			}
			if !applied.equal(change.Profile) {
				t.Fatalf("下发 %+v，期望 %+v", applied, change.Profile)
			}
		})
	}
}

func TestSetAppCapturedCreatesProfile(t *testing.T) {
	svc := New(nil, nil, t.TempDir(), "")
	if _, err := svc.SaveCaptureProfile(CaptureProfile{Name: "chrome"}); err != nil {
		t.Fatal(err)
	}
	change, err := svc.SetAppCaptured(filepath.Join(os.TempDir(), "chrome"), "chrome", false)
	if err != nil || !change.Created || change.Profile.Name != "chrome 2" || change.Profile.AppMode != "exclude" || !slices.Equal(change.Profile.Apps, []string{"chrome"}) {
		t.Fatalf("SetAppCaptured = %+v, %v", change, err)
	}
	if svc.ActiveCaptureProfile().ID != change.Profile.ID {
		t.Fatal("新建的方案应设为当前方案")
	}
}

func TestSetAppCapturedRejects(t *testing.T) {
	svc := New(nil, nil, t.TempDir(), "")
	for _, name := range []string{"", "PID_4321"} {
		if _, err := svc.SetAppCaptured("", name, true); err == nil || len(svc.CaptureProfiles().Profiles) != 1 {
			t.Fatalf("进程名 %q：没有进程信息时应返回错误、不改方案: %v", name, err)
		}
	}
	// 只有进程名、名字里带分隔符：条目进不了名单。
	for _, capture := range []bool{true, false} {
		if _, err := svc.SetAppCaptured("", "foo/bar", capture); err == nil || len(svc.CaptureProfiles().Profiles) != 1 {
			t.Fatalf("capture=%v：条目无效时应返回错误、不改方案: %v", capture, err)
		}
	}
	full := make([]string, 256)
	for i := range full {
		full[i] = fmt.Sprintf("app%d", i)
	}
	p, err := svc.SaveCaptureProfile(CaptureProfile{Name: "满", AppMode: "include", Apps: full})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = svc.SetActiveCaptureProfile(p.ID)
	if _, err := svc.SetAppCaptured(filepath.Join(os.TempDir(), "curl"), "curl", true); err == nil || len(svc.ActiveCaptureProfile().Apps) != 256 {
		t.Fatalf("名单已满时应返回错误、不改名单: %v", err)
	}
}
