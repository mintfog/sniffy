import type { APIRoute } from "astro";

// Content-Signal 的含义见 https://contentsignals.org/ ：search 为搜索索引，ai-input 为 AI 检索与回答时引用，ai-train 为训练模型。
// Cloudflare 的 AI 爬虫策略里任一项设为阻止时，Bot Preference Sync 会把托管规则插在本文件前面；这些策略需保持允许，这里才是唯一的声明。
export const GET: APIRoute = ({ site }) =>
  new Response(
    [
      `# Documentation for LLMs: ${new URL("/llms.txt", site)}`,
      "",
      "User-agent: *",
      "Content-Signal: search=yes, ai-input=yes, ai-train=yes",
      "Allow: /",
      "",
      `Sitemap: ${new URL("/sitemap-index.xml", site)}`,
      "",
    ].join("\n"),
    { headers: { "Content-Type": "text/plain; charset=utf-8" } },
  );
