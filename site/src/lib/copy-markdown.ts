/** 文档页的「复制 Markdown」按钮：把本页的 Markdown 版本写进剪贴板，按钮上短暂显示结果。 */

interface CopyOptions {
  fetch?: typeof fetch;
  clipboard?: Pick<Clipboard, "write" | "writeText">;
  ClipboardItem?: typeof ClipboardItem;
  /** 结果提示的显示时长，单位为毫秒。 */
  resetAfter?: number;
}

export async function copyMarkdown(url: string, options: CopyOptions = {}): Promise<void> {
  const clipboard = options.clipboard ?? navigator.clipboard;
  const Item = options.ClipboardItem ?? globalThis.ClipboardItem;
  const text = (options.fetch ?? fetch)(url).then(async (response) => {
    if (!response.ok) throw new Error(`${url} 返回 ${response.status}`);
    return response.text();
  });
  if (!Item) {
    await clipboard.writeText(await text);
    return;
  }
  // Safari 只允许在点击的同一调用栈里写剪贴板，内容还在下载时就先以 Promise 交给 ClipboardItem。
  await clipboard.write([
    new Item({ "text/plain": text.then((value) => new Blob([value], { type: "text/plain" })) }),
  ]);
}

export function initCopyMarkdown(root: ParentNode, options: CopyOptions = {}): void {
  for (const button of root.querySelectorAll<HTMLButtonElement>("[data-copy-markdown]")) {
    const label = button.querySelector<HTMLElement>("[data-label]");
    if (!label) continue;
    const idle = label.textContent ?? "";
    let timer: ReturnType<typeof setTimeout> | undefined;
    button.addEventListener("click", async () => {
      clearTimeout(timer);
      const copied = await copyMarkdown(button.dataset.copyMarkdown ?? "", options).then(
        () => true,
        () => false,
      );
      button.dataset.state = copied ? "copied" : "failed";
      label.textContent = (copied ? button.dataset.copiedLabel : button.dataset.failedLabel) ?? idle;
      timer = setTimeout(() => {
        delete button.dataset.state;
        label.textContent = idle;
      }, options.resetAfter ?? 2000);
    });
  }
}
