import { getCollection, type CollectionEntry } from "astro:content";
import { screenshotUrl } from "../components/docs/screenshots";
import { faqEntries } from "../data/faq";
import { release } from "../data/release";
import { repository } from "../data/repository";
import { sidebar } from "../data/sidebar";
import { localePath, otherLang, siteCopy, type Lang } from "../i18n/ui";
import { docToMarkdown } from "./doc-markdown";
import { downloadTableMarkdown } from "./download-table";
import { newestCommitDates } from "./git-history";
import {
  fill,
  llmsFull,
  llmsIndex,
  type LlmsLink,
  type LlmsSection,
  type MarkdownPage,
  type PageLabels,
} from "./llms";

type DocEntry = CollectionEntry<"docs">;

const docsDir = "src/content/docs";

// 许可声明对理解和使用 Sniffy 帮助不大，放进 Optional 区。
const optionalSlugs = new Set(["docs/third-party"]);

export function entryLang(entry: DocEntry): Lang {
  return entry.id === "en" || entry.id.startsWith("en/") ? "en" : "zh";
}

export function docUrl(site: URL, id: string): string {
  return new URL(`/${id}/`, site).href;
}

export function docMarkdownUrl(site: URL, id: string): string {
  return new URL(`/${id}.md`, site).href;
}

/** 文档源文件最近一次提交的时间；拿不到可信的 git 历史时为 undefined。 */
export function docLastUpdated(filePath: string | undefined): Date | undefined {
  return filePath ? newestCommitDates(docsDir).get(filePath) : undefined;
}

export function pageLabels(lang: Lang): PageLabels {
  const copy = siteCopy[lang].llms;
  return { source: copy.pageSource, updated: copy.lastUpdated };
}

export function renderDoc(entry: DocEntry, site: URL): MarkdownPage {
  const lang = entryLang(entry);
  const url = docUrl(site, entry.id);
  return {
    title: entry.data.title,
    description: entry.data.description,
    url,
    updated: docLastUpdated(entry.filePath),
    body: docToMarkdown(entry.body ?? "", {
      site: site.origin,
      pageUrl: url,
      screenshot: (src) => screenshotUrl(src, lang === "zh"),
      downloads: (edition) => {
        if (edition !== "desktop" && edition !== "headless") {
          throw new Error(`${entry.filePath}: 未知的下载表 ${edition}`);
        }
        return downloadTableMarkdown(
          release,
          edition,
          lang === "zh",
          siteCopy[lang].download.archNames,
        );
      },
    }),
  };
}

/** 按文档侧栏的分组与顺序列出某种语言的文档；侧栏之外的页面归到 optional。 */
async function orderedDocs(lang: Lang) {
  const entries = new Map(
    (await getCollection("docs"))
      .filter((entry) => entryLang(entry) === lang)
      .map((entry) => [entry.id, entry]),
  );
  const take = (slug: string): DocEntry => {
    const id = lang === "zh" ? slug : `en/${slug}`;
    const entry = entries.get(id);
    if (!entry) throw new Error(`侧栏引用的文档 ${id} 不存在`);
    entries.delete(id);
    return entry;
  };
  const label = (item: { label: string; translations: { en: string } }) =>
    lang === "zh" ? item.label : item.translations.en;

  let index: DocEntry | undefined;
  const sections: { title: string; entries: DocEntry[] }[] = [];
  const optional: DocEntry[] = [];
  for (const item of sidebar) {
    if (!("items" in item)) {
      index = take(item.slug);
      continue;
    }
    const pages: DocEntry[] = [];
    for (const page of item.items) {
      (optionalSlugs.has(page.slug) ? optional : pages).push(take(page.slug));
    }
    if (pages.length) sections.push({ title: label(item), entries: pages });
  }
  optional.push(...entries.values());
  if (!index) throw new Error("侧栏缺少文档首页");
  return { index, sections, optional };
}

function facts(lang: Lang, site: URL, file: "llms.txt" | "llms-full.txt"): string[] {
  const t = siteCopy[lang].llms.facts;
  // 尖括号自动链接：裸 URL 后紧跟全角标点时，GFM 会把标点算进链接。
  const url = (path: string, target: Lang = lang) =>
    `<${new URL(localePath(target, path), site).href}>`;
  return [
    fill(t.website, { url: url("/") }),
    fill(t.docs, { url: url("/docs.md") }),
    fill(t.download, { url: url("/download/") }),
    fill(t.source, { url: `<${repository}>` }),
    fill(t.release, {
      version: `v${release.version}`,
      date: release.publishedAt.slice(0, 10),
    }),
    ...(release.notesUrl
      ? [fill(t.releaseNotes, { url: `<${release.notesUrl}>` })]
      : []),
    ...(file === "llms.txt" ? [fill(t.fullText, { url: url("/llms-full.txt") })] : []),
    fill(t.otherLanguage, { url: url(`/${file}`, otherLang(lang)) }),
  ];
}

function summary(lang: Lang): string {
  return siteCopy[lang].home.faq.items.what.answer;
}

export async function llmsIndexText(lang: Lang, site: URL): Promise<string> {
  const { sections, optional } = await orderedDocs(lang);
  const link = (entry: DocEntry): LlmsLink => ({
    title: entry.data.title,
    description: entry.data.description,
    url: docMarkdownUrl(site, entry.id),
  });
  return llmsIndex({
    title: "Sniffy",
    summary: summary(lang),
    facts: facts(lang, site, "llms.txt"),
    note: siteCopy[lang].llms.markdownNote,
    sections: sections.map(
      (section): LlmsSection => ({
        title: section.title,
        links: section.entries.map(link),
      }),
    ),
    optional: optional.map(link),
  });
}

export async function llmsFullText(lang: Lang, site: URL): Promise<string> {
  const { index, sections, optional } = await orderedDocs(lang);
  return llmsFull({
    title: "Sniffy",
    summary: summary(lang),
    facts: facts(lang, site, "llms-full.txt"),
    faqTitle: siteCopy[lang].home.faq.title,
    faq: faqEntries(lang).map(({ question, answer, link }) => ({
      question,
      answer,
      link: link && { label: link.label, url: new URL(link.href, site).href },
    })),
    pages: [index, ...sections.flatMap((section) => section.entries), ...optional].map(
      (entry) => renderDoc(entry, site),
    ),
    labels: pageLabels(lang),
  });
}
