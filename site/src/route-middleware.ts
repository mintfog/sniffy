import { defineRouteMiddleware } from "@astrojs/starlight/route-data";
import { getEntry } from "astro:content";
import { localePath, siteCopy, type Lang } from "./i18n/ui";
import { docLastUpdated, docMarkdownUrl, docUrl } from "./lib/llms-content";
import { docJsonLd, langFromTag, ogImage } from "./lib/seo";

export const onRequest = defineRouteMiddleware(async (context) => {
  const route = context.locals.starlightRoute;
  const site = context.site!;
  const lang = langFromTag(route.lang);
  const image = ogImage(lang, site);
  route.head.push(
    { tag: "meta", attrs: { property: "og:image", content: image.url } },
    {
      tag: "meta",
      attrs: { property: "og:image:width", content: String(image.width) },
    },
    {
      tag: "meta",
      attrs: { property: "og:image:height", content: String(image.height) },
    },
    { tag: "meta", attrs: { property: "og:image:alt", content: image.alt } },
  );
  // 404 由 not_found_handling 在任意未命中路径下返回，其 canonical 指向并不存在的 /404/。
  if (route.id === "404") {
    route.head.push({
      tag: "meta",
      attrs: { name: "robots", content: "noindex" },
    });
    return;
  }

  // 日期与 sitemap 的 lastmod 出自同一份 git 历史；浅克隆时两处都不输出。
  route.lastUpdated = docLastUpdated(route.entry.filePath);
  const { title, description } = route.entry.data;
  route.head.push(
    {
      tag: "link",
      attrs: {
        rel: "alternate",
        type: "text/markdown",
        href: docMarkdownUrl(site, route.id),
      },
    },
    {
      tag: "script",
      attrs: { type: "application/ld+json" },
      content: docJsonLd({
        lang,
        site,
        url: docUrl(site, route.id),
        title,
        description,
        updated: route.lastUpdated,
        breadcrumbs: await breadcrumbs(route.id, lang, site),
      }),
    },
  );
});

/** id 形如 docs/api/auth 或 en/docs/api/auth：首页之后从文档首页起逐级列出存在的上级页面。 */
async function breadcrumbs(id: string, lang: Lang, site: URL) {
  const crumbs = [{ name: "Sniffy", url: new URL(localePath(lang, "/"), site).href }];
  const segments = id.split("/");
  const docsRoot = segments.indexOf("docs") + 1;
  for (let end = docsRoot; end <= segments.length; end++) {
    const ancestor = segments.slice(0, end).join("/");
    const entry = await getEntry("docs", ancestor);
    if (!entry) continue;
    const isCurrent = end === segments.length;
    crumbs.push({
      name: end === docsRoot && !isCurrent ? siteCopy[lang].home.nav.docs : entry.data.title,
      url: docUrl(site, ancestor),
    });
  }
  return crumbs;
}
