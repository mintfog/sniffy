// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package service

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/mintfog/sniffy/internal/capturescope"
	"github.com/mintfog/sniffy/internal/core"
	"github.com/mintfog/sniffy/internal/procinfo"
	"github.com/mintfog/sniffy/pkg/process"
)

// AllCaptureProfileID 是内置方案「全部」的 ID：不限应用、不限主机，不落盘、不可编辑、不可删除。
const AllCaptureProfileID = "all"

const (
	maxCaptureProfiles     = 64
	maxCaptureProfileName  = 64
	captureProfileIDLength = 8
)

var (
	ErrCaptureProfileNotFound = errors.New("抓取范围方案不存在")
	ErrCaptureProfileBuiltin  = errors.New("内置方案「全部」不能修改或删除")
)

// CaptureProfile 是一个抓取范围方案：经三个入口（代理端口、系统代理、虚拟网卡）的流量只有同时满足应用条件与
// 主机白名单的才解密、过插件与规则、记录，其余原样转发。
type CaptureProfile struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// AppMode 取 "all"（不限应用）、"include"（只抓 Apps 里的应用）、"exclude"（Apps 里的应用除外）。
	// 局域网设备经代理端口接入时查不到所属进程，不受应用条件约束。
	AppMode string `json:"appMode"`
	// Apps 的每项是程序名或绝对路径，匹配规则见 process.AppSet。AppMode 为 "all" 时保留但不生效。
	Apps []string `json:"apps,omitempty"`
	// Hosts 是主机白名单，为空表示不限主机，写法见 capturescope.Scope.HostAllows。
	Hosts []string `json:"hosts,omitempty"`
}

// Builtin 报告是否内置方案「全部」。
func (p CaptureProfile) Builtin() bool { return p.ID == AllCaptureProfileID }

// Unrestricted 报告方案是否不限应用也不限主机。
func (p CaptureProfile) Unrestricted() bool {
	return p.AppMode == procinfo.AppScopeAll && len(p.Hosts) == 0
}

func allCaptureProfile() CaptureProfile {
	return CaptureProfile{ID: AllCaptureProfileID, AppMode: procinfo.AppScopeAll}
}

func (p CaptureProfile) clone() CaptureProfile {
	p.Apps = slices.Clone(p.Apps)
	p.Hosts = slices.Clone(p.Hosts)
	return p
}

func (p CaptureProfile) equal(o CaptureProfile) bool {
	return p.ID == o.ID && p.Name == o.Name && p.AppMode == o.AppMode && slices.Equal(p.Apps, o.Apps) && slices.Equal(p.Hosts, o.Hosts)
}

func cloneCaptureProfiles(ps []CaptureProfile) []CaptureProfile {
	if ps == nil {
		return nil
	}
	out := make([]CaptureProfile, len(ps))
	for i, p := range ps {
		out[i] = p.clone()
	}
	return out
}

// CaptureProfiles 是全部方案与当前方案。Profiles 的首项是内置的「全部」。
type CaptureProfiles struct {
	Active   string           `json:"active"`
	Profiles []CaptureProfile `json:"profiles"`
}

// activeCaptureProfile 返回 c 的当前方案，找不到时为「全部」。
func (c AppConfig) activeCaptureProfile() CaptureProfile {
	if i := captureProfileIndex(c.CaptureProfiles, c.CaptureProfile); i >= 0 {
		return c.CaptureProfiles[i].clone()
	}
	return allCaptureProfile()
}

func captureProfileIndex(ps []CaptureProfile, id string) int {
	return slices.IndexFunc(ps, func(p CaptureProfile) bool { return p.ID == id })
}

