---
title: Using the docs with AI tools
description: Give the Sniffy docs to AI tools such as Claude Code and Cursor. Copy a page as Markdown, or point the tool at llms.txt and the full-text version.
---

Every page of the Sniffy docs has a Markdown version that AI tools can read directly. Before you ask an AI assistant to write a plugin, call the management API, or troubleshoot a capture, give it the relevant docs and its answers will be more accurate.

## A single page

Below the title of every page are two buttons:

- **Copy Markdown** copies the page to your clipboard, ready to paste into a chat.
- **View Markdown** opens the page's Markdown version in a new tab. You can send that address to an AI tool that reads URLs.

You can also replace the trailing `/` of a docs address with `.md`. For example, the [plugin docs](/en/docs/plugins/) are at `https://gosniffy.com/en/docs/plugins.md`.

## All the docs

| Address                                                      | Contents                                                                   |
| ------------------------------------------------------------ | -------------------------------------------------------------------------- |
| [`https://gosniffy.com/en/llms.txt`](/en/llms.txt)           | An index of the docs with each page's title, summary, and Markdown address |
| [`https://gosniffy.com/en/llms-full.txt`](/en/llms-full.txt) | The FAQ and every page combined into one file                              |

The Chinese docs are at `https://gosniffy.com/llms.txt` and `https://gosniffy.com/llms-full.txt`.

AI tools that read URLs, such as Claude Code and Cursor, can take the address directly:

```text
Read the Sniffy docs first: https://gosniffy.com/en/llms-full.txt
Then write a plugin that adds an X-Debug: 1 header to requests sent to api.example.com.
```

The full-text version is long. When a question involves only one feature, give the assistant that page instead to save context.

## Let an AI assistant look at your traffic

The docs teach an AI assistant how Sniffy works. To let it search captured sessions, summarize failing requests, or, with the permissions you grant, create rules and write plugins, connect it through [MCP](/en/docs/mcp/).
