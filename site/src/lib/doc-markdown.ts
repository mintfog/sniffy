/**
 * 把文档的 MD / MDX 源文转换成纯 Markdown，供 .md 页面与 llms-full.txt 使用。
 * 文档只用到少数几个组件，逐一换成等价的 Markdown；遇到未处理的组件直接报错，
 * 免得新写的文档悄悄输出半截 JSX。
 */

export interface MarkdownContext {
  /** 站点根地址（不带末尾斜杠），站内链接据此改成绝对地址。 */
  site: string;
  /** 当前页面的规范地址，页内锚点链接以它为基准。 */
  pageUrl: string;
  /** 截图文件名对应的线上地址；返回 undefined 表示截图未就绪，略去不输出。 */
  screenshot(src: string): string | undefined;
  /** <Downloads edition="…" /> 对应的 Markdown。 */
  downloads(edition: string): string;
}

type Attrs = Record<string, string>;

// Starlight 的 caution 是黄色警示，对应 GitHub 提示块里的 WARNING；danger 才对应 CAUTION。
const ALERTS: Record<string, string> = {
  note: "NOTE",
  tip: "TIP",
  caution: "WARNING",
  danger: "CAUTION",
};

export function docToMarkdown(source: string, ctx: MarkdownContext): string {
  const lines = convert(source.split(/\r?\n/), ctx);
  return `${collapseBlankLines(lines).join("\n").trim()}\n`;
}

function convert(lines: string[], ctx: MarkdownContext): string[] {
  const out: string[] = [];
  // 最近一个由组件生成的列表项在 out 中的位置：相邻的 LinkCard 要连成紧凑列表，列表之后的正文要先空一行，
  // 否则会被当成列表项的续行。
  let listEnd = -1;
  const push = (...items: string[]) => {
    if (listEnd === out.length - 1 && items[0]) out.push("");
    out.push(...items);
  };

  let i = 0;
  while (i < lines.length) {
    const line = lines[i];
    const trimmed = line.trim();

    const fence = fenceOpening(line);
    if (fence) {
      const end = fenceEnd(lines, i, fence);
      push(...lines.slice(i, end + 1));
      i = end + 1;
      continue;
    }

    if (isEsmLine(line)) {
      i += 1;
      continue;
    }

    const aside = trimmed.match(/^:::(\w+)(?:\[(.*)\])?$/);
    if (aside) {
      const end = asideEnd(lines, i);
      const inner = convert(dedent(lines.slice(i + 1, end)), ctx);
      push("", ...alert(aside[1], aside[2], inner), "");
      i = end + 1;
      continue;
    }

    if (/^<\/?[A-Z]/.test(trimmed)) {
      const result = component(lines, i, ctx);
      if (result.listItem) {
        if (listEnd >= 0 && out.slice(listEnd + 1).every((item) => !item)) {
          out.length = listEnd + 1;
        } else if (out.length && out.at(-1)) {
          out.push("");
        }
        out.push(...result.lines);
        listEnd = out.length - 1;
      } else {
        push("", ...result.lines, "");
      }
      i = result.next;
      continue;
    }

    push(rewriteLinks(line, ctx));
    i += 1;
  }
  return out;
}

function component(
  lines: string[],
  start: number,
  ctx: MarkdownContext,
): { lines: string[]; next: number; listItem?: boolean } {
  const tag = readTag(lines, start);
  const { name, attrs } = tag;

  if (tag.selfClosing) {
    return {
      lines: selfClosing(name, attrs, ctx),
      next: tag.next,
      listItem: name === "LinkCard",
    };
  }

  const close = closingLine(lines, tag.next, name);
  const children = convert(dedent(lines.slice(tag.next, close)), ctx);
  const next = close + 1;
  switch (name) {
    case "CardGrid":
      return { lines: children, next };
    case "Card":
      return { lines: [`**${need(attrs, "title", name)}**`, "", ...children], next };
    default:
      throw new Error(`文档转 Markdown 不支持组件 <${name}>`);
  }
}

