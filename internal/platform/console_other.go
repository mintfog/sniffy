// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

//go:build !windows

package platform

import "os/exec"

// HideConsole 只在 Windows 上有作用。
func HideConsole(*exec.Cmd) {}
