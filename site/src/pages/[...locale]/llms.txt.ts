import type { APIRoute, GetStaticPaths } from "astro";
import { languages, type Lang } from "../../i18n/ui";
import { llmsIndexText } from "../../lib/llms-content";

export const getStaticPaths = (() =>
  (Object.keys(languages) as Lang[]).map((lang) => ({
    params: { locale: languages[lang].base.slice(1) || undefined },
    props: { lang },
  }))) satisfies GetStaticPaths;

export const GET: APIRoute<{ lang: Lang }> = async ({ props, site }) =>
  new Response(await llmsIndexText(props.lang, site!), {
    headers: { "Content-Type": "text/plain; charset=utf-8" },
  });
