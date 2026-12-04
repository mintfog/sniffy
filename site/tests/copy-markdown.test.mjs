import assert from "node:assert/strict";
import { test } from "node:test";
import { JSDOM } from "jsdom";
import { initCopyMarkdown } from "../src/lib/copy-markdown.ts";

const markdown = "# 重写规则\n\n正文\n";
const served = async (url) =>
  url === "/docs/rules.md" ? new Response(markdown) : new Response("", { status: 404 });

// 与浏览器一致：ClipboardItem 只保存各类型的 Promise，写入剪贴板时才等它完成。
class FakeClipboardItem {
  constructor(items) {
    this.items = items;
  }
}

function fakeClipboard() {
  const calls = [];
  return {
    calls,
    async write(items) {
      for (const item of items) {
        calls.push(["write", await (await item.items["text/plain"]).text()]);
      }
    },
    async writeText(text) {
      calls.push(["writeText", text]);
    },
  };
}

function copyButton(url) {
  const { document } = new JSDOM(
    `<button data-copy-markdown="${url}" data-copied-label="已复制" data-failed-label="复制失败"><span data-label>复制 Markdown</span></button>`,
  ).window;
  return { document, button: document.querySelector("button") };
}

async function settled(button) {
  for (let i = 0; i < 100 && !button.dataset.state; i++) {
    await new Promise((done) => setTimeout(done, 0));
  }
}

test("点击后把本页 Markdown 以 ClipboardItem 写入剪贴板，按钮短暂显示已复制", async () => {
  const { document, button } = copyButton("/docs/rules.md");
  const clipboard = fakeClipboard();
  initCopyMarkdown(document, {
    fetch: served,
    clipboard,
    ClipboardItem: FakeClipboardItem,
    resetAfter: 20,
  });
  button.click();
  await settled(button);
  assert.deepEqual(clipboard.calls, [["write", markdown]]);
  assert.equal(button.dataset.state, "copied");
  assert.equal(button.textContent, "已复制");

  await new Promise((done) => setTimeout(done, 40));
  assert.equal(button.dataset.state, undefined);
  assert.equal(button.textContent, "复制 Markdown");
});

test("浏览器没有 ClipboardItem 时改用 writeText", async () => {
  const { document, button } = copyButton("/docs/rules.md");
  const clipboard = fakeClipboard();
  initCopyMarkdown(document, { fetch: served, clipboard });
  button.click();
  await settled(button);
  assert.deepEqual(clipboard.calls, [["writeText", markdown]]);
  assert.equal(button.dataset.state, "copied");
});

test("取不到 Markdown 时显示复制失败，剪贴板不被改写", async () => {
  for (const ClipboardItem of [FakeClipboardItem, undefined]) {
    const { document, button } = copyButton("/docs/missing.md");
    const clipboard = fakeClipboard();
    initCopyMarkdown(document, { fetch: served, clipboard, ClipboardItem });
    button.click();
    await settled(button);
    assert.deepEqual(clipboard.calls, []);
    assert.equal(button.dataset.state, "failed");
    assert.equal(button.textContent, "复制失败");
  }
});
