import type {
  ReleaseAsset,
  ReleaseEdition,
  ReleaseManifest,
} from "../data/release";
import { desktopAssets, formatAssetLabel, formatSize, isAppImage } from "./downloads.ts";

export const osNames: Record<string, string> = {
  darwin: "macOS",
  windows: "Windows",
  linux: "Linux",
};

export function downloadTableLabels(zh: boolean) {
  return zh
    ? { os: "系统", arch: "架构", file: "文件", size: "大小", version: "版本" }
    : {
        os: "Platform",
        arch: "Architecture",
        file: "File",
        size: "Size",
        version: "Version",
      };
}

/** 文档下载表列出的文件：桌面版列安装包与 AppImage，无界面版列全部可执行文件。 */
export function editionAssets(
  release: ReleaseManifest,
  edition: ReleaseEdition,
): ReleaseAsset[] {
  return edition === "desktop"
    ? desktopAssets(release).filter(
        (asset) => asset.kind === "installer" || isAppImage(asset),
      )
    : release.assets.filter((asset) => asset.edition === "headless");
}

/** 下载表的 Markdown 版本，附 SHA256 便于核对文件。 */
export function downloadTableMarkdown(
  release: ReleaseManifest,
  edition: ReleaseEdition,
  zh: boolean,
  archNames: Record<string, string>,
): string {
  const t = downloadTableLabels(zh);
  const rows = editionAssets(release, edition).map((asset) =>
    [
      osNames[asset.os] ?? asset.os,
      formatAssetLabel(asset, archNames),
      `[${asset.name}](${asset.url})`,
      formatSize(asset.size),
      `\`${asset.sha256}\``,
    ].join(" | "),
  );
  return [
    `| ${[t.os, t.arch, t.file, t.size, "SHA256"].join(" | ")} |`,
    "| --- | --- | --- | --- | --- |",
    ...rows.map((row) => `| ${row} |`),
    "",
    `${t.version}: ${release.version} · ${release.publishedAt}`,
  ].join("\n");
}
