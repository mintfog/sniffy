import { defineConfig } from "astro/config";
import sitemap from "@astrojs/sitemap";
import starlight from "@astrojs/starlight";
import { sidebar } from "./src/data/sidebar.ts";
import { newestCommitDates } from "./src/lib/git-history.ts";

const docsDir = "src/content/docs";

const locales = {
  root: { label: "简体中文", lang: "zh-CN" },
  en: { label: "English", lang: "en" },
};

/** 文档页地址与内容文件一一对应：/en/docs/api/ 对应 en/docs/api.mdx 或 en/docs/api/index.mdx。 */
function docLastModified(url) {
  const slug = new URL(url).pathname.replace(/^\/|\/$/g, "");
  const dates = newestCommitDates(docsDir);
  for (const name of [slug, `${slug}/index`]) {
    for (const ext of [".md", ".mdx"]) {
      const date = dates.get(`${docsDir}/${name}${ext}`);
      if (date) return date;
    }
  }
}

export default defineConfig({
  site: "https://gosniffy.com",
  // :where 不增加选择器权重，让组件与共享样式按选择器本身的权重覆盖。
  scopedStyleStrategy: "where",
  integrations: [
    starlight({
      title: "Sniffy",
      favicon: "/sniffy-mark.png",
      defaultLocale: "root",
      locales,
      social: [
        {
          icon: "github",
          label: "GitHub",
          href: "https://github.com/mintfog/sniffy",
        },
      ],
      customCss: ["./src/styles/docs.css"],
      components: {
        SiteTitle: "./src/components/docs/SiteTitle.astro",
        PageTitle: "./src/components/docs/PageTitle.astro",
      },
      routeMiddleware: "./src/route-middleware.ts",
      sidebar,
    }),
    // Starlight 发现这里已接入 sitemap 时会跳过自带的那份，i18n 需与上面的 locales 保持一致。
    sitemap({
      i18n: {
        defaultLocale: "root",
        locales: Object.fromEntries(
          Object.entries(locales).map(([key, { lang }]) => [key, lang]),
        ),
      },
      serialize(item) {
        const date = docLastModified(item.url);
        return date ? { ...item, lastmod: date.toISOString() } : item;
      },
    }),
  ],
});
