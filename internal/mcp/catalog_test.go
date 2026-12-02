// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package mcp

import (
	"context"
	"slices"
	"testing"
)

// TestCatalogMatchesRegisteredTools 清单不随档位变化，每档的工具与开启该档后客户端多看到的工具一致。
func TestCatalogMatchesRegisteredTools(t *testing.T) {
	svc := newTestService(t)
	catalog := newServer(t, svc, Access{}).Catalog()
	byTier := map[string][]string{}
	for _, tool := range catalog.Tools {
		if tool.Title == "" {
			t.Errorf("%s 没有标题", tool.Name)
		}
		byTier[tool.Tier] = append(byTier[tool.Tier], tool.Name)
	}
	for _, names := range byTier {
		slices.Sort(names)
	}
	if !slices.Equal(byTier[TierRead], readToolNames) {
		t.Errorf("读取档 %v", byTier[TierRead])
	}
	modify := toolNames(t, connect(t, newServer(t, svc, Access{Modify: true}), ""))
	modify = slices.DeleteFunc(modify, func(n string) bool { return slices.Contains(readToolNames, n) })
	if !slices.Equal(byTier[TierModify], modify) {
		t.Errorf("修改档 %v，开启后多出 %v", byTier[TierModify], modify)
	}
	if want := []string{"send_request"}; !slices.Equal(byTier[TierNetwork], want) {
		t.Errorf("发请求档 %v", byTier[TierNetwork])
	}

	res, err := connect(t, newServer(t, svc, Access{}), "").ListPrompts(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Prompts) != len(catalog.Prompts) {
		t.Fatalf("提示词 %d 个，清单 %d 个", len(res.Prompts), len(catalog.Prompts))
	}
	for _, p := range res.Prompts {
		i := slices.IndexFunc(catalog.Prompts, func(c PromptInfo) bool { return c.Name == p.Name })
		if i < 0 || catalog.Prompts[i].Title != p.Title || len(catalog.Prompts[i].Arguments) != len(p.Arguments) {
			t.Errorf("客户端看到的提示词 %s 与清单不符", p.Name)
		}
	}
}
