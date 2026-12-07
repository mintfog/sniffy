// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

//go:build desktop

package desktop

import (
	"errors"
	"io"
	"mime"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

// mainWindowName 是主窗口的名称（run.go 创建时设置），供 FocusMain / 子窗口请求导航时定位。
const mainWindowName = "main"

// winSpec 描述一个可弹出的独立子窗口的外观。
type winSpec struct {
	title               string
	width, height       int
	minWidth, minHeight int
}

// 仅这几类「工具型」页面允许弹独立系统窗口（与前端 StandaloneWindow 对应）。
var winSpecs = map[string]winSpec{
	"settings": {title: "Sniffy 设置", width: 860, height: 720, minWidth: 560, minHeight: 480},
	"tools":    {title: "Sniffy 工具箱", width: 600, height: 720, minWidth: 460, minHeight: 420},
	"about":    {title: "关于 Sniffy", width: 440, height: 560, minWidth: 380, minHeight: 420},
	// 插件工作室：源列表 + 代码/配置/日志 主从同屏，需要更大的默认尺寸。
	"plugins": {title: "Sniffy 插件", width: 1040, height: 720, minWidth: 820, minHeight: 520},
	// 重写规则：规则列表 + 匹配/动作编辑主从。
	"rules": {title: "Sniffy 重写规则", width: 960, height: 700, minWidth: 720, minHeight: 480},
	// 请求构造器：左右分栏（请求编辑 | 响应），故比其它工具窗更宽。
	"compose": {title: "Sniffy 请求构造器", width: 1100, height: 740, minWidth: 860, minHeight: 520},
}

// OpenWindow 打开（或聚焦已存在的）承载某个页面的独立系统窗口。
// view 取 winSpecs 中的键（settings/tools/about/plugins/rules/compose）；query 为可选的附加查询串（如 "tool=base64dec"）。
func (b *Bridge) OpenWindow(view, query string) {
	spec, ok := winSpecs[view]
	if !ok {
		return
	}
	app := application.Get()
	if app == nil {
		return
	}

	name := "sniffy-" + view

	// Windows：命中被接管的热窗口（隐藏或可见）→ 取消待销毁、显示并聚焦，即时呈现。
	// 见 windowgc.go：新建 WebView2 controller 在主线程同步创建、开销大，故关闭时隐藏复用。
	if win := b.childWindows.reuse(name); win != nil {
		restoreMinimisedWindow(win)
		win.Show() // 关闭时被隐藏（而非销毁）的窗口需重新显示；可见时幂等。
		win.Focus()
		return
	}

	// 非 Windows 不隐藏复用（新建廉价、保持原生「关闭即销毁」）：窗口若仍开着，聚焦以避免重复开窗。
	if runtime.GOOS != "windows" {
		if win, exists := app.Window.GetByName(name); exists {
			restoreMinimisedWindow(win)
			win.Focus()
			return
		}
	}

	url := "/?w=" + view
	if query != "" {
		url += "&" + query
	}

	opts := application.WebviewWindowOptions{
		Name:             name,
		Title:            spec.title,
		Width:            spec.width,
		Height:           spec.height,
		MinWidth:         spec.minWidth,
		MinHeight:        spec.minHeight,
		URL:              url,
		BackgroundColour: windowBackground(),
		Windows: application.WindowsWindow{
			Theme: application.SystemDefault,
		},
	}
	ApplyPlatformChrome(&opts)
	win := app.Window.NewWithOptions(opts)
	bindMacTitleBar(win)
	applyNativeWindowTitle(win, spec.title)
	preserveMaximisedOnRestore(win)
	if view == "compose" {
		// 窗口一走就没人看这些连接和流了,而 WebView 被销毁时前端来不及(非 Windows)
		// 或根本不会(隐藏复用)发出显式关闭,故由 Go 侧兜底断开。
		// SSE 尤其不能漏:它既无读超时也无总超时,漏一条就挂到进程退出。
		//
		// 必须挂在 childWindows.track 之前:钩子按注册序执行,一旦有钩子 Cancel()
		// 后续钩子就不再运行(见 wails webview_window.go HandleWindowEvent),
		// 而 track 的钩子正是「拦截并隐藏」。
		win.RegisterHook(events.Common.WindowClosing, func(*application.WindowEvent) {
			b.app.CloseAllWebSockets()
			b.app.StopAllStreams()
		})
	}
	if runtime.GOOS == "windows" {
		// 仅 Windows 接管生命周期：关闭改为隐藏以便下次即时重开，闲置超时再销毁回收内存。
		b.childWindows.track(name, win)
	}
}

// SaveTextFile 弹出系统「保存文件」对话框，并由 Go 直接把内容写到用户选定的路径。
// 用于导出证书 / HAR / JSON / 二维码等——避免走 WebView 的浏览器下载栏，观感原生。
// 返回是否已保存（用户取消或出错返回 false）。
func (b *Bridge) SaveTextFile(defaultName, content string) bool {
	app := application.Get()
	if app == nil {
		return false
	}
	dlg := app.Dialog.SaveFile()
	dlg.SetFilename(defaultName)
	if ext := filepath.Ext(defaultName); ext != "" {
		dlg.AddFilter(strings.ToUpper(strings.TrimPrefix(ext, "."))+" 文件", "*"+ext)
	}
	if w := app.Window.Current(); w != nil {
		dlg.AttachToWindow(w)
	}
	path, err := dlg.PromptForSingleSelection()
	if err != nil || path == "" {
		return false
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		return false
	}
	return true
}

// SaveSessionBody 把某会话请求/响应体另存为本地文件:弹系统"保存文件"对话框并写盘。
// 不受预览大小上限约束——过大无法预览的图片也能完整保存。
//
// 走过透传旁路的响应体只在磁盘上(见 internal/bodycache),这类一律做流式拷贝,
// 整部视频也不会进内存;其余情形按内存字节直接写出。
// 返回值:(true,nil)=已保存 / (false,nil)=用户取消 / (false,err)=真实错误。
func (b *Bridge) SaveSessionBody(id, source string) (bool, error) {
	app := application.Get()
	if app == nil {
		return false, nil
	}
	src, ok := b.app.Service.MessageBodySource(id, source)
	if !ok {
		return false, errors.New("会话不存在、消息体为空或副本已过期")
	}
	var rawURL string
	if _, r, ok := b.app.Service.SessionRequest(id); ok {
		rawURL = r.URL
	}
	dlg := app.Dialog.SaveFile()
	name := bodyFilename(rawURL, src.Mime)
	dlg.SetFilename(name)
	if ext := filepath.Ext(name); ext != "" {
		dlg.AddFilter(strings.ToUpper(strings.TrimPrefix(ext, "."))+" 文件", "*"+ext)
	}
	if w := app.Window.Current(); w != nil {
		dlg.AttachToWindow(w)
	}
	dest, err := dlg.PromptForSingleSelection()
	if err != nil || dest == "" {
		return false, nil
	}
	if src.Path == "" {
		if err := os.WriteFile(dest, src.Data, 0o644); err != nil {
			return false, err
		}
		return true, nil
	}
	if err := copyFileTo(src.Path, dest); err != nil {
		return false, err
	}
	return true, nil
}

// copyFileTo 把 src 流式拷贝到 dst(整块读进内存对视频不可行)。
func copyFileTo(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// 常见 MIME 的扩展名映射:mime.ExtensionsByType 依赖平台注册表,同一 MIME 在
// 不同系统可能给出不同(甚至生僻)扩展名,如 Linux 上 video/mp4 的首项是 .f4v、
// text/html 的首项是 .htm。常见类型固定映射保证默认文件名稳定。
var wellKnownExts = map[string]string{
	"image/png":                ".png",
	"image/jpeg":               ".jpg",
	"image/gif":                ".gif",
	"image/webp":               ".webp",
	"image/svg+xml":            ".svg",
	"image/x-icon":             ".ico",
	"image/vnd.microsoft.icon": ".ico",
	"image/bmp":                ".bmp",
	"image/avif":               ".avif",
	"image/tiff":               ".tiff",
	"video/mp4":                ".mp4",
	"video/webm":               ".webm",
	"video/quicktime":          ".mov",
	"audio/mpeg":               ".mp3",
	"audio/mp4":                ".m4a",
	"audio/ogg":                ".ogg",
	"audio/wav":                ".wav",
	"font/woff2":               ".woff2",
	"font/woff":                ".woff",
	"font/ttf":                 ".ttf",
	"application/pdf":          ".pdf",
	"application/zip":          ".zip",
	"application/json":         ".json",

	"text/plain":                        ".txt",
	"text/html":                         ".html",
	"text/css":                          ".css",
	"text/javascript":                   ".js",
	"application/javascript":            ".js",
	"text/xml":                          ".xml",
	"application/xml":                   ".xml",
	"text/csv":                          ".csv",
	"application/x-www-form-urlencoded": ".txt",
}

// bodyFilename 从会话 URL 的最后一段路径推导保存对话框的默认文件名;
// 段为空或无扩展名时按 MIME 补全,兜底 .bin。
func bodyFilename(rawURL, mimeType string) string {
	name := ""
	if u, err := url.Parse(rawURL); err == nil {
		// ".." 需一并排除:filepath.Ext("..") 非空,不挡会跳过 MIME 补扩展名,默认名成字面 ".."。
		if base := path.Base(u.Path); base != "." && base != ".." && base != "/" {
			name = base
		}
	}
	// URL 段是百分号解码后的任意文本,清洗掉各平台文件名非法字符。
	name = strings.Map(func(r rune) rune {
		if r < 0x20 || strings.ContainsRune(`\/:*?"<>|`, r) {
			return '_'
		}
		return r
	}, name)
	if name == "" {
		name = "body"
	}
	if filepath.Ext(name) == "" {
		name += extForMIME(mimeType)
	}
	return name
}

// extForMIME 给出 MIME 对应的扩展名,兜底 .bin。嗅探得到的 MIME 带 charset 参数,先剥掉再查表。
func extForMIME(mimeType string) string {
	if mt, _, err := mime.ParseMediaType(mimeType); err == nil {
		mimeType = mt
	}
	if ext := wellKnownExts[mimeType]; ext != "" {
		return ext
	}
	// RFC 6839 的结构化语法后缀,如 application/problem+json。
	switch {
	case strings.HasSuffix(mimeType, "+json"):
		return ".json"
	case strings.HasSuffix(mimeType, "+xml"):
		return ".xml"
	}
	if exts, _ := mime.ExtensionsByType(mimeType); len(exts) > 0 {
		return exts[0]
	}
	return ".bin"
}

// FocusMain 把主窗口带到前台（供子窗口请求主窗口导航时配合使用）。
func (b *Bridge) FocusMain() {
	app := application.Get()
	if app == nil {
		return
	}
	if win, ok := app.Window.GetByName(mainWindowName); ok {
		restoreMinimisedWindow(win)
		win.Focus()
	}
}

// ExportCACertAs 以选定格式导出根证书:弹系统"保存文件"对话框并直接写盘。
// format ∈ {pem, crt, der, p12, bundle};password 仅对 p12 生效。
// 返回值:(true,nil)=已保存 / (false,nil)=用户取消 / (false,err)=真实错误。
// 先对话框再 encode:PKCS12 走 PBKDF2 不便宜,取消时不白算。
func (b *Bridge) ExportCACertAs(format, password string) (bool, error) {
	app := application.Get()
	if app == nil {
		return false, nil
	}
	dlg := app.Dialog.SaveFile()
	defaultName, filterLabel, ext := caExportDialogHints(format)
	dlg.SetFilename(defaultName)
	if ext != "" {
		dlg.AddFilter(filterLabel, "*"+ext)
	}
	if w := app.Window.Current(); w != nil {
		dlg.AttachToWindow(w)
	}
	path, err := dlg.PromptForSingleSelection()
	if err != nil || path == "" {
		return false, nil
	}

	data, _, err := b.app.ExportCAAs(format, password)
	if err != nil {
		return false, err
	}
	if len(data) == 0 {
		return false, errors.New("导出内容为空")
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return false, err
	}
	return true, nil
}

// PickImportCAFile 弹系统"打开文件"对话框选择要导入的根证书文件,返回绝对路径;
// 用户取消或出错返回空串。同时接受 .p12/.pfx 与 .pem/.crt(联合格式)。
func (b *Bridge) PickImportCAFile() string {
	app := application.Get()
	if app == nil {
		return ""
	}
	dlg := app.Dialog.OpenFile()
	dlg.SetTitle("选择根证书文件")
	dlg.AddFilter("PKCS#12 (.p12 / .pfx)", "*.p12;*.pfx")
	dlg.AddFilter("PEM Bundle (.pem / .crt)", "*.pem;*.crt")
	dlg.AddFilter("所有文件", "*.*")
	if w := app.Window.Current(); w != nil {
		dlg.AttachToWindow(w)
	}
	path, err := dlg.PromptForSingleSelection()
	if err != nil {
		return ""
	}
	return path
}

// ImportCAFromFile 用给定文件路径 + 口令导入根 CA,返回新根的 PEM;
// 失败时返回错误(前端 Call.ByName 会得到 rejected Promise,可直接 .catch)。
func (b *Bridge) ImportCAFromFile(path, password string) (string, error) {
	return b.app.ImportCAFromFile(path, password)
}

// caExportDialogHints 按格式返回文件对话框的默认名/过滤器名/扩展名。
func caExportDialogHints(format string) (defaultName, filterLabel, ext string) {
	switch strings.ToLower(format) {
	case "der":
		return "sniffy-ca.der", "DER 证书", ".der"
	case "p12", "pfx":
		return "sniffy-ca.p12", "PKCS#12 (.p12)", ".p12"
	case "bundle":
		return "sniffy-ca-bundle.pem", "PEM Bundle", ".pem"
	case "pem":
		return "sniffy-ca.pem", "PEM 证书", ".pem"
	default:
		return "sniffy-ca.crt", "CRT 证书", ".crt"
	}
}
