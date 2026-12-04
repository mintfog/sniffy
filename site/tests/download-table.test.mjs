import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { test } from "node:test";
import { downloadTableMarkdown, editionAssets } from "../src/lib/download-table.ts";

const release = JSON.parse(
  await readFile(new URL("./fixtures/release.json", import.meta.url), "utf8"),
);
const archNames = async (lang) =>
  JSON.parse(
    await readFile(
      new URL(`../src/i18n/locales/${lang}.json`, import.meta.url),
      "utf8",
    ),
  ).download.archNames;
const appImage = {
  os: "linux",
  arch: "amd64",
  edition: "desktop",
  kind: "binary",
  name: "sniffy-desktop-linux-amd64.AppImage",
  url: "https://cdn.gosniffy.com/releases/v0.1.0-beta.1/sniffy-desktop-linux-amd64.AppImage",
  size: 31457280,
  sha256: "a".repeat(64),
};

test("无界面版的下载表列出全部可执行文件，并附 SHA256 与版本", async () => {
  const lines = downloadTableMarkdown(release, "headless", true, await archNames("zh")).split("\n");
  const arm = release.assets.find((asset) => asset.name === "sniffy-darwin-arm64");
  assert.equal(lines[0], "| 系统 | 架构 | 文件 | 大小 | SHA256 |");
  assert.equal(lines[1], "| --- | --- | --- | --- | --- |");
  assert.ok(
    lines.includes(
      `| macOS | Apple 芯片 | [sniffy-darwin-arm64](${arm.url}) | 16.1 MB | \`${arm.sha256}\` |`,
    ),
  );
  assert.equal(
    lines.slice(2, -2).length,
    release.assets.filter((asset) => asset.edition === "headless").length,
  );
  assert.deepEqual(lines.slice(-2), ["", "版本: 0.1.0-beta.1 · 2026-09-14"]);
});

test("桌面版的下载表只列安装包与 AppImage", async () => {
  const withAppImage = { ...release, assets: [...release.assets, appImage] };
  assert.deepEqual(
    editionAssets(withAppImage, "desktop").map((asset) => asset.name),
    [
      "sniffy-desktop-darwin-amd64-installer.dmg",
      "sniffy-desktop-darwin-arm64-installer.dmg",
      "sniffy-desktop-linux-amd64-installer.deb",
      "sniffy-desktop-windows-amd64-installer.exe",
      appImage.name,
    ],
  );
  const table = downloadTableMarkdown(withAppImage, "desktop", false, await archNames("en"));
  assert.match(table, /^\| Platform \| Architecture \| File \| Size \| SHA256 \|$/m);
  assert.ok(
    table.includes(
      `| Linux | x64 · AppImage | [${appImage.name}](${appImage.url}) | 30.0 MB | \`${appImage.sha256}\` |`,
    ),
  );
  assert.ok(table.endsWith("\nVersion: 0.1.0-beta.1 · 2026-09-14"));
});
