import { localePath, siteCopy, type FaqKey, type Lang } from "../i18n/ui";
import { repository } from "./repository";

export interface FaqEntry {
  id: FaqKey;
  question: string;
  answer: string;
  /** href 是站内路径（已带语言前缀）或外部链接。 */
  link?: { label: string; href: string };
}

// 站内链接写不带语言前缀的路径，取用时按语言补齐。
const items: { id: FaqKey; href?: string }[] = [
  { id: "what", href: "/docs/" },
  { id: "free", href: repository },
  { id: "platforms", href: "/download/" },
  { id: "https", href: "/docs/https/" },
  { id: "mobile", href: "/docs/mobile/" },
  { id: "streaming", href: "/docs/workbench/" },
  { id: "compare" },
  { id: "headless", href: "/docs/headless/" },
  { id: "mcp", href: "/docs/mcp/" },
  { id: "privacy", href: "/docs/configuration/" },
];

/** 首页常见问题，首页区块、FAQPage 结构化数据与 llms-full.txt 共用同一份问答。 */
export function faqEntries(lang: Lang): FaqEntry[] {
  const copy = siteCopy[lang].home.faq.items;
  return items.map(({ id, href }) => {
    const { question, answer, link } = copy[id];
    return {
      id,
      question,
      answer,
      link:
        href && link
          ? {
              label: link,
              href: href.startsWith("/") ? localePath(lang, href) : href,
            }
          : undefined,
    };
  });
}