// normalizeCaptureProfile 校验并规整方案的名称、应用条件与主机白名单，不处理 ID 与名称重复。
func normalizeCaptureProfile(p CaptureProfile) (CaptureProfile, error) {
	p.Name = strings.TrimSpace(p.Name)
	if p.Name == "" {
		return p, errors.New("方案名称不能为空")
	}
	if utf8.RuneCountInString(p.Name) > maxCaptureProfileName {
		return p, fmt.Errorf("方案名称最多 %d 个字符", maxCaptureProfileName)
	}
	switch p.AppMode {
	case "":
		p.AppMode = procinfo.AppScopeAll
	case procinfo.AppScopeAll, procinfo.AppScopeInclude, procinfo.AppScopeExclude:
	default:
		return p, fmt.Errorf("应用条件 %q 无效", p.AppMode)
	}
	apps, err := process.NormalizeAppEntries(p.Apps)
	if err != nil {
		return p, err
	}
	hosts, err := capturescope.NormalizeHosts(p.Hosts)
	if err != nil {
		return p, err
	}
	p.Apps, p.Hosts = apps, hosts
	return p, nil
}

func newCaptureProfileID(taken []CaptureProfile) string {
	for {
		b := make([]byte, captureProfileIDLength/2)
		_, _ = rand.Read(b)
		id := hex.EncodeToString(b)
		if captureProfileIndex(taken, id) < 0 {
			return id
		}
	}
}

func captureProfileNameTaken(ps []CaptureProfile, name, exceptID string) bool {
	return slices.ContainsFunc(ps, func(p CaptureProfile) bool {
		return p.ID != exceptID && strings.EqualFold(p.Name, name)
	})
}

// uniqueCaptureProfileName 在 name 已被占用时依次加上「 2」「 3」…
func uniqueCaptureProfileName(ps []CaptureProfile, name string) string {
	candidate := name
	for i := 2; captureProfileNameTaken(ps, candidate, ""); i++ {
		candidate = fmt.Sprintf("%s %d", name, i)
	}
	return candidate
}

// normalizeCaptureProfiles 在加载时丢掉无效、ID 重复或名称重复的方案与超出上限的部分，当前方案找不到时回到
// 「全部」。报告是否有改动。
func normalizeCaptureProfiles(c *AppConfig) bool {
	changed := false
	var kept []CaptureProfile
	for _, p := range c.CaptureProfiles {
		n, err := normalizeCaptureProfile(p)
		if err != nil || p.ID == "" || p.ID == AllCaptureProfileID || captureProfileIndex(kept, p.ID) >= 0 ||
			captureProfileNameTaken(kept, n.Name, "") || len(kept) == maxCaptureProfiles {
			changed = true
			continue
		}
		changed = changed || !n.equal(p)
		kept = append(kept, n)
	}
	c.CaptureProfiles = kept
	if c.CaptureProfile != "" && captureProfileIndex(c.CaptureProfiles, c.CaptureProfile) < 0 {
		c.CaptureProfile = ""
		changed = true
	}
	return changed
}

// legacyTunApps 是旧版只作用于虚拟网卡的按应用抓取设置，加载时迁移成方案。
type legacyTunApps struct {
	TunAppMode     string   `json:"tunAppMode"`
	TunIncludeApps []string `json:"tunIncludeApps"`
	TunExcludeApps []string `json:"tunExcludeApps"`
}

// migrateTunApps 把旧设置迁移成方案：用着的那份名单生成一个方案并设为当前方案，另一份名单非空时也生成一个。
// 报告文件里是否有旧字段（有就要写回，去掉它们）。
func migrateTunApps(c *AppConfig, l legacyTunApps) bool {
	if l.TunAppMode == "" && l.TunIncludeApps == nil && l.TunExcludeApps == nil {
		return false
	}
	for _, m := range []struct {
		mode, name string
		apps       []string
	}{
		{procinfo.AppScopeInclude, "只抓所选应用", l.TunIncludeApps},
		{procinfo.AppScopeExclude, "不抓所选应用", l.TunExcludeApps},
	} {
		active := l.TunAppMode == m.mode
		if !active && len(m.apps) == 0 {
			continue
		}
		p, err := normalizeCaptureProfile(CaptureProfile{Name: m.name, AppMode: m.mode, Apps: m.apps})
		if err != nil {
			// 旧名单按同样的规则校验过，只有手改的文件会走到这里：保留模式，丢掉名单。
			p = CaptureProfile{Name: m.name, AppMode: m.mode}
		}
		p.ID = newCaptureProfileID(c.CaptureProfiles)
		p.Name = uniqueCaptureProfileName(c.CaptureProfiles, p.Name)
		c.CaptureProfiles = append(c.CaptureProfiles, p)
		if active {
			c.CaptureProfile = p.ID
		}
	}
	return true
}

