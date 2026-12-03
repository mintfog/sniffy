// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package procinfo

import (
	"errors"
	"net"

	"github.com/mintfog/sniffy/internal/capturescope"
	"github.com/mintfog/sniffy/pkg/process"
)

// 抓取范围方案的应用条件，与方案的 appMode 取值一致。
const (
	AppScopeAll     = "all"
	AppScopeInclude = "include"
	AppScopeExclude = "exclude"
)

var errOwnerFinderUnavailable = errors.New("当前平台不能按连接识别所属进程")

// AppFilter 按所属应用判定连接是否满足抓取范围方案的应用条件，由 NewAppFilter 创建，可并发使用。
type AppFilter struct {
	finder   *process.OwnerFinder
	resolver *Resolver
}

// NewAppFilter 创建按应用判定的过滤器。resolver 是会话补全进程信息用的解析器，可为 nil；只抓名单里的应用时，
// 查到的所属进程转交给它，补全时不必再按连接查找。当前平台不能识别连接所属的进程时 err 不为 nil，过滤器照常
// 可用：查不到所属进程的连接按不在名单里处理。
func NewAppFilter(resolver *Resolver) (*AppFilter, error) {
	finder, err := process.NewOwnerFinder()
	return &AppFilter{finder: finder, resolver: resolver}, err
}

// Matcher 返回应用条件的判定函数。mode 为 AppScopeInclude 时只有 entries 里的应用满足，AppScopeExclude 时
// 它们以外的满足，其它取值不限应用、返回 nil。entries 须已经 process.NormalizeAppEntries 规范化。
//
// 判定函数的 client、target 是应用一侧 socket 的本端与对端地址。查不到所属进程（连接已经不在、所属进程无权
// 查看、系统接口出错）的按不在名单里处理：只抓名单里的应用时不满足，名单以外的应用时满足。err 是查找出错的
// 原因，供调用方记录。
func (f *AppFilter) Matcher(mode string, entries []string) capturescope.AppMatcher {
	if mode != AppScopeInclude && mode != AppScopeExclude {
		return nil
	}
	include, apps := mode == AppScopeInclude, process.NewAppSet(entries)
	return func(client, target net.Addr) (bool, error) {
		if f.finder == nil {
			return !include, errOwnerFinderUnavailable
		}
		pid, owned, err := f.finder.FindOwner(client, target, apps)
		if owned && include {
			f.resolver.noteOwner(client, target, pid)
		}
		return owned == include, err
	}
}
