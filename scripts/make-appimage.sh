#!/usr/bin/env bash
# Copyright 2026 The mintfog Authors
# SPDX-License-Identifier: Apache-2.0
#
# 依赖与 go.mod 相同版本的 wails3、GTK 4 / WebKitGTK 6.0 开发包及 linuxdeploy 运行工具。
# Wails 生成器会下载 linuxdeploy，打包须在目标架构的 Linux 主机执行。
# --relay 是 MCP 中继，装为 usr/bin/sniffy-mcp；Wails 只往 AppDir 放一个二进制，
# 中继在 Wails 打包后放进它留下的 AppDir，再用同一个 linuxdeploy 重新打包。
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
BINARY=""
VERSION=""
ARCH=""
OUT=""
RELAY=""

fail() {
  printf '错误: %s\n' "$*" >&2
  exit 1
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --binary|--version|--arch|--out|--relay)
      [[ $# -ge 2 && -n "$2" && "$2" != -* ]] || fail "$1 缺少参数值"
      case "$1" in
        --binary) BINARY="$2" ;;
        --version) VERSION="${2#v}" ;;
        --arch) ARCH="$2" ;;
        --out) OUT="$2" ;;
        --relay) RELAY="$2" ;;
      esac
      shift 2
      ;;
    -h|--help)
      printf '用法: %s --binary <exe> --version <ver> --arch <amd64|arm64> --out <AppImage> [--relay <sniffy-mcp>]\n' "$0"
      exit 0
      ;;
    *) fail "未知参数: $1" ;;
  esac
done

[[ -n "$BINARY" && -n "$VERSION" && -n "$ARCH" && -n "$OUT" ]] || fail "--binary、--version、--arch、--out 必填"
[[ "$(uname -s)" == Linux ]] || fail "AppImage 需要在 Linux 主机打包"
case "$ARCH:$(uname -m)" in
  amd64:x86_64) APPIMAGE_ARCH=x86_64; ELF_MACHINE='Advanced Micro Devices X86-64' ;;
  arm64:aarch64) APPIMAGE_ARCH=aarch64; ELF_MACHINE=AArch64 ;;
  *) fail "--arch 必须为与打包主机一致的 amd64 或 arm64" ;;
esac
for tool in wails3 readelf realpath; do
  command -v "$tool" >/dev/null 2>&1 || fail "未找到 $tool"
done
[[ -f "$BINARY" && -r "$BINARY" ]] || fail "找不到可读取的二进制 $BINARY"
BINARY="$(realpath -- "$BINARY")"
OUT="$(realpath -m -- "$OUT")"
[[ "$BINARY" != "$OUT" ]] || fail "--out 不能覆盖输入二进制"
[[ ! -d "$OUT" ]] || fail "--out 必须指向文件"
# check_elf <路径> <名称>：确认是与 --arch 一致的小端 ELF64。
check_elf() {
  local header
  header="$(LC_ALL=C readelf --file-header -- "$1")"
  grep -Eq 'Class:[[:space:]]+ELF64$' <<< "$header" || fail "$2必须为 ELF64"
  grep -Eq "Data:[[:space:]]+2's complement, little endian$" <<< "$header" || fail "$2必须使用小端字节序"
  grep -Eq "Machine:[[:space:]]+$ELF_MACHINE$" <<< "$header" || fail "$2架构与 --arch $ARCH 不匹配"
}
check_elf "$BINARY" 输入二进制
if [[ -n "$RELAY" ]]; then
  [[ -f "$RELAY" && -r "$RELAY" ]] || fail "找不到可读取的 MCP 中继 $RELAY"
  RELAY="$(realpath -- "$RELAY")"
  check_elf "$RELAY" "MCP 中继"
fi

TEMP_DIR="$(mktemp -d -t sniffy-appimage.XXXXXX)"
PUBLISH_TEMP=""
cleanup() {
  rm -rf -- "$TEMP_DIR"
  [[ -z "$PUBLISH_TEMP" ]] || rm -f -- "$PUBLISH_TEMP"
}
trap cleanup EXIT
install -m 0755 "$BINARY" "$TEMP_DIR/sniffy"
install -m 0644 "$ROOT/build/appicon.png" "$TEMP_DIR/sniffy.png"
cat > "$TEMP_DIR/sniffy.desktop" <<'DESKTOP_EOF'
[Desktop Entry]
Type=Application
Name=Sniffy
Exec=sniffy
Icon=sniffy
Terminal=false
Categories=Development;Network;
StartupNotify=true
DESKTOP_EOF

# linuxdeploy 的 AppImage 输出插件也需要解包运行，以兼容未挂载 FUSE 的构建环境。
APPIMAGE_EXTRACT_AND_RUN=1 VERSION="$VERSION" wails3 generate appimage \
  -binary "$TEMP_DIR/sniffy" -icon "$TEMP_DIR/sniffy.png" \
  -desktopfile "$TEMP_DIR/sniffy.desktop" \
  -builddir "$TEMP_DIR/build" -outputdir "$TEMP_DIR"
PACKAGE="$TEMP_DIR/sniffy-${APPIMAGE_ARCH}.AppImage"
[[ -s "$PACKAGE" ]] || fail "AppImage 未生成"
if [[ -n "$RELAY" ]]; then
  APP_DIR="$TEMP_DIR/build/sniffy-${APPIMAGE_ARCH}.AppDir"
  LINUXDEPLOY="$TEMP_DIR/build/linuxdeploy-${APPIMAGE_ARCH}.AppImage"
  [[ -d "$APP_DIR/usr/bin" && -x "$LINUXDEPLOY" ]] || fail "Wails 没有留下 AppDir 或 linuxdeploy，无法放入 MCP 中继"
  install -m 0755 "$RELAY" "$APP_DIR/usr/bin/sniffy-mcp"
  # 与 Wails 自己的第二次调用相同：linuxdeploy 重新部署 AppDir 里的依赖再打包，库已剥离过，这次不再剥离。
  # 中继是纯 Go 的静态 ELF，没有要部署的依赖。
  PACKAGE="$TEMP_DIR/build/sniffy-relay-${APPIMAGE_ARCH}.AppImage"
  (cd "$TEMP_DIR/build" && APPIMAGE_EXTRACT_AND_RUN=1 VERSION="$VERSION" NO_STRIP=1 \
    OUTPUT="$(basename "$PACKAGE")" "$LINUXDEPLOY" --appimage-extract-and-run \
    --appdir "$APP_DIR" --output appimage)
  [[ -s "$PACKAGE" ]] || fail "放入 MCP 中继后 AppImage 未生成"
fi

OUT_DIR="$(dirname "$OUT")"
mkdir -p "$OUT_DIR"
PUBLISH_TEMP="$(mktemp "$OUT_DIR/.sniffy-appimage.XXXXXX")"
install -m 0755 "$PACKAGE" "$PUBLISH_TEMP"
mv -f -- "$PUBLISH_TEMP" "$OUT"
PUBLISH_TEMP=""
printf '>> 完成: %s\n' "$OUT"