// ---- Service ----

// SetCaptureScopeApplier 注入下发器并立即应用当前方案，与配置更新串行执行。下发的是方案的副本。
func (s *Service) SetCaptureScopeApplier(fn func(CaptureProfile)) {
	s.applyMu.Lock()
	defer s.applyMu.Unlock()
	s.applyCaptureScope = fn
	if fn != nil {
		fn(s.cfg.get().activeCaptureProfile())
	}
}

// CaptureProfiles 返回全部方案（首项是内置的「全部」）与当前方案的 ID。
func (s *Service) CaptureProfiles() CaptureProfiles {
	c := s.cfg.get()
	active := c.activeCaptureProfile()
	return CaptureProfiles{Active: active.ID, Profiles: append([]CaptureProfile{allCaptureProfile()}, c.CaptureProfiles...)}
}

// ActiveCaptureProfile 返回当前方案。
func (s *Service) ActiveCaptureProfile() CaptureProfile { return s.cfg.get().activeCaptureProfile() }

// SaveCaptureProfile 新建（p.ID 为空）或修改方案，返回规整后的方案。名称与已有方案重复（不区分大小写）、
// 超过方案数上限、内容不合要求时报错，什么都不改。
func (s *Service) SaveCaptureProfile(p CaptureProfile) (CaptureProfile, error) {
	if p.Builtin() {
		return p, ErrCaptureProfileBuiltin
	}
	n, err := normalizeCaptureProfile(p)
	if err != nil {
		return p, err
	}
	err = s.mutateCaptureProfiles(func(c *AppConfig) error {
		if captureProfileNameTaken(c.CaptureProfiles, n.Name, n.ID) {
			return fmt.Errorf("已有名为「%s」的方案", n.Name)
		}
		if n.ID == "" {
			if len(c.CaptureProfiles) >= maxCaptureProfiles {
				return fmt.Errorf("最多 %d 个方案", maxCaptureProfiles)
			}
			n.ID = newCaptureProfileID(c.CaptureProfiles)
			c.CaptureProfiles = append(c.CaptureProfiles, n)
			return nil
		}
		i := captureProfileIndex(c.CaptureProfiles, n.ID)
		if i < 0 {
			return ErrCaptureProfileNotFound
		}
		c.CaptureProfiles[i] = n
		return nil
	})
	return n.clone(), err
}

// DeleteCaptureProfile 删除方案；删的是当前方案时回到「全部」。
func (s *Service) DeleteCaptureProfile(id string) error {
	if id == AllCaptureProfileID {
		return ErrCaptureProfileBuiltin
	}
	return s.mutateCaptureProfiles(func(c *AppConfig) error {
		i := captureProfileIndex(c.CaptureProfiles, id)
		if i < 0 {
			return ErrCaptureProfileNotFound
		}
		c.CaptureProfiles = slices.Delete(c.CaptureProfiles, i, i+1)
		if c.CaptureProfile == id {
			c.CaptureProfile = ""
		}
		return nil
	})
}

// SetActiveCaptureProfile 切换当前方案，只影响此后的新连接。
func (s *Service) SetActiveCaptureProfile(id string) (CaptureProfile, error) {
	var active CaptureProfile
	err := s.mutateCaptureProfiles(func(c *AppConfig) error {
		if id == AllCaptureProfileID {
			c.CaptureProfile = ""
		} else if captureProfileIndex(c.CaptureProfiles, id) < 0 {
			return ErrCaptureProfileNotFound
		} else {
			c.CaptureProfile = id
		}
		active = c.activeCaptureProfile()
		return nil
	})
	return active, err
}

// AppCaptureChange 是会话右键「只抓 / 不抓这个应用」的结果：加入或移出应用名单的条目、改后的当前方案，
// 以及当前方案是否为此新建。
type AppCaptureChange struct {
	App     string         `json:"app"`
	Profile CaptureProfile `json:"profile"`
	Created bool           `json:"created"`
}

