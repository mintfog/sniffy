// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

//go:build race

package service

// raceEnabled 报告测试是否带 -race 构建；竞态检测下分配量不可比。
const raceEnabled = true
