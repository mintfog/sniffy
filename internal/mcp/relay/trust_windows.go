// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package relay

// checkSocketDir 在 Windows 上不核对：socket 目录在当前用户的 %TEMP% 下，Sniffy 监听前把它的 DACL
// 设为只允许当前用户。核对 DACL 要用 x/sys/windows，中继只依赖标准库。
func checkSocketDir(string) error { return nil }
