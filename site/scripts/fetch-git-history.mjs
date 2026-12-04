// Workers Builds 以浅克隆检出仓库，构建前补齐提交历史，文档的更新时间才能按每个文件的真实提交计算。
// 只在 Workers Builds（WORKERS_CI=1）里联网；补不齐时构建照常进行，页面不输出更新时间。
import { spawnSync } from "node:child_process";

function git(args, options = {}) {
  return spawnSync("git", args, { encoding: "utf8", ...options });
}

if (
  process.env.WORKERS_CI === "1" &&
  git(["rev-parse", "--is-shallow-repository"]).stdout?.trim() === "true"
) {
  const fetch = git(["fetch", "--unshallow", "--quiet"], {
    stdio: "inherit",
    timeout: 120_000,
  });
  if (fetch.status !== 0) {
    console.warn("补齐 git 历史失败，本次构建不输出页面的更新时间");
  }
}
