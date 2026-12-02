// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package mcp

import (
	"context"
	"strings"
	"testing"

	"github.com/mintfog/sniffy/internal/mcp/socketpath"
)

// TestRelayHandshake 自检经中继连上 socket 完成握手；socket 没在监听时带回中继写的原因。
func TestRelayHandshake(t *testing.T) {
	relay := buildCommand(t, "github.com/mintfog/sniffy/cmd/sniffy-mcp")
	path := socketPath(t)
	t.Setenv(socketpath.EnvVar, path)

	if _, err := RelayHandshake(context.Background(), relay, "0"); err == nil || !strings.Contains(err.Error(), "Sniffy is not running") {
		t.Errorf("没在监听时: %v", err)
	}

	l, err := newServer(t, newTestService(t), Access{}).ListenSocket(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(l.Close)
	h, err := RelayHandshake(context.Background(), relay, "0")
	if err != nil {
		t.Fatal(err)
	}
	if h.Server != "sniffy" || h.Version != "1.2.3" || h.Protocol == "" {
		t.Errorf("握手结果 %+v", h)
	}
}
