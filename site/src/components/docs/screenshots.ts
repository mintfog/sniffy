// 截图更新时递增目录版本，避免浏览器缓存继续返回旧图。
const BASE = "https://cdn.gosniffy.com/screenshots/v2";

// 登记原始尺寸用于预留布局空间；未登记的截图显示占位框。
export const SIZES: Record<string, [number, number]> = {
  "breakpoints-editor.png": [2880, 1620],
  "breakpoints-overview.png": [2880, 1620],
  "certs-guide-android.png": [1920, 1280],
  "certs-guide-ios.png": [1920, 1280],
  "certs-install.png": [1920, 1280],
  "certs-overview.png": [1920, 1280],
  "compose-curl-import.png": [2880, 1620],
  "compose-window.png": [2880, 1620],
  "plugins-editor.png": [2880, 1620],
  "proxy-bar.png": [2784, 72],
  "rules-editor.png": [2880, 1620],
  "settings-decrypt-scope.png": [2880, 1620],
  "settings-overview.png": [2880, 1620],
  "workbench-body-viewer.png": [1298, 1094],
  "workbench-detail-panel.png": [2880, 1620],
  "workbench-overview.png": [2880, 1620],
  "workbench-toolbox.png": [2880, 1620],
  "workbench-traffic-list.png": [2880, 1620],
  "workbench-ws-session.png": [2880, 1620],
};

// BASE/en/ 下的英文截图与 SIZES 共用尺寸，未登记时回退到中文图。
// 英文图尺寸变化时需单独登记宽高，以保证预留空间准确。
const EN_SHOTS = new Set([
  "breakpoints-editor.png",
  "breakpoints-overview.png",
  "certs-guide-android.png",
  "certs-guide-ios.png",
  "certs-install.png",
  "certs-overview.png",
  "compose-curl-import.png",
  "compose-window.png",
  "plugins-editor.png",
  "proxy-bar.png",
  "rules-editor.png",
  "settings-decrypt-scope.png",
  "settings-overview.png",
  "workbench-body-viewer.png",
  "workbench-detail-panel.png",
  "workbench-overview.png",
  "workbench-toolbox.png",
  "workbench-traffic-list.png",
  "workbench-ws-session.png",
]);

/** 截图的线上地址；英文页优先用 BASE/en/ 下的英文截图。未登记尺寸的截图返回 undefined。 */
export function screenshotUrl(src: string, zh: boolean): string | undefined {
  if (!SIZES[src]) return undefined;
  const en = !zh && EN_SHOTS.has(src);
  return `${BASE}/${en ? "en/" : ""}${src}`;
}
