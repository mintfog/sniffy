/** llms.txt 与文档 Markdown 版本的排版，格式遵循 https://llmstxt.org/ 。 */

export interface LlmsLink {
  title: string;
  description?: string;
  url: string;
}

export interface LlmsSection {
  title: string;
  links: LlmsLink[];
}

export interface MarkdownPage {
  title: string;
  description?: string;
  /** 页面的规范地址。 */
  url: string;
  updated?: Date;
  body: string;
}

export interface PageLabels {
  /** 含 {url} 占位符。 */
  source: string;
  /** 含 {date} 占位符。 */
  updated: string;
}

export interface FaqItem {
  question: string;
  answer: string;
  link?: { label: string; url: string };
}

export function fill(template: string, values: Record<string, string>): string {
  return template.replace(/\{(\w+)\}/g, (match, key: string) => values[key] ?? match);
}

export function isoDate(date: Date): string {
  return date.toISOString().slice(0, 10);
}

export function llmsIndex(input: {
  title: string;
  summary: string;
  facts: string[];
  note: string;
  sections: LlmsSection[];
  optional: LlmsLink[];
}): string {
  const out = [
    `# ${input.title}`,
    "",
    `> ${input.summary}`,
    "",
    ...input.facts.map((fact) => `- ${fact}`),
    "",
    input.note,
    "",
  ];
  for (const section of input.sections) {
    out.push(`## ${section.title}`, "", ...section.links.map(linkLine), "");
  }
  // 规范约定 Optional 区的链接在上下文不够时可以略过，标题保持英文原文。
  if (input.optional.length) {
    out.push("## Optional", "", ...input.optional.map(linkLine), "");
  }
  return finish(out);
}

export function pageMarkdown(page: MarkdownPage, labels: PageLabels): string {
  const meta = [fill(labels.source, { url: `<${page.url}>` })];
  if (page.updated) meta.push(fill(labels.updated, { date: isoDate(page.updated) }));
  return finish([
    `# ${page.title}`,
    "",
    ...(page.description ? [`> ${page.description}`, ""] : []),
    meta.join(" · "),
    "",
    page.body.trim(),
  ]);
}

export function llmsFull(input: {
  title: string;
  summary: string;
  facts: string[];
  faqTitle: string;
  faq: FaqItem[];
  pages: MarkdownPage[];
  labels: PageLabels;
}): string {
  const out = [
    `# ${input.title}`,
    "",
    `> ${input.summary}`,
    "",
    ...input.facts.map((fact) => `- ${fact}`),
    "",
    `## ${input.faqTitle}`,
    "",
  ];
  for (const item of input.faq) {
    out.push(`### ${item.question}`, "", item.answer, "");
    if (item.link) out.push(`[${item.link.label}](${item.link.url})`, "");
  }
  for (const page of input.pages) {
    out.push(pageMarkdown(page, input.labels));
  }
  return finish(out);
}

function linkLine(link: LlmsLink): string {
  return `- [${link.title}](${link.url})${link.description ? `: ${link.description}` : ""}`;
}

function finish(lines: string[]): string {
  return `${lines.join("\n").trimEnd()}\n`;
}
