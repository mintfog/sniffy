// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package service

import (
	"github.com/mintfog/sniffy/internal/procinfo"
	"github.com/mintfog/sniffy/pkg/process"
)

// SetAppCatalog 接入列出可选程序与图标用的进程解析器(装配层在 New 之后调用)。
func (s *Service) SetAppCatalog(r *procinfo.Resolver) { s.apps = r }

// NetworkApps 列出此刻有网络连接的程序，供加入应用名单。
func (s *Service) NetworkApps() ([]procinfo.AppChoice, error) { return s.apps.NetworkApps() }

// InstalledApps 列出本机安装的应用，供加入应用名单。当前平台列不出时返回的错误满足
// errors.Is(err, errors.ErrUnsupported)。
func (s *Service) InstalledApps() ([]procinfo.AppChoice, error) { return procinfo.InstalledApps() }

// AppIcons 提取这些路径处程序的图标，提不出的不返回。列表先不带图标显示，图标随后补上：macOS 上每个
// 图标都要起子进程。
func (s *Service) AppIcons(paths []string) []procinfo.AppIcon { return s.apps.AppIcons(paths) }

// AppsRunning 报告名单里的每一项此刻有没有进程在运行，与 apps 一一对应。apps 是方案里的应用名单。
func (s *Service) AppsRunning(apps []string) ([]bool, error) { return process.RunningApps(apps) }
