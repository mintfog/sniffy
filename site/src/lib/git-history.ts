import { spawnSync } from "node:child_process";

const cache = new Map<string, Map<string, Date>>();
let warnedShallow = false;

/**
 * 读取 dir 下每个文件最近一次提交的时间，键为相对 cwd 的正斜杠路径。
 * 浅克隆里每个文件都会落在同一次提交上，日期不可信，此时与没有 git 一样返回空表：宁可不标日期，也不标错。
 */
export function newestCommitDates(
  dir: string,
  cwd: string = process.cwd(),
): Map<string, Date> {
  const key = `${cwd}\0${dir}`;
  let dates = cache.get(key);
  if (!dates) {
    dates = readNewestCommitDates(dir, cwd);
    cache.set(key, dates);
  }
  return dates;
}

function readNewestCommitDates(dir: string, cwd: string): Map<string, Date> {
  const dates = new Map<string, Date>();
  const shallow = git(["rev-parse", "--is-shallow-repository"], cwd);
  if (shallow === undefined) return dates;
  if (shallow.trim() === "true") {
    if (!warnedShallow) {
      warnedShallow = true;
      console.warn("仓库是浅克隆，本次构建不输出页面的更新时间");
    }
    return dates;
  }

  // 关掉 quotePath，非 ASCII 文件名才会原样输出，而不是转义成加引号的八进制序列。
  const log = git(
    [
      "-c",
      "core.quotePath=false",
      "log",
      "--format=t:%ct",
      "--name-only",
      "--relative",
      "--",
      dir,
    ],
    cwd,
  );
  if (log === undefined) return dates;

  let committedAt = 0;
  for (const line of log.split("\n")) {
    if (line.startsWith("t:")) {
      committedAt = Number(line.slice(2)) * 1000;
      continue;
    }
    if (!line) continue;
    // 提交顺序不保证与提交时间一致，取同一文件出现过的最大时间。
    const known = dates.get(line);
    if (!known || known.getTime() < committedAt) {
      dates.set(line, new Date(committedAt));
    }
  }
  return dates;
}

function git(args: string[], cwd: string): string | undefined {
  const result = spawnSync("git", args, {
    cwd,
    encoding: "utf8",
    maxBuffer: 32 * 1024 * 1024,
  });
  return result.status === 0 ? result.stdout : undefined;
}