// SetAppCaptured 按会话右键的「只抓这个应用」（capture 为 true）或「不抓这个应用」改当前方案的应用条件。进程由
// 可执行文件 path 与进程名 name 指明，条目取 process.AppEntry。
//
// 当前方案是「全部」时新建一个以该条目命名的方案（只抓它或不抓它）并切换过去。否则：只抓时，只抓名单的方案把它
// 加入名单，名单除外的方案把选中它的项移出名单，不限应用的方案改为只抓它；不抓时反过来。名单里已有选中它的项
// （写法不同也算）时不再加入。改后的名单不合要求时报错，什么都不改。
func (s *Service) SetAppCaptured(path, name string, capture bool) (AppCaptureChange, error) {
	entry := process.AppEntry(path, name)
	if entry == "" {
		return AppCaptureChange{}, errors.New("这条会话没有进程信息")
	}
	selects := func(e string) bool { return process.NewAppSet([]string{e}).Match(path, name) }
	add, remove := procinfo.AppScopeInclude, procinfo.AppScopeExclude
	if !capture {
		add, remove = remove, add
	}

	change := AppCaptureChange{App: entry}
	err := s.mutateCaptureProfiles(func(c *AppConfig) error {
		i := captureProfileIndex(c.CaptureProfiles, c.CaptureProfile)
		if i < 0 {
			if len(c.CaptureProfiles) >= maxCaptureProfiles {
				return fmt.Errorf("最多 %d 个方案", maxCaptureProfiles)
			}
			p, err := normalizeCaptureProfile(CaptureProfile{Name: uniqueCaptureProfileName(c.CaptureProfiles, entry), AppMode: add, Apps: []string{entry}})
			if err != nil {
				return err
			}
			p.ID = newCaptureProfileID(c.CaptureProfiles)
			c.CaptureProfiles = append(c.CaptureProfiles, p)
			c.CaptureProfile = p.ID
			change.Profile, change.Created = p.clone(), true
			return nil
		}
		p := c.CaptureProfiles[i].clone()
		switch p.AppMode {
		case add:
			if !slices.ContainsFunc(p.Apps, selects) {
				p.Apps = append(p.Apps, entry)
			}
		case remove:
			p.Apps = slices.DeleteFunc(p.Apps, selects)
		default:
			// 不限应用时名单不生效，留着的旧条目不能随模式一起生效。
			p.AppMode, p.Apps = add, []string{entry}
		}
		n, err := normalizeCaptureProfile(p)
		if err != nil {
			return err
		}
		c.CaptureProfiles[i] = n
		change.Profile = n.clone()
		return nil
	})
	return change, err
}

// mutateCaptureProfiles 在 applyMu 内改方案并持久化，再把当前方案的变化下发到运行时：判定快照，以及按主机
// 白名单决定的系统代理形态（PAC 或固定代理）。fn 出错时什么都不改。
func (s *Service) mutateCaptureProfiles(fn func(*AppConfig) error) error {
	s.applyMu.Lock()
	defer s.applyMu.Unlock()
	previous := s.cfg.get()
	c, err := s.cfg.mutate(fn)
	if err != nil {
		return err
	}
	before, after := previous.activeCaptureProfile(), c.activeCaptureProfile()
	if !before.equal(after) {
		if s.applyCaptureScope != nil {
			s.applyCaptureScope(after)
		}
		// 白名单决定系统代理用 PAC 还是固定代理，PAC 地址里又带着白名单的摘要：白名单变了就要重设。重设失败时
		// enableSystemProxy 已撤销接管，开关跟着关闭；方案本身已经切换，不算失败，开关的变化另行通知界面。
		reapply := c.SystemProxy && s.applySystemProxy != nil && !slices.Equal(before.Hosts, after.Hosts) && s.proxyListening()
		if reapply && !s.enableSystemProxy() {
			s.cfg.setSystemProxy(false)
			s.emit(core.EventSystemProxy, false)
		}
	}
	s.emit(core.EventCaptureScope, nil)
	return nil
}
