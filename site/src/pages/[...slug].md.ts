import type { APIRoute, GetStaticPaths } from "astro";
import { getCollection, type CollectionEntry } from "astro:content";
import { entryLang, pageLabels, renderDoc } from "../lib/llms-content";
import { pageMarkdown } from "../lib/llms";

/** 每篇文档的 Markdown 版本：/docs/rules/ 对应 /docs/rules.md。 */
export const getStaticPaths = (async () =>
  (await getCollection("docs")).map((entry) => ({
    params: { slug: entry.id },
    props: { entry },
  }))) satisfies GetStaticPaths;

export const GET: APIRoute<{ entry: CollectionEntry<"docs"> }> = ({
  props,
  site,
}) =>
  new Response(
    pageMarkdown(renderDoc(props.entry, site!), pageLabels(entryLang(props.entry))),
    { headers: { "Content-Type": "text/markdown; charset=utf-8" } },
  );
