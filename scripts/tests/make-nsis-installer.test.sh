#!/usr/bin/env bash
# Copyright 2026 The mintfog Authors
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
TEST_DIR="$(mktemp -d -t 'sniffy nsis tests-XXXXXX')"
trap 'rm -rf "$TEST_DIR"' EXIT

mkdir -p "$TEST_DIR/build output"
printf 'Sniffy NSIS input fixture\n' > "$TEST_DIR/build output/Sniffy.exe"
printf 'wintun fixture\n' > "$TEST_DIR/build output/wintun.dll"
printf 'relay fixture\n' > "$TEST_DIR/build output/sniffy-mcp.exe"
cd "$TEST_DIR"

# 使用真实编译器验证模板中的源文件路径，以及调用目录和空格的处理。
bash "$ROOT/scripts/make-nsis-installer.sh" \
  --binary 'build output/Sniffy.exe' \
  --version '2.0.0-beta.1' \
  --arch arm64 \
  --wintun 'build output/wintun.dll' \
  --relay 'build output/sniffy-mcp.exe' \
  --out 'install output/Sniffy-setup.exe'

test -s 'install output/Sniffy-setup.exe'
# 有 7z 时解开安装包，确认中继装在 Sniffy.exe 旁边。
if command -v 7z >/dev/null 2>&1; then
  7z x -y -o'unpacked' 'install output/Sniffy-setup.exe' >/dev/null
  test "$(cat unpacked/sniffy-mcp.exe)" = 'relay fixture'
  test -f unpacked/Sniffy.exe
fi

# 不给 --relay 时照常生成，安装包里没有中继。
bash "$ROOT/scripts/make-nsis-installer.sh" \
  --binary 'build output/Sniffy.exe' \
  --version '2.0.0' \
  --wintun 'build output/wintun.dll' \
  --out 'install output/no-relay.exe'
if command -v 7z >/dev/null 2>&1; then
  7z x -y -o'unpacked-no-relay' 'install output/no-relay.exe' >/dev/null
  test ! -e unpacked-no-relay/sniffy-mcp.exe
fi

if bash "$ROOT/scripts/make-nsis-installer.sh" --binary 'build output/Sniffy.exe' \
  --wintun 'build output/wintun.dll' --relay 'build output/missing.exe' --out 'install output/x.exe' 2>err.txt; then
  echo '缺少中继时应失败' >&2
  exit 1
fi
grep -q '找不到 MCP 中继' err.txt
test "$(cat 'build output/Sniffy.exe')" = 'Sniffy NSIS input fixture'
echo 'NSIS 安装包测试通过'
