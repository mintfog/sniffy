#!/usr/bin/env bash
# Copyright 2025 The mintfog Authors
# SPDX-License-Identifier: Apache-2.0
#
# build-windows-desktop.sh — 交叉编译 Windows 桌面 GUI（Wails v3）
#
# 用法:
#   bash scripts/build-windows-desktop.sh              # 默认编译 amd64
#   bash scripts/build-windows-desktop.sh --arch arm64 # 编译 arm64
#   bash scripts/build-windows-desktop.sh --nsis       # 编译 + 生成 NSIS 安装包
#
# 产物: 免安装 zip(Sniffy.exe + wintun.dll + 第三方声明);--nsis 时另有安装包。
# wintun.dll 由 sniffy-release 从 wintun.net 官方发布包取出并校验摘要，首次构建需联网。
#   bash scripts/build-windows-desktop.sh --skip-frontend  # 跳过前端构建（已有 dist）
#
# 前置依赖:
#   - Go >= 1.27.3
#   - Node.js >= 16 + npm
#   - [可选] nsis (apt: nsis) 用于生成安装包
#
# 说明: Wails v3 的 Windows 后端使用纯 Go 的 go-webview2，无需 CGO / mingw，
#       因此可在任意操作系统上用 `CGO_ENABLED=0 GOOS=windows` 直接交叉编译，无需 wails CLI。
#
set -euo pipefail

# ── 颜色输出 ──────────────────────────────────────────────
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
CYAN='\033[0;36m'
BOLD='\033[1m'
NC='\033[0m' # No Color

log_info()  { echo -e "${CYAN}[INFO]${NC}  $*"; }
log_ok()    { echo -e "${GREEN}[OK]${NC}    $*"; }
log_warn()  { echo -e "${YELLOW}[WARN]${NC}  $*"; }
log_error() { echo -e "${RED}[ERROR]${NC} $*"; }
log_step()  { echo -e "\n${BOLD}══════════════════════════════════════════${NC}"; echo -e "${BOLD}  $*${NC}"; echo -e "${BOLD}══════════════════════════════════════════${NC}"; }

# ── 项目根目录 ────────────────────────────────────────────
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

# ── 参数解析 ──────────────────────────────────────────────
ARCH="amd64"
BUILD_NSIS=false
SKIP_FRONTEND=false
CLEAN_BUILD=false
VERSION=""

while [[ $# -gt 0 ]]; do
  case "$1" in
    --arch)
      ARCH="$2"; shift 2 ;;
    --nsis)
      BUILD_NSIS=true; shift ;;
    --skip-frontend)
      SKIP_FRONTEND=true; shift ;;
    --clean)
      CLEAN_BUILD=true; shift ;;
    --version)
      VERSION="$2"; shift 2 ;;
    -h|--help)
      echo "用法: $0 [OPTIONS]"
      echo ""
      echo "选项:"
      echo "  --arch <amd64|arm64>  目标架构 (默认: amd64)"
      echo "  --nsis                生成 NSIS 安装包"
      echo "  --skip-frontend       跳过前端构建（使用已有 web/dist）"
      echo "  --clean               清理旧构建产物后再编译"
      echo "  --version <ver>       覆盖版本号 (默认读取 wails.json)"
      echo "  -h, --help            显示帮助"
      exit 0
      ;;
    *)
      log_error "未知参数: $1"; exit 1 ;;
  esac
done

# 版本号：从 wails.json 读取或使用参数覆盖
if [ -z "$VERSION" ]; then
  VERSION=$(grep -oP '"productVersion"\s*:\s*"\K[^"]+' wails.json 2>/dev/null || echo "0.0.0")
fi

# ── 变量 ──────────────────────────────────────────────────
DIST_DIR="$ROOT/dist"
DESKTOP_CMD_DIR="$ROOT/cmd/sniffy-desktop"
FRONTEND_DIR="$ROOT/web"
OUTPUT_NAME="sniffy-desktop-windows-${ARCH}"
OUTPUT_EXE="${DIST_DIR}/${OUTPUT_NAME}.exe"
OUTPUT_ZIP="${DIST_DIR}/${OUTPUT_NAME}.zip"
RELAY_EXE="${DIST_DIR}/sniffy-mcp-windows-${ARCH}.exe"

# 架构校验（Wails v3 Windows 无需 CGO，故不需要 mingw 交叉编译器）
case "$ARCH" in
  amd64|arm64) ;;
  *)
    log_error "不支持的架构: $ARCH (仅支持 amd64, arm64)"
    exit 1
    ;;
esac

