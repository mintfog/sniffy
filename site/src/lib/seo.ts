import type { FaqEntry } from "../data/faq";
import type { ReleaseManifest } from "../data/release";
import { repository } from "../data/repository";
import { languages, localePath, siteCopy, type Lang } from "../i18n/ui";

const license = "https://www.apache.org/licenses/LICENSE-2.0";

export function ogImage(lang: Lang, site: URL) {
  return {
    url: new URL(`/og/${lang}.jpg`, site).href,
    width: 1200,
    height: 630,
    alt: siteCopy[lang].home.meta.ogImageAlt,
  };
}

/** Starlight 的路由语言是 BCP 47 标签（zh-CN / en），映射回站点的语言键。 */
export function langFromTag(tag: string): Lang {
  return tag.toLowerCase().startsWith("en") ? "en" : "zh";
}

/** 网站、软件、源码与作者不分语言，中英文页面用同一个 @id 指向同一个实体。 */
function entityIds(site: URL) {
  const root = new URL("/", site).href;
  return {
    website: `${root}#website`,
    software: `${root}#software`,
    source: `${root}#source`,
    author: `${root}#author`,
  };
}

function sharedNodes(site: URL) {
  const ids = entityIds(site);
  return [
    {
      "@type": "WebSite",
      "@id": ids.website,
      url: new URL("/", site).href,
      name: "Sniffy",
      inLanguage: Object.values(languages).map((language) => language.htmlLang),
      publisher: { "@id": ids.author },
    },
    {
      "@type": "Organization",
      "@id": ids.author,
      name: siteCopy.en.home.footer.copyright,
      url: repository,
      logo: new URL("/sniffy-mark.png", site).href,
    },
  ];
}

function softwareNodes(lang: Lang, site: URL, release: ReleaseManifest) {
  const ids = entityIds(site);
  const { meta, features } = siteCopy[lang].home;
  return [
    {
      "@type": "SoftwareApplication",
      "@id": ids.software,
      name: "Sniffy",
      url: new URL(localePath(lang, "/"), site).href,
      description: meta.description,
      applicationCategory: "DeveloperApplication",
      operatingSystem: "macOS, Windows, Linux",
      softwareVersion: release.version,
      dateModified: release.publishedAt,
      ...(release.notesUrl ? { releaseNotes: release.notesUrl } : {}),
      downloadUrl: new URL(localePath(lang, "/download/"), site).href,
      featureList: Object.values(features.cards).map((card) => card.title),
      image: ogImage(lang, site).url,
      screenshot: {
        "@type": "ImageObject",
        url: `https://cdn.gosniffy.com/readme/v1/${languages[lang].htmlLang}/hero.png`,
        width: 2880,
        height: 1800,
        caption: meta.screenshotAlt,
      },
      license,
      isAccessibleForFree: true,
      offers: { "@type": "Offer", price: "0", priceCurrency: "USD" },
      author: { "@id": ids.author },
      publisher: { "@id": ids.author },
      sameAs: [repository],
    },
    {
      "@type": "SoftwareSourceCode",
      "@id": ids.source,
      name: "Sniffy",
      codeRepository: repository,
      programmingLanguage: ["Go", "TypeScript"],
      license,
      author: { "@id": ids.author },
      targetProduct: { "@id": ids.software },
    },
  ];
}

export interface SitePage {
  lang: Lang;
  site: URL;
  url: string;
  title: string;
  description: string;
  release: ReleaseManifest;
  /** 页面上展示的常见问题，结构化数据里的问答必须与页面文字一致。 */
  faq?: FaqEntry[];
}

/** 首页与下载页的结构化数据。 */
export function sitePageJsonLd(page: SitePage): string {
  const ids = entityIds(page.site);
  const inLanguage = languages[page.lang].htmlLang;
  const graph: object[] = [
    {
      "@type": "WebPage",
      "@id": `${page.url}#webpage`,
      url: page.url,
      name: page.title,
      description: page.description,
      inLanguage,
      isPartOf: { "@id": ids.website },
      about: { "@id": ids.software },
      primaryImageOfPage: ogImage(page.lang, page.site).url,
    },
    ...sharedNodes(page.site),
    ...softwareNodes(page.lang, page.site, page.release),
  ];
  if (page.faq?.length) {
    graph.push({
      "@type": "FAQPage",
      "@id": `${page.url}#faq`,
      url: page.url,
      inLanguage,
      mainEntity: page.faq.map((item) => ({
        "@type": "Question",
        name: item.question,
        acceptedAnswer: { "@type": "Answer", text: item.answer },
      })),
    });
  }
  return serialize(graph);
}

export interface DocPage {
  lang: Lang;
  site: URL;
  url: string;
  title: string;
  description?: string;
  updated?: Date;
  /** 从首页到当前页的层级，末项是当前页。 */
  breadcrumbs: { name: string; url: string }[];
}

/** 文档页的结构化数据。软件实体的完整描述在首页与下载页，这里只按 @id 引用。 */
export function docJsonLd(page: DocPage): string {
  const ids = entityIds(page.site);
  return serialize([
    {
      "@type": "TechArticle",
      "@id": `${page.url}#article`,
      headline: page.title,
      ...(page.description ? { description: page.description } : {}),
      url: page.url,
      mainEntityOfPage: page.url,
      inLanguage: languages[page.lang].htmlLang,
      ...(page.updated ? { dateModified: page.updated.toISOString() } : {}),
      image: ogImage(page.lang, page.site).url,
      author: { "@id": ids.author },
      publisher: { "@id": ids.author },
      isPartOf: { "@id": ids.website },
      about: { "@id": ids.software },
    },
    {
      "@type": "BreadcrumbList",
      "@id": `${page.url}#breadcrumb`,
      itemListElement: page.breadcrumbs.map((crumb, index) => ({
        "@type": "ListItem",
        position: index + 1,
        name: crumb.name,
        item: crumb.url,
      })),
    },
    ...sharedNodes(page.site),
  ]);
}

function serialize(graph: object[]): string {
  // 内联进 <script> 时 "</" 会提前闭合标签，统一转义尖括号。
  return JSON.stringify({ "@context": "https://schema.org", "@graph": graph }).replace(
    /</g,
    "\\u003c",
  );
}