function selfClosing(name: string, attrs: Attrs, ctx: MarkdownContext): string[] {
  switch (name) {
    case "Endpoint": {
      const path = need(attrs, "path", name);
      return [
        need(attrs, "method", name)
          .split("/")
          .map((method) => method.trim().toUpperCase())
          .filter(Boolean)
          .map((method) => `\`${method} ${path}\``)
          .join(" · "),
      ];
    }
    case "Screenshot": {
      const url = ctx.screenshot(need(attrs, "src", name));
      return url ? [`![${escapeBrackets(need(attrs, "alt", name))}](${url})`] : [];
    }
    case "LinkCard": {
      const href = absolute(need(attrs, "href", name), ctx);
      const description = attrs.description ? `: ${attrs.description}` : "";
      return [`- [${escapeBrackets(need(attrs, "title", name))}](${href})${description}`];
    }
    case "Downloads":
      return ctx.downloads(need(attrs, "edition", name)).split("\n");
    default:
      throw new Error(`文档转 Markdown 不支持组件 <${name} />`);
  }
}

/** 读取从 start 行开始的 JSX 开始标签，标签可以跨行，结束后同一行不能再有正文。 */
function readTag(
  lines: string[],
  start: number,
): { name: string; attrs: Attrs; selfClosing: boolean; next: number } {
  const text = lines.slice(start).join("\n");
  const open = text.match(/^\s*<([A-Z][A-Za-z0-9]*)/);
  if (!open) throw new Error(`无法识别的组件标签：${lines[start].trim()}`);

  let quote = "";
  let end = -1;
  for (let i = open[0].length; i < text.length; i++) {
    const char = text[i];
    if (quote) {
      if (char === quote) quote = "";
    } else if (char === '"' || char === "'") {
      quote = char;
    } else if (char === "{") {
      throw new Error(`组件 <${open[1]}> 的属性须为字符串字面量`);
    } else if (char === ">") {
      end = i;
      break;
    }
  }
  if (end === -1) throw new Error(`组件 <${open[1]}> 缺少结束的 >`);

  const tagText = text.slice(0, end + 1);
  const used = tagText.split("\n").length;
  const rest = lines[start + used - 1].slice(
    tagText.length - tagText.lastIndexOf("\n") - 1,
  );
  if (rest.trim()) throw new Error(`组件 <${open[1]}> 的标签后不能紧跟正文`);

  const attrs: Attrs = {};
  for (const match of tagText.matchAll(/([A-Za-z][\w-]*)=("([^"]*)"|'([^']*)')/g)) {
    attrs[match[1]] = match[3] ?? match[4];
  }
  return {
    name: open[1],
    attrs,
    selfClosing: /\/\s*>$/.test(tagText),
    next: start + used,
  };
}

function closingLine(lines: string[], from: number, name: string): number {
  let depth = 0;
  for (let i = from; i < lines.length; i++) {
    const trimmed = lines[i].trim();
    if (new RegExp(`^<${name}(\\s|>|$)`).test(trimmed) && !trimmed.endsWith("/>")) {
      depth += 1;
    } else if (trimmed === `</${name}>`) {
      if (depth === 0) return i;
      depth -= 1;
    }
  }
  throw new Error(`组件 <${name}> 缺少 </${name}>`);
}

function alert(kind: string, title: string | undefined, inner: string[]): string[] {
  const type = ALERTS[kind];
  if (!type) throw new Error(`文档转 Markdown 不支持 :::${kind}`);
  const body = collapseBlankLines(inner);
  while (body[0] === "") body.shift();
  while (body.at(-1) === "") body.pop();
  return [`[!${type}]`, ...(title ? [`**${title}**`] : []), ...body].map((line) =>
    line ? `> ${line}` : ">",
  );
}

function need(attrs: Attrs, key: string, name: string): string {
  const value = attrs[key];
  if (value === undefined) throw new Error(`组件 <${name}> 缺少 ${key} 属性`);
  return value;
}

