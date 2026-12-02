// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package mcp

import (
	"flag"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/mintfog/sniffy/internal/service"
)

var updateReference = flag.Bool("update-reference", false, "由官网文档重新生成 reference/*.md")

// TestReferenceMatchesSite 内嵌的参考文档与官网文档同源；官网改了以后用 -update-reference 重新生成。
func TestReferenceMatchesSite(t *testing.T) {
	for _, topic := range referenceTopics {
		if topic.pages == nil {
			continue
		}
		var parts []string
		for _, page := range topic.pages {
			src, err := os.ReadFile(filepath.Join("..", "..", "site", "src", "content", "docs", "en", "docs", page))
			if err != nil {
				t.Fatal(err)
			}
			parts = append(parts, siteToReference(string(src)))
		}
		want := strings.Join(parts, "\n")
		path := filepath.Join("reference", topic.name+".md")
		if *updateReference {
			if err := os.WriteFile(path, []byte(want), 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		got, err := os.ReadFile(path)
		if err != nil || string(got) != want {
			t.Errorf("%s 与官网文档不一致，用 go test ./internal/mcp -run TestReferenceMatchesSite -update-reference 重新生成", path)
		}
	}
}

func TestReferenceTopics(t *testing.T) {
	for _, topic := range referenceTopics {
		text, err := referenceText(topic.name)
		if err != nil || len(text) < 1000 || len(text) > maxOutputChars {
			t.Errorf("%s: %d 字符, %v", topic.name, len(text), err)
		}
	}
	if _, err := referenceText("nope"); err == nil {
		t.Error("未知主题应报错")
	}
	capture, _ := referenceText("capture_setup")
	if !strings.Contains(capture, "NODE_EXTRA_CA_CERTS") || !strings.Contains(capture, "# HTTPS") {
		t.Error("capture_setup 应含环境变量与 HTTPS 一节")
	}
}

// TestSearchReferenceCoversFields 每个字段与匹配方式都有说明。
func TestSearchReferenceCoversFields(t *testing.T) {
	for _, f := range service.SearchFields {
		if searchFieldDocs[f] == "" {
			t.Errorf("字段 %s 没有说明", f)
		}
	}
	for _, op := range service.SearchOps {
		if searchOpDocs[op] == "" {
			t.Errorf("匹配方式 %s 没有说明", op)
		}
	}
}

func TestSiteToReference(t *testing.T) {
	src := "---\ntitle: Rules\ndescription: x\n---\n\nimport Screenshot from \"@/x\";\n\nIntro, see [plugins](/en/docs/plugins/).\n\n<Screenshot src=\"a.png\" />\n\n:::caution\nCareful.\n:::\n\n```js\nimport x from \"y\";\n```\n\n## Related\n\n- [a](/en/docs/a/)\n"
	want := "# Rules\n\nIntro, see [plugins](https://gosniffy.com/en/docs/plugins/).\n\nCaution:\nCareful.\n\n```js\nimport x from \"y\";\n```\n"
	if got := siteToReference(src); got != want {
		t.Errorf("got\n%q\nwant\n%q", got, want)
	}
}

// siteToReference 把官网的 MDX 页面转成给模型读的 Markdown：去掉 frontmatter、import 与截图组件，
// 提示块改成普通段落，站内链接改成绝对地址，丢掉相关链接一节。
func siteToReference(mdx string) string {
	title, body := splitFrontmatter(mdx)
	var out []string
	if title != "" {
		out = append(out, "# "+title, "")
	}
	fence := false
	for line := range strings.Lines(body) {
		line = strings.TrimSuffix(line, "\n")
		if strings.HasPrefix(line, "```") {
			fence = !fence
		}
		if !fence {
			if strings.HasPrefix(line, "## Related") {
				break
			}
			if strings.HasPrefix(line, "import ") || strings.HasPrefix(line, "<Screenshot ") || line == ":::" {
				continue
			}
			if kind, ok := strings.CutPrefix(line, ":::"); ok {
				line = strings.ToUpper(kind[:1]) + kind[1:] + ":"
			}
			line = siteLink.ReplaceAllString(line, "](https://gosniffy.com/$1")
		}
		out = append(out, line)
	}
	return strings.TrimSpace(collapseBlankLines(strings.Join(out, "\n"))) + "\n"
}

var siteLink = regexp.MustCompile(`\]\(/(en/docs/[^)]*)`)

func splitFrontmatter(mdx string) (title, body string) {
	rest, ok := strings.CutPrefix(mdx, "---\n")
	if !ok {
		return "", mdx
	}
	front, body, ok := strings.Cut(rest, "\n---\n")
	if !ok {
		return "", mdx
	}
	for line := range strings.Lines(front) {
		if v, ok := strings.CutPrefix(line, "title:"); ok {
			title = strings.Trim(strings.TrimSpace(v), `"`)
		}
	}
	return title, body
}

var blankLines = regexp.MustCompile(`\n{3,}`)

func collapseBlankLines(s string) string { return blankLines.ReplaceAllString(s, "\n\n") }
