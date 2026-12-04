---
title: 在 AI 工具中使用文档
description: 把 Sniffy 文档交给 Claude Code、Cursor 等 AI 工具：复制单篇的 Markdown，或让它读取 llms.txt 与合并版全文。
---

Sniffy 的每篇文档都有 Markdown 版本，可以直接交给 AI 工具阅读。请 AI 助手写插件、调用管理 API 或排查抓包问题之前，先把相关文档给它，回答会更准确。

## 单篇文档

每篇文档的标题下方有两个按钮：

- 「复制 Markdown」：把这篇文档复制到剪贴板，粘贴进对话即可。
- 「查看 Markdown」：在新标签页打开这篇文档的 Markdown 版本，地址可以发给能读取网址的 AI 工具。

把文档地址末尾的 `/` 换成 `.md` 也能打开 Markdown 版本，例如[插件文档](/docs/plugins/)对应 `https://gosniffy.com/docs/plugins.md`。

## 全部文档

| 地址                                                   | 内容                                               |
| ------------------------------------------------------ | -------------------------------------------------- |
| [`https://gosniffy.com/llms.txt`](/llms.txt)           | 文档目录，列出每篇文档的标题、简介与 Markdown 地址 |
| [`https://gosniffy.com/llms-full.txt`](/llms-full.txt) | 常见问题与全部文档合并成的一个文件                 |

英文文档对应 `https://gosniffy.com/en/llms.txt` 与 `https://gosniffy.com/en/llms-full.txt`。

对于 Claude Code、Cursor 等能读取网址的 AI 工具，可以直接把地址发给它：

```text
先阅读 Sniffy 的文档：https://gosniffy.com/llms-full.txt
然后帮我写一个插件，给发往 api.example.com 的请求加上 X-Debug: 1 请求头。
```

合并版篇幅较长，只涉及某一项功能时，给它对应的单篇文档更节省上下文。

## 让 AI 助手直接查看流量

文档让 AI 助手了解 Sniffy 怎么用。要让它搜索抓到的会话、汇总失败的请求，或按你开放的权限建规则、写插件，请接入 [MCP](/docs/mcp/)。
