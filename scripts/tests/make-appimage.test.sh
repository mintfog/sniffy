#!/usr/bin/env bash
# Copyright 2026 The mintfog Authors
# SPDX-License-Identifier: Apache-2.0
#
# 用 wails3 与 linuxdeploy 的替身验证参数与 MCP 中继的重新打包；真实 AppImage 由 CI 解包校验。
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
SCRIPT="$ROOT/scripts/make-appimage.sh"
TEST_DIR="$(mktemp -d -t sniffy-appimage-test.XXXXXX)"
trap 'rm -rf -- "$TEST_DIR"' EXIT
install -d "$TEST_DIR/tools" "$TEST_DIR/caller with spaces/input"

fail() {
  printf '测试失败: %s\n' "$1" >&2
  exit 1
}

cat > "$TEST_DIR/tools/uname" <<'MOCK_EOF'
#!/usr/bin/env bash
case "$1" in
  -s) echo Linux ;;
  -m) echo x86_64 ;;
esac
MOCK_EOF

cat > "$TEST_DIR/tools/readelf" <<'MOCK_EOF'
#!/usr/bin/env bash
machine='Advanced Micro Devices X86-64'
[[ "${!#}" != *sniffy-mcp* || -z "${MOCK_RELAY_MACHINE:-}" ]] || machine="$MOCK_RELAY_MACHINE"
printf '  Class:                             ELF64\n'
printf "  Data:                              2's complement, little endian\n"
printf '  Machine:                           %s\n' "$machine"
MOCK_EOF

# 与 Wails 一样：AppDir 与 linuxdeploy 留在 builddir，AppImage 移到 outputdir。
cat > "$TEST_DIR/tools/wails3" <<'MOCK_EOF'
#!/usr/bin/env bash
set -euo pipefail
[[ "$1 $2" == "generate appimage" ]]
shift 2
while [[ $# -gt 0 ]]; do
  case "$1" in
    -binary) binary="$2" ;;
    -builddir) builddir="$2" ;;
    -outputdir) outputdir="$2" ;;
  esac
  shift 2
done
appdir="$builddir/sniffy-x86_64.AppDir"
install -d "$appdir/usr/bin"
install -m 0755 "$binary" "$appdir/usr/bin/sniffy"
install -m 0755 "$MOCK_LINUXDEPLOY" "$builddir/linuxdeploy-x86_64.AppImage"
printf 'wails\n' > "$outputdir/sniffy-x86_64.AppImage"
MOCK_EOF

# 把 AppDir 里的 usr/bin 记进输出，供断言打包时中继已在其中。
cat > "$TEST_DIR/linuxdeploy" <<'MOCK_EOF'
#!/usr/bin/env bash
set -euo pipefail
printf '%s\n' "$PWD" "$@" "OUTPUT=$OUTPUT" "NO_STRIP=${NO_STRIP:-}" > "$MOCK_LINUXDEPLOY_LOG"
[[ "$1" == --appimage-extract-and-run && "$2" == --appdir && "$4 $5" == "--output appimage" ]]
ls "$3/usr/bin" > "$OUTPUT"
cat "$3/usr/bin/sniffy-mcp" >> "$OUTPUT"
MOCK_EOF
chmod 0755 "$TEST_DIR/tools/"* "$TEST_DIR/linuxdeploy"
export PATH="$TEST_DIR/tools:$PATH"
export MOCK_LINUXDEPLOY="$TEST_DIR/linuxdeploy"
export MOCK_LINUXDEPLOY_LOG="$TEST_DIR/linuxdeploy.log"

cd "$TEST_DIR/caller with spaces"
printf 'desktop\n' > 'input/sniffy desktop'
printf 'relay\n' > 'input/sniffy-mcp relay'
ARGS=(--binary 'input/sniffy desktop' --version v1.2.3 --arch amd64)

bash "$SCRIPT" "${ARGS[@]}" --out 'output/plain.AppImage'
[[ "$(cat output/plain.AppImage)" == wails ]] || fail '不带中继时应直接用 Wails 的 AppImage'
[[ ! -e "$MOCK_LINUXDEPLOY_LOG" ]] || fail '不带中继时不应重新打包'

bash "$SCRIPT" "${ARGS[@]}" --relay 'input/sniffy-mcp relay' --out 'output/relay.AppImage'
[[ -x output/relay.AppImage ]] || fail 'AppImage 没有可执行权限'
[[ "$(cat output/relay.AppImage)" == "$(printf 'sniffy\nsniffy-mcp\nrelay')" ]] || fail '重新打包时 usr/bin 里应有中继'
grep -Fx 'NO_STRIP=1' "$MOCK_LINUXDEPLOY_LOG" >/dev/null || fail '重新打包不应再剥离符号'
grep -Fx 'OUTPUT=sniffy-relay-x86_64.AppImage' "$MOCK_LINUXDEPLOY_LOG" >/dev/null || fail '重新打包的输出名不对'

if bash "$SCRIPT" "${ARGS[@]}" --relay 'input/missing' --out output/x.AppImage 2> "$TEST_DIR/err"; then
  fail '中继不存在时应失败'
fi
grep -F '找不到可读取的 MCP 中继' "$TEST_DIR/err" >/dev/null || fail '中继不存在时的提示不对'
if MOCK_RELAY_MACHINE=AArch64 bash "$SCRIPT" "${ARGS[@]}" --relay 'input/sniffy-mcp relay' \
  --out output/x.AppImage 2> "$TEST_DIR/err"; then
  fail '中继架构不符时应失败'
fi
grep -F 'MCP 中继架构与 --arch amd64 不匹配' "$TEST_DIR/err" >/dev/null || fail '中继架构不符时的提示不对'
[[ ! -e output/x.AppImage ]] || fail '失败时不应留下输出'

printf 'AppImage 打包脚本测试通过。\n'
