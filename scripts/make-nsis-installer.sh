#!/usr/bin/env bash
# Copyright 2026 The mintfog Authors
# SPDX-License-Identifier: Apache-2.0
#
# make-nsis-installer.sh — 用已有的 Windows 桌面 exe 生成 NSIS 安装包。
#
# CI 与本地构建共用打包入口，安装包包含调用方指定的二进制，以及与它同目录加载的 wintun.dll。
#
# 用法:
#   bash scripts/make-nsis-installer.sh \
#     --binary dist/sniffy-desktop-windows-amd64.exe \
#     --relay dist/sniffy-mcp-windows-amd64.exe \
#     --version 1.2.3 \
#     --arch amd64 \
#     --out dist/sniffy-setup.exe
#
# --relay 是 MCP 中继，装到 Sniffy.exe 旁边，设置页从那里把它安装到用户目录；不给时安装包不带中继。
# --arch 决定 wintun.dll 的架构(默认 amd64);未给 --wintun 时由 sniffy-release 从官方发布包取出。
#
# 前置依赖:makensis(apt: nsis / choco: nsis);Go(取 wintun.dll);
#           Windows 上经 Git Bash 运行时用 cygpath 转换路径(随 Git for Windows 提供)。
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
# 相对路径以调用方工作目录为基准。
CALLER_PWD="$PWD"
abs() {
  case "$1" in
    /* | [A-Za-z]:/* | [A-Za-z]:\\*) printf '%s\n' "$1" ;;
    *) printf '%s\n' "$CALLER_PWD/$1" ;;
  esac
}
cd "$ROOT"

# Git Bash 文件操作使用 POSIX 路径，写入 NSIS 模板时转换为原生路径。
# MSYS 不会转换模板文件内的路径。
if command -v cygpath >/dev/null 2>&1; then
  to_posix()  { cygpath -u -- "$1"; }
  # NSIS 的 File 和 !include 按反斜杠拆分 Windows 路径，须转换完整路径。
  to_native() { cygpath -w -- "$1"; }
else
  to_posix()  { printf '%s\n' "$1"; }
  to_native() { printf '%s\n' "$1"; }
fi

BINARY=""
VERSION=""
OUT=""
ARCH="amd64"
WINTUN=""
RELAY=""

while [[ $# -gt 0 ]]; do
  case "$1" in
    --binary)  BINARY="$2";  shift 2 ;;
    --version) VERSION="$2"; shift 2 ;;
    --out)     OUT="$2";     shift 2 ;;
    --arch)    ARCH="$2";    shift 2 ;;
    --wintun)  WINTUN="$2";  shift 2 ;;
    --relay)   RELAY="$2";   shift 2 ;;
    -h|--help)
      echo "用法: $0 --binary <exe> [--relay <exe>] [--version <ver>] [--arch <amd64|arm64>] [--wintun <dll>] [--out <path>]"
      exit 0
      ;;
    *) echo "未知参数: $1" >&2; exit 1 ;;
  esac
done

# 先归一到 POSIX 再定为绝对路径:调用方可能给盘符形式(C:/b 或 C:\b),
# 而后续的 dirname/basename/test -f 只认 POSIX。
if [ -n "$BINARY" ]; then BINARY="$(abs "$(to_posix "$BINARY")")"; fi
if [ -n "$OUT" ]; then OUT="$(abs "$(to_posix "$OUT")")"; fi
if [ -n "$WINTUN" ]; then WINTUN="$(abs "$(to_posix "$WINTUN")")"; fi
if [ -n "$RELAY" ]; then RELAY="$(abs "$(to_posix "$RELAY")")"; fi

if [ -z "$BINARY" ]; then
  echo "错误: --binary 必填(指向已构建的 Windows 桌面 exe)" >&2
  exit 1
fi
if [ ! -f "$BINARY" ]; then
  echo "错误: 找不到二进制 $BINARY" >&2
  exit 1
fi
case "$ARCH" in
  amd64|arm64) ;;
  *) echo "错误: 不支持的架构 $ARCH" >&2; exit 1 ;;
esac
if [ -n "$WINTUN" ] && [ ! -f "$WINTUN" ]; then
  echo "错误: 找不到 wintun.dll $WINTUN" >&2
  exit 1
fi
if [ -n "$RELAY" ] && [ ! -f "$RELAY" ]; then
  echo "错误: 找不到 MCP 中继 $RELAY" >&2
  exit 1
fi

if [ -z "$VERSION" ]; then
  VERSION=$(grep -oP '"productVersion"\s*:\s*"\K[^"]+' wails.json 2>/dev/null || echo "0.0.0")
fi

if [ -z "$OUT" ]; then
  OUT="$(dirname "$BINARY")/sniffy-installer.exe"
fi
if [ "$BINARY" -ef "$OUT" ]; then
  echo "错误: --out 不能覆盖输入二进制" >&2
  exit 1
fi
mkdir -p "$(dirname "$OUT")"

BINARY_INSTALL="$(to_native "$BINARY")"
OUT_INSTALL="$(to_native "$OUT")"
ICON_INSTALL="$(to_native "$ROOT/build/windows/icon.ico")"
LICENSE_INSTALL="$(to_native "$ROOT/LICENSE")"
NOTICES_INSTALL="$(to_native "$ROOT/internal/notices/THIRD_PARTY_NOTICES.txt")"
CLOSE_APP_INCLUDE="$(to_native "$ROOT/build/windows/close-running-app.nsh")"

if ! command -v makensis >/dev/null 2>&1; then
  echo "错误: 未找到 makensis。安装: apt install nsis / choco install nsis" >&2
  exit 1
fi

WORK_DIR="$(mktemp -d -t sniffy-installer-XXXXXX)"
trap 'rm -rf "$WORK_DIR"' EXIT
NSIS_SCRIPT="$WORK_DIR/installer.nsi"

if [ -z "$WINTUN" ]; then
  WINTUN="$WORK_DIR/wintun.dll"
  # 发布工具在本机运行，不跟随调用方为交叉编译导出的 GOOS/GOARCH。
  GOOS= GOARCH= go run ./cmd/sniffy-release wintun --arch "$ARCH" --out "$(to_native "$WINTUN")"
fi
WINTUN_INSTALL="$(to_native "$WINTUN")"
RELAY_FILE=""
if [ -n "$RELAY" ]; then
  RELAY_FILE="File /oname=sniffy-mcp.exe \"$(to_native "$RELAY")\""
fi

cat > "$NSIS_SCRIPT" << NSIS_EOF
; Sniffy NSIS 安装脚本 - 自动生成
; 版本: ${VERSION}

Unicode true
XPStyle on
!include "MUI2.nsh"
!include "${CLOSE_APP_INCLUDE}"

Name "Sniffy"
; 应用内更新使用 /S 跳过向导页面，关闭旧版本仍需用户确认。
OutFile "${OUT_INSTALL}"
InstallDir "\$PROGRAMFILES64\\Sniffy"
InstallDirRegKey HKLM "Software\\Sniffy" "InstallDir"
RequestExecutionLevel admin

!define MUI_ABORTWARNING
!define MUI_ICON "${ICON_INSTALL}"
!define MUI_UNICON "${ICON_INSTALL}"
!define MUI_WELCOMEPAGE_TITLE "Sniffy 安装向导"
!define MUI_WELCOMEPAGE_TEXT "Sniffy 是一款跨平台抓包/代理工具，支持可脚本化插件。\$\\n\$\\n点击下一步继续安装。"

!define MUI_FINISHPAGE_RUN
!define MUI_FINISHPAGE_RUN_FUNCTION LaunchSniffy
!define MUI_FINISHPAGE_RUN_TEXT "立即运行 Sniffy"

!insertmacro MUI_PAGE_WELCOME
!insertmacro MUI_PAGE_LICENSE "${LICENSE_INSTALL}"
!insertmacro MUI_PAGE_DIRECTORY
!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_PAGE_FINISH

!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES

!insertmacro MUI_LANGUAGE "SimpChinese"
!insertmacro MUI_LANGUAGE "English"

; 通过当前用户的资源管理器启动,避免应用继承安装程序的管理员权限。
Function LaunchSniffy
  Exec '"\$WINDIR\\explorer.exe" "\$INSTDIR\\Sniffy.exe"'
FunctionEnd

Function .onInstSuccess
  IfSilent 0 +2
    Call LaunchSniffy
FunctionEnd

Section "Sniffy 主程序" SecMain
  SetOutPath "\$INSTDIR"
  Call CloseRunningApp
  ClearErrors
  File /oname=Sniffy.exe "${BINARY_INSTALL}"
  IfErrors 0 +3
    SetErrorLevel 1
    Abort "无法写入 Sniffy.exe,请检查安装目录后重试。"
  ; 开始菜单读取快捷方式的图标文件，Wails 运行时图标仅供运行中的窗口使用。
  ; wintun.dll 只从 Sniffy.exe 所在目录或 System32 加载；程序目录仅管理员可写，提权的 helper 不会加载到被替换的 DLL。
  File /oname=wintun.dll "${WINTUN_INSTALL}"
  File /oname=Sniffy.ico "${ICON_INSTALL}"
  File /oname=LICENSE "${LICENSE_INSTALL}"
  File /oname=THIRD_PARTY_NOTICES.txt "${NOTICES_INSTALL}"
  ${RELAY_FILE}

  WriteUninstaller "\$INSTDIR\\Uninstall.exe"

  WriteRegStr HKLM "Software\\Sniffy" "InstallDir" "\$INSTDIR"
  WriteRegStr HKLM "Software\\Sniffy" "Version" "${VERSION}"

  WriteRegStr HKLM "Software\\Microsoft\\Windows\\CurrentVersion\\Uninstall\\Sniffy" "DisplayName" "Sniffy"
  WriteRegStr HKLM "Software\\Microsoft\\Windows\\CurrentVersion\\Uninstall\\Sniffy" "DisplayIcon" '"\$INSTDIR\\Sniffy.ico",0'
  WriteRegStr HKLM "Software\\Microsoft\\Windows\\CurrentVersion\\Uninstall\\Sniffy" "UninstallString" '"\$INSTDIR\\Uninstall.exe"'
  WriteRegStr HKLM "Software\\Microsoft\\Windows\\CurrentVersion\\Uninstall\\Sniffy" "DisplayVersion" "${VERSION}"
  WriteRegStr HKLM "Software\\Microsoft\\Windows\\CurrentVersion\\Uninstall\\Sniffy" "Publisher" "goSniffy authors"
  WriteRegDWORD HKLM "Software\\Microsoft\\Windows\\CurrentVersion\\Uninstall\\Sniffy" "NoModify" 1
  WriteRegDWORD HKLM "Software\\Microsoft\\Windows\\CurrentVersion\\Uninstall\\Sniffy" "NoRepair" 1
SectionEnd

Section "开始菜单快捷方式" SecShortcuts
  CreateDirectory "\$SMPROGRAMS\\Sniffy"
  CreateShortCut "\$SMPROGRAMS\\Sniffy\\Sniffy.lnk" "\$INSTDIR\\Sniffy.exe" "" "\$INSTDIR\\Sniffy.ico" 0
  CreateShortCut "\$SMPROGRAMS\\Sniffy\\卸载 Sniffy.lnk" "\$INSTDIR\\Uninstall.exe" "" "\$INSTDIR\\Sniffy.ico" 0
  CreateShortCut "\$DESKTOP\\Sniffy.lnk" "\$INSTDIR\\Sniffy.exe" "" "\$INSTDIR\\Sniffy.ico" 0
SectionEnd

Section "Uninstall"
  Delete "\$INSTDIR\\Sniffy.exe"
  Delete "\$INSTDIR\\wintun.dll"
  Delete "\$INSTDIR\\sniffy-mcp.exe"
  Delete "\$INSTDIR\\Sniffy.ico"
  Delete "\$INSTDIR\\LICENSE"
  Delete "\$INSTDIR\\THIRD_PARTY_NOTICES.txt"
  Delete "\$INSTDIR\\Uninstall.exe"
  RMDir "\$INSTDIR"

  Delete "\$SMPROGRAMS\\Sniffy\\Sniffy.lnk"
  Delete "\$SMPROGRAMS\\Sniffy\\卸载 Sniffy.lnk"
  RMDir "\$SMPROGRAMS\\Sniffy"
  Delete "\$DESKTOP\\Sniffy.lnk"

  DeleteRegKey HKLM "Software\\Microsoft\\Windows\\CurrentVersion\\Uninstall\\Sniffy"
  DeleteRegKey HKLM "Software\\Sniffy"
SectionEnd
NSIS_EOF

echo ">> 生成安装包: ${OUT} (版本 ${VERSION})"
makensis -V2 -INPUTCHARSET UTF8 -NOCD "$NSIS_SCRIPT"

if [ -f "$OUT" ]; then
  echo ">> 完成: ${OUT} ($(du -h "$OUT" | cut -f1))"
else
  echo "错误: 安装包未生成" >&2
  exit 1
fi
