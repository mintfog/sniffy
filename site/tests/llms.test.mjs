import assert from "node:assert/strict";
import { test } from "node:test";
import { fill, llmsFull, llmsIndex, pageMarkdown } from "../src/lib/llms.ts";

const labels = { source: "来源：{url}", updated: "最近更新：{date}" };
const rules = {
  title: "重写规则",
  description: "按条件改写请求与响应。",
  url: "https://gosniffy.com/docs/rules/",
  // 西八区晚上的提交，按 UTC 已是次日，与网页上显示的日期一致。
  updated: new Date("2026-12-03T19:52:28-08:00"),
  body: "\n## 条件\n\n正文\n\n",
};

test("占位符按名称替换，未提供的保持原样", () => {
  assert.equal(fill("{a} 与 {b}", { a: "甲" }), "甲 与 {b}");
});

test("llms.txt 依次写出标题、摘要、要点、说明和各组链接", () => {
  const index = {
    title: "Sniffy",
    summary: "开源抓包工具。",
    facts: ["官网：<https://gosniffy.com/>"],
    note: "链接指向 Markdown 版本。",
    sections: [
      {
        title: "入门",
        links: [
          {
            title: "安装",
            url: "https://gosniffy.com/docs/install.md",
            description: "三个平台的安装方式",
          },
          { title: "概览", url: "https://gosniffy.com/docs.md" },
        ],
      },
    ],
    optional: [],
  };
  const head = [
    "# Sniffy",
    "",
    "> 开源抓包工具。",
    "",
    "- 官网：<https://gosniffy.com/>",
    "",
    "链接指向 Markdown 版本。",
    "",
    "## 入门",
    "",
    "- [安装](https://gosniffy.com/docs/install.md): 三个平台的安装方式",
    "- [概览](https://gosniffy.com/docs.md)",
  ];
  assert.equal(llmsIndex(index), [...head, ""].join("\n"));
  assert.equal(
    llmsIndex({
      ...index,
      optional: [{ title: "第三方声明", url: "https://gosniffy.com/docs/third-party.md" }],
    }),
    [
      ...head,
      "",
      "## Optional",
      "",
      "- [第三方声明](https://gosniffy.com/docs/third-party.md)",
      "",
    ].join("\n"),
  );
});

test("文档的 Markdown 版本写出来源与 UTC 日期，没有更新时间时只写来源", () => {
  assert.equal(
    pageMarkdown(rules, labels),
    "# 重写规则\n\n> 按条件改写请求与响应。\n\n来源：<https://gosniffy.com/docs/rules/> · 最近更新：2026-12-04\n\n## 条件\n\n正文\n",
  );
  assert.equal(
    pageMarkdown({ ...rules, description: undefined, updated: undefined }, labels),
    "# 重写规则\n\n来源：<https://gosniffy.com/docs/rules/>\n\n## 条件\n\n正文\n",
  );
});

test("合并版先写常见问题，再按顺序拼接各页，每页以一级标题开头", () => {
  const full = llmsFull({
    title: "Sniffy",
    summary: "开源抓包工具。",
    facts: ["源码：<https://github.com/example/sniffy>"],
    faqTitle: "常见问题",
    faq: [
      {
        question: "免费吗？",
        answer: "免费。",
        link: { label: "查看仓库", url: "https://github.com/example/sniffy" },
      },
      { question: "能抓手机吗？", answer: "能。" },
    ],
    pages: [
      rules,
      { title: "插件", url: "https://gosniffy.com/docs/plugins/", body: "插件正文" },
    ],
    labels,
  });
  assert.equal(
    full,
    [
      "# Sniffy",
      "",
      "> 开源抓包工具。",
      "",
      "- 源码：<https://github.com/example/sniffy>",
      "",
      "## 常见问题",
      "",
      "### 免费吗？",
      "",
      "免费。",
      "",
      "[查看仓库](https://github.com/example/sniffy)",
      "",
      "### 能抓手机吗？",
      "",
      "能。",
      "",
      "# 重写规则",
      "",
      "> 按条件改写请求与响应。",
      "",
      "来源：<https://gosniffy.com/docs/rules/> · 最近更新：2026-12-04",
      "",
      "## 条件",
      "",
      "正文",
      "",
      "# 插件",
      "",
      "来源：<https://gosniffy.com/docs/plugins/>",
      "",
      "插件正文",
      "",
    ].join("\n"),
  );
});