/** 行内代码之外的站内链接改成绝对地址，锚点链接补上当前页面地址。 */
function rewriteLinks(line: string, ctx: MarkdownContext): string {
  let result = "";
  let rest = line;
  while (rest) {
    const tick = rest.match(/`+/);
    if (!tick || tick.index === undefined) {
      result += rewriteText(rest, ctx);
      break;
    }
    result += rewriteText(rest.slice(0, tick.index), ctx);
    const after = rest.slice(tick.index + tick[0].length);
    const close = after.match(new RegExp(`(?<!\`)${tick[0]}(?!\`)`));
    // 没有等长的反引号与之配对时，这串反引号只是普通字符，后面的链接照常改写。
    if (!close || close.index === undefined) {
      result += tick[0];
      rest = after;
      continue;
    }
    const codeEnd = tick.index + tick[0].length + close.index + tick[0].length;
    result += rest.slice(tick.index, codeEnd);
    rest = rest.slice(codeEnd);
  }
  return result;
}

function rewriteText(text: string, ctx: MarkdownContext): string {
  return text.replace(
    /\]\(((?:\/(?!\/)|#)[^)\s]*)/g,
    (_, target: string) => `](${absolute(target, ctx)}`,
  );
}

function absolute(href: string, ctx: MarkdownContext): string {
  if (href.startsWith("#")) return `${ctx.pageUrl}${href}`;
  if (href.startsWith("/") && !href.startsWith("//")) return `${ctx.site}${href}`;
  return href;
}

function escapeBrackets(text: string): string {
  return text.replace(/[[\]]/g, (char) => `\\${char}`);
}

function isEsmLine(line: string): boolean {
  // export 可能跨多行，只删首行会留下残片，交给作者改写。
  if (/^export\s/.test(line)) throw new Error(`文档转 Markdown 不支持 MDX export：${line}`);
  return /^import\s+(?:.+\s+from\s+)?["'][^"']+["'];?\s*$/.test(line);
}

function fenceOpening(line: string): string | undefined {
  return line.match(/^\s*(`{3,}|~{3,})/)?.[1];
}

function fenceEnd(lines: string[], start: number, fence: string): number {
  const closing = new RegExp(`^\\s*${fence[0] === "`" ? "`" : "~"}{${fence.length},}\\s*$`);
  for (let i = start + 1; i < lines.length; i++) {
    if (closing.test(lines[i])) return i;
  }
  return lines.length - 1;
}

function asideEnd(lines: string[], start: number): number {
  for (let i = start + 1; i < lines.length; i++) {
    const fence = fenceOpening(lines[i]);
    if (fence) {
      i = fenceEnd(lines, i, fence);
      continue;
    }
    if (lines[i].trim() === ":::") return i;
  }
  throw new Error(`第 ${start + 1} 行的 ${lines[start].trim()} 缺少结束的 :::`);
}

/** 去掉公共缩进：MDX 组件内的正文按 JSX 缩进书写，原样保留在 Markdown 里会被当成代码块。 */
function dedent(lines: string[]): string[] {
  const indents = lines
    .filter((line) => line.trim())
    .map((line) => line.match(/^\s*/)![0].length);
  const common = indents.length ? Math.min(...indents) : 0;
  return lines.map((line) => line.slice(Math.min(common, line.match(/^\s*/)![0].length)));
}

/** 代码块之外的连续空行合并为一行。 */
function collapseBlankLines(lines: string[]): string[] {
  const out: string[] = [];
  let fence: string | undefined;
  for (const line of lines) {
    if (fence) {
      out.push(line);
      if (new RegExp(`^\\s*\\${fence[0]}{${fence.length},}\\s*$`).test(line)) fence = undefined;
      continue;
    }
    fence = fenceOpening(line);
    if (!line.trim() && !fence && out.at(-1) === "") continue;
    out.push(fence ? line : line.trimEnd() ? line : "");
  }
  return out;
}