# ── 打印构建信息 ──────────────────────────────────────────
log_step "Sniffy Windows Desktop 构建"
log_info "版本:         ${VERSION}"
log_info "目标架构:     windows/${ARCH}"
log_info "构建方式:     CGO_ENABLED=0 纯 Go(go-webview2)"
log_info "输出路径:     ${OUTPUT_ZIP}"
log_info "生成安装包:   ${BUILD_NSIS}"
log_info "跳过前端:     ${SKIP_FRONTEND}"
echo ""

# ── 环境检查 ──────────────────────────────────────────────
log_step "Step 1/5: 检查构建环境"

check_cmd() {
  local cmd="$1"
  local install_hint="$2"
  if command -v "$cmd" &>/dev/null; then
    local ver
    ver=$("$cmd" --version 2>&1 | head -1 || echo "unknown")
    log_ok "$cmd 已安装: $ver"
    return 0
  else
    log_error "$cmd 未找到。安装方式: $install_hint"
    return 1
  fi
}

MISSING=0

# Go
if ! check_cmd "go" "https://go.dev/dl/"; then
  MISSING=$((MISSING+1))
fi

# Node.js
if ! check_cmd "node" "apt install nodejs 或 https://nodejs.org/"; then
  MISSING=$((MISSING+1))
fi

# npm
if ! check_cmd "npm" "随 Node.js 一起安装"; then
  MISSING=$((MISSING+1))
fi

# Wails v3 Windows 后端纯 Go(go-webview2)，无需 mingw / CGO。此处仅做信息提示，不作硬性依赖。
log_info "Wails v3 Windows 构建使用 CGO_ENABLED=0，无需 mingw-w64 交叉编译器。"

# NSIS（仅在需要生成安装包时检查）
if [ "$BUILD_NSIS" = true ]; then
  if ! check_cmd "makensis" "apt install nsis"; then
    MISSING=$((MISSING+1))
  fi
fi

if [ "$MISSING" -gt 0 ]; then
  echo ""
  log_error "缺少 ${MISSING} 个必要依赖，请先安装后重试。"
  echo ""
  log_info "快速安装所有依赖（Ubuntu/Debian）:"
  echo "  sudo apt update && sudo apt install -y nodejs npm nsis"
  exit 1
fi

echo ""
log_ok "环境检查通过！"

# ── 清理旧产物 ────────────────────────────────────────────
if [ "$CLEAN_BUILD" = true ]; then
  log_step "清理旧构建产物"
  rm -rf "${DESKTOP_CMD_DIR}/dist"
  rm -f "${OUTPUT_EXE}" "${OUTPUT_ZIP}" "${RELAY_EXE}"
  rm -f "${DIST_DIR}/${OUTPUT_NAME}-installer.exe"
  log_ok "清理完成"
fi

# ── 构建前端 ──────────────────────────────────────────────
log_step "Step 2/5: 构建前端"

if [ "$SKIP_FRONTEND" = true ]; then
  if [ -d "${FRONTEND_DIR}/dist" ] && [ "$(ls -A "${FRONTEND_DIR}/dist" 2>/dev/null)" ]; then
    log_warn "跳过前端构建（使用已有 web/dist）"
  else
    log_error "web/dist 不存在或为空，无法跳过前端构建！"
    exit 1
  fi
else
  log_info "安装前端依赖..."
  (cd "$FRONTEND_DIR" && npm install --prefer-offline 2>&1 | tail -3)
  log_ok "前端依赖安装完成"

  log_info "构建前端..."
  (cd "$FRONTEND_DIR" && npm run build 2>&1 | tail -5)

  if [ ! -d "${FRONTEND_DIR}/dist" ]; then
    log_error "前端构建失败: web/dist 不存在"
    exit 1
  fi
  log_ok "前端构建完成: web/dist"
fi

# ── 拷贝前端到桌面 embed 目录 ─────────────────────────────
log_step "Step 3/5: 准备桌面前端资源"

rm -rf "${DESKTOP_CMD_DIR}/dist"
mkdir -p "${DESKTOP_CMD_DIR}/dist"
cp -r "${FRONTEND_DIR}/dist/"* "${DESKTOP_CMD_DIR}/dist/"

ASSET_COUNT=$(find "${DESKTOP_CMD_DIR}/dist" -type f | wc -l)
log_ok "已拷贝 ${ASSET_COUNT} 个前端文件到 cmd/sniffy-desktop/dist/"

# ── 交叉编译 Go 二进制 ───────────────────────────────────
log_step "Step 4/5: 交叉编译 Windows 桌面二进制"

