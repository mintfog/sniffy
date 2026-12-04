import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { devNull, tmpdir } from "node:os";
import { join } from "node:path";
import { pathToFileURL } from "node:url";
import { after, test } from "node:test";
import { newestCommitDates } from "../src/lib/git-history.ts";

const root = mkdtempSync(join(tmpdir(), "sniffy-git-history-"));
after(() => rmSync(root, { recursive: true, force: true }));

// 与开发者自己的 git 配置隔离：提交签名、钩子等都不该影响测试仓库。
const isolated = {
  ...process.env,
  GIT_CONFIG_GLOBAL: devNull,
  GIT_CONFIG_NOSYSTEM: "1",
  GIT_AUTHOR_NAME: "test",
  GIT_AUTHOR_EMAIL: "test@example.com",
  GIT_COMMITTER_NAME: "test",
  GIT_COMMITTER_EMAIL: "test@example.com",
};

function git(cwd, args, date) {
  const result = spawnSync("git", args, {
    cwd,
    encoding: "utf8",
    env: date ? { ...isolated, GIT_AUTHOR_DATE: date, GIT_COMMITTER_DATE: date } : isolated,
  });
  assert.equal(result.status, 0, result.stderr);
}

function commit(repo, files, date) {
  for (const [path, content] of Object.entries(files)) {
    mkdirSync(join(repo, path, ".."), { recursive: true });
    writeFileSync(join(repo, path), content);
  }
  git(repo, ["add", "--all"]);
  git(repo, ["commit", "--quiet", "--message", date], date);
}

const repo = join(root, "repo");
mkdirSync(repo);
git(repo, ["-c", "init.defaultBranch=main", "init", "--quiet"]);
commit(
  repo,
  {
    "site/src/content/docs/a.md": "1",
    "site/src/content/docs/b.md": "1",
    "other.md": "1",
  },
  "2026-01-01T00:00:00Z",
);
commit(
  repo,
  { "site/src/content/docs/a.md": "2", "site/src/content/docs/中文.md": "1" },
  "2026-03-01T00:00:00Z",
);
// 最新的一次提交带着更早的时间（例如变基或时钟偏差），不能把 a.md 的时间拉回去。
commit(
  repo,
  { "site/src/content/docs/a.md": "3", "site/src/content/docs/b.md": "2" },
  "2026-02-01T00:00:00Z",
);

test("取目录下每个文件最近的提交时间，路径相对工作目录，非 ASCII 文件名原样作键", () => {
  assert.deepEqual(
    newestCommitDates("src/content/docs", join(repo, "site")),
    new Map([
      ["src/content/docs/a.md", new Date("2026-03-01T00:00:00Z")],
      ["src/content/docs/b.md", new Date("2026-02-01T00:00:00Z")],
      ["src/content/docs/中文.md", new Date("2026-03-01T00:00:00Z")],
    ]),
  );
});

test("浅克隆里的提交时间不可信，返回空表且只提示一次", (t) => {
  const shallow = join(root, "shallow");
  git(root, ["clone", "--quiet", "--depth", "1", pathToFileURL(repo).href, shallow]);
  const warn = t.mock.method(console, "warn", () => {});
  assert.equal(newestCommitDates("src/content/docs", join(shallow, "site")).size, 0);
  assert.equal(newestCommitDates("src", join(shallow, "site")).size, 0);
  assert.equal(warn.mock.callCount(), 1);
});

test("不在 git 仓库里时返回空表", () => {
  const plain = join(root, "plain");
  mkdirSync(plain);
  assert.equal(newestCommitDates("src", plain).size, 0);
});
