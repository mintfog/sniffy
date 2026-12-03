// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

// Package capturescope 是抓取范围方案编译出的判定快照：应用条件与主机白名单。三个入口（代理端口、系统代理、
// 虚拟网卡）在接受连接时各取一次快照，整条连接都按它判定，切换方案因此只影响此后的新连接。范围外的流量
// 原样转发，不解密、不过插件与规则、不记录。
package capturescope

import (
	"net"
	"slices"
)

// AppMatcher 报告连接是否满足应用条件。client、local 是应用一侧 socket 的本端与对端地址（即入口看到的
// RemoteAddr 与 LocalAddr）。err 只供记录，是否满足以返回的布尔值为准。
type AppMatcher func(client, local net.Addr) (bool, error)

// Scope 是只读的判定快照，可并发使用。nil 表示不限范围（内置方案「全部」），各判定恒为真：
// 入口只需一次 nil 判断。
type Scope struct {
	hosts    []string
	patterns []hostPattern
	app      AppMatcher
}

// New 编译判定快照。hosts 须已经 NormalizeHosts 规整，为空表示不限主机；app 为 nil 表示不限应用。
// 两者都不限时返回 nil。
func New(hosts []string, app AppMatcher) *Scope {
	if len(hosts) == 0 && app == nil {
		return nil
	}
	s := &Scope{hosts: slices.Clone(hosts), app: app}
	s.patterns = make([]hostPattern, len(hosts))
	for i, h := range hosts {
		s.patterns[i] = compileHost(h)
	}
	return s
}

// HostAllows 报告主机是否在白名单里。host 可带端口与方括号，不区分大小写。白名单写法：字面主机或 IP；
// *.example.com 同时匹配裸域与任意层级子域；其余位置的 * 匹配任意字符（含点）。
func (s *Scope) HostAllows(host string) bool {
	if s == nil || len(s.patterns) == 0 {
		return true
	}
	h := matchHost(host)
	for _, p := range s.patterns {
		if p.match(h) {
			return true
		}
	}
	return false
}

// HasHosts 报告快照是否带主机白名单。
func (s *Scope) HasHosts() bool { return s != nil && len(s.patterns) > 0 }

// Hosts 返回主机白名单的副本。
func (s *Scope) Hosts() []string {
	if s == nil {
		return nil
	}
	return slices.Clone(s.hosts)
}

// HasApp 报告快照是否带应用条件。
func (s *Scope) HasApp() bool { return s != nil && s.app != nil }

// AppAllows 报告连接是否满足应用条件，没有应用条件时恒为真。调用方负责只对本机发起的连接调用：
// 局域网设备查不到所属进程，不受应用条件约束。
func (s *Scope) AppAllows(client, local net.Addr) (bool, error) {
	if s == nil || s.app == nil {
		return true, nil
	}
	return s.app(client, local)
}