mkdir -p "$DIST_DIR"

# 构建参数
# production 禁用 Wails 的开发服务器接管和默认调试功能。
BUILD_TAGS="desktop,production"
LDFLAGS="-s -w"
LDFLAGS="${LDFLAGS} -X 'github.com/mintfog/sniffy/internal/version.Version=${VERSION}'"

# Windows GUI 应用需要 -H windowsgui 来隐藏控制台窗口
LDFLAGS="${LDFLAGS} -H windowsgui"

log_info "编译参数:"
log_info "  GOOS=windows GOARCH=${ARCH}"
log_info "  CGO_ENABLED=0 (Wails v3 Windows 纯 Go)"
log_info "  Tags: ${BUILD_TAGS}"
log_info "  LDFlags: ${LDFLAGS}"
echo ""

log_info "正在编译（这可能需要几分钟）..."

bash "${ROOT}/scripts/generate-windows-resources.sh" "$ARCH"

CGO_ENABLED=0 \
  GOOS=windows \
  GOARCH="$ARCH" \
  go build \
    -tags "$BUILD_TAGS" \
    -trimpath \
    -ldflags "$LDFLAGS" \
    -o "$OUTPUT_EXE" \
    ./cmd/sniffy-desktop

if [ ! -f "$OUTPUT_EXE" ]; then
  log_error "编译失败: ${OUTPUT_EXE} 未生成"
  exit 1
fi

FILE_SIZE=$(du -h "$OUTPUT_EXE" | cut -f1)
log_ok "编译成功: ${OUTPUT_EXE} (${FILE_SIZE})"

# MCP 中继是给 AI 客户端启动的命令行程序，不带 -H windowsgui。
CGO_ENABLED=0 GOOS=windows GOARCH="$ARCH" go build -trimpath \
  -ldflags "-s -w -X 'github.com/mintfog/sniffy/internal/version.Version=${VERSION}'" \
  -o "$RELAY_EXE" ./cmd/sniffy-mcp
log_ok "MCP 中继: ${RELAY_EXE}"

# 发布工具在本机运行，不跟随上面为交叉编译设置的 GOOS/GOARCH。
GOOS= GOARCH= go run ./cmd/sniffy-release portable --arch "$ARCH" \
  --binary "$OUTPUT_EXE" --relay "$RELAY_EXE" --name Sniffy.exe --out "$OUTPUT_ZIP"
log_ok "免安装包: ${OUTPUT_ZIP}"

# ── 生成 NSIS 安装包（可选） ──────────────────────────────
NSIS_OUT="${DIST_DIR}/${OUTPUT_NAME}-installer.exe"
if [ "$BUILD_NSIS" = true ]; then
  log_step "Step 5/5: 生成 NSIS 安装包"

  # 先删旧包:打包失败时它会让下面的摘要把上一次的产物报成本次的结果。
  rm -f "$NSIS_OUT"

  if ! bash "${ROOT}/scripts/make-nsis-installer.sh" \
    --binary "$OUTPUT_EXE" \
    --relay "$RELAY_EXE" \
    --version "$VERSION" \
    --arch "$ARCH" \
    --out "$NSIS_OUT"; then
    log_error "安装包生成失败（.exe 二进制已构建成功: ${OUTPUT_EXE}）"
    exit 1
  fi
else
  log_step "Step 5/5: 跳过（未指定 --nsis）"
  log_info "如需生成安装包，请添加 --nsis 参数"
fi

# ── 构建摘要 ──────────────────────────────────────────────
log_step "构建完成 ✓"

echo ""
log_info "构建产物:"
echo "  📦 免安装包: ${OUTPUT_ZIP} ($(du -h "$OUTPUT_ZIP" | cut -f1))"
if [ "$BUILD_NSIS" = true ]; then
  echo "  📦 安装包:  ${NSIS_OUT} ($(du -h "$NSIS_OUT" | cut -f1))"
fi

echo ""
log_info "使用方式:"
echo "  1. 将 ${OUTPUT_ZIP} 拷贝到 Windows 机器并解压，wintun.dll 须与 Sniffy.exe 留在同一目录"
echo "  2. 确保 Windows 已安装 WebView2 Runtime"
echo "     (Windows 10/11 通常自带，或从 https://developer.microsoft.com/microsoft-edge/webview2/ 下载)"
echo "  3. 双击运行 Sniffy.exe"
echo ""
log_info "提示: WebView2 Runtime 是 Wails v3 在 Windows 上的必需组件。"
log_info "      Windows 11 和较新版本的 Windows 10 已预装。"
echo ""
