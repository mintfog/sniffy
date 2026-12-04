import assert from "node:assert/strict";
import { test } from "node:test";
import { docToMarkdown } from "../src/lib/doc-markdown.ts";

const ctx = {
  site: "https://gosniffy.com",
  pageUrl: "https://gosniffy.com/docs/rules/",
  screenshot: (src) =>
    src === "rules-editor.png" ? `https://cdn.example.com/${src}` : undefined,
  downloads: (edition) => `| ${edition} |\n| --- |`,
};
const md = (...lines) => docToMarkdown(lines.join("\n"), ctx);

test("去掉 MDX 的 import，组件换成等价的 Markdown，未上传的截图略去", () => {
  assert.equal(
    md(
      'import Endpoint from "@/components/docs/Endpoint.astro";',
      'import { Card, CardGrid, LinkCard } from "@astrojs/starlight/components";',
      'import "./side-effect.css";',
      "",
      "## 列出会话",
      '<Endpoint method="GET / HEAD" path="/api/sessions/{id}" />',
      '<Screenshot src="rules-editor.png" alt="规则编辑器 [左侧列表]" caption="规则编辑器" />',
      '<Screenshot src="not-uploaded.png" alt="尚未上传" />',
      '<Downloads edition="headless" />',
    ),
    [
      "## 列出会话",
      "",
      "`GET /api/sessions/{id}` · `HEAD /api/sessions/{id}`",
      "",
      "![规则编辑器 \\[左侧列表\\]](https://cdn.example.com/rules-editor.png)",
      "",
      "| headless |",
      "| --- |",
      "",
    ].join("\n"),
  );
});

test("相邻的 LinkCard 连成紧凑列表，与前后正文之间各空一行", () => {
  assert.equal(
    md(
      "延伸阅读：",
      '<LinkCard title="重写规则" href="/docs/rules/" description="a > b 时改写" />',
      "",
      "  <LinkCard",
      '    title="插件"',
      '    href="/en/docs/plugins/"',
      "  />",
      '<LinkCard title="外部" href="https://example.com/" />',
      "后面的正文",
    ),
    [
      "延伸阅读：",
      "",
      "- [重写规则](https://gosniffy.com/docs/rules/): a > b 时改写",
      "- [插件](https://gosniffy.com/en/docs/plugins/)",
      "- [外部](https://example.com/)",
      "",
      "后面的正文",
      "",
    ].join("\n"),
  );
});

test("CardGrid 只保留内容，Card 标题加粗，正文去掉 JSX 缩进后保留嵌套列表", () => {
  assert.equal(
    md(
      "<CardGrid>",
      '  <Card title="实时改写">',
      "    用 **规则** 改写请求。",
      "",
      "    - 第一项",
      "      - 嵌套项",
      "  </Card>",
      '  <Card title="断点">',
      "    暂停后再放行。",
      "  </Card>",
      "</CardGrid>",
    ),
    [
      "**实时改写**",
      "",
      "用 **规则** 改写请求。",
      "",
      "- 第一项",
      "  - 嵌套项",
      "",
      "**断点**",
      "",
      "暂停后再放行。",
      "",
    ].join("\n"),
  );
});

test("提示块转成 GitHub 提示语法：caution 对应 WARNING，danger 对应 CAUTION", () => {
  assert.equal(
    md(
      ":::caution[注意证书]",
      "安装前请确认来源。",
      "",
      "",
      "详见 [HTTPS](/docs/https/)。",
      ":::",
      ":::danger",
      "会删除数据",
      ":::",
      ":::note",
      "```bash",
      ":::",
      "```",
      ":::",
    ),
    [
      "> [!WARNING]",
      "> **注意证书**",
      "> 安装前请确认来源。",
      ">",
      "> 详见 [HTTPS](https://gosniffy.com/docs/https/)。",
      "",
      "> [!CAUTION]",
      "> 会删除数据",
      "",
      "> [!NOTE]",
      "> ```bash",
      "> :::",
      "> ```",
      "",
    ].join("\n"),
  );
});

test("站内链接与锚点改成绝对地址，行内代码、外部与协议相对链接保持原样", () => {
  assert.equal(
    md(
      "见 [匹配](/docs/rules/#匹配) 与 [本节](#动作)，[外部](https://example.com/x) 和 [CDN](//cdn.example.com/x) 不变。",
      "代码 `[x](/docs/a/)` 与 ``[y](/docs/b/) ` `` 不改，之后的 [链接](/docs/c/) 照改。",
      "未闭合的 ` 不算代码，[链接](/docs/d/) 照改。",
    ),
    [
      "见 [匹配](https://gosniffy.com/docs/rules/#匹配) 与 [本节](https://gosniffy.com/docs/rules/#动作)，[外部](https://example.com/x) 和 [CDN](//cdn.example.com/x) 不变。",
      "代码 `[x](/docs/a/)` 与 ``[y](/docs/b/) ` `` 不改，之后的 [链接](https://gosniffy.com/docs/c/) 照改。",
      "未闭合的 ` 不算代码，[链接](https://gosniffy.com/docs/d/) 照改。",
      "",
    ].join("\n"),
  );
});

test("代码块原样输出：块内的空行、import、组件与链接都不处理", () => {
  const fence = [
    "~~~~js",
    'import WebSocket from "ws";',
    "",
    "",
    '<Card title="x">',
    "[链接](/docs/)",
    "```",
    "~~~~",
  ];
  assert.equal(md("正文", ...fence), ["正文", ...fence, ""].join("\n"));
});

test("连续空行合并为一行，首尾空行去掉，行尾表示硬换行的空格保留", () => {
  assert.equal(
    md("", "", "第一段", "", "", "", "第二段  ", "硬换行后的续行", "", ""),
    "第一段\n\n第二段  \n硬换行后的续行\n",
  );
});

test("未支持的写法直接报错，不输出半截 JSX", () => {
  for (const [source, message] of [
    ["<Tabs>\n内容\n</Tabs>", /不支持组件 <Tabs>/],
    ['<Badge text="新" />', /不支持组件 <Badge \/>/],
    ['<LinkCard title="x" href={url} />', /须为字符串字面量/],
    ['<Card title="x">正文</Card>', /标签后不能紧跟正文/],
    ['<Card title="x">\n正文', /缺少 <\/Card>/],
    ['<LinkCard title="x"', /缺少结束的 >/],
    ['<Endpoint path="/api" />', /缺少 method 属性/],
    ["</Card>", /无法识别的组件标签/],
    ["export const x = 1;", /不支持 MDX export/],
    [":::note\n没有结束", /缺少结束的 :::/],
    [":::details\n内容\n:::", /不支持 :::details/],
  ]) {
    assert.throws(() => md(source), message, source);
  }
});
