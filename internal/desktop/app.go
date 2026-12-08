// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

//go:build desktop

package desktop

import (
	"context"
	"errors"
	"sync"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/mintfog/sniffy/internal/app"
	"github.com/mintfog/sniffy/internal/capturescope"
	"github.com/mintfog/sniffy/internal/core"
	"github.com/mintfog/sniffy/internal/flow"
	"github.com/mintfog/sniffy/internal/mcp"
	"github.com/mintfog/sniffy/internal/netinfo"
	"github.com/mintfog/sniffy/internal/pipeline"
	"github.com/mintfog/sniffy/internal/service"
	"github.com/mintfog/sniffy/internal/sysproxy"
	"github.com/mintfog/sniffy/internal/version"
)

// sysProxyHost 是系统代理指向的本机地址:引擎绑定 0.0.0.0,但系统代理走回环。
const sysProxyHost = "127.0.0.1"

// errPluginsUnavailable 在插件管理器未装配时返回给前端。
var errPluginsUnavailable = errors.New("插件子系统不可用")

// Bridge 是桌面(Wails v3)transport:把 service 的领域方法绑定给前端,并用 Wails 事件做实时推送。
// 它与 internal/api(headless)平行,共享同一个 service。
//
// 作为 Wails v3 Service 注册(application.NewService),实现可选的
// ServiceStartup/ServiceShutdown 生命周期钩子。前端通过 Call.ByName 调用以下导出方法,
// 完整方法名为 "github.com/mintfog/sniffy/internal/desktop.Bridge.<方法名>"。
type Bridge struct {
	app    *app.App
	cancel func()

	// sysProxyMu 守护 sysProxyOn:记录我们是否已接管系统代理,供退出时清理判断。
	sysProxyMu sync.Mutex
	sysProxyOn bool

	// childWindows 管理工具型子窗口的「关闭即隐藏、空闲即销毁」生命周期(见 windowgc.go)。
	childWindows *childWindowManager

	replacer appReplacer

	// mcp 与 relay 由 startMCP 在 Run 里装配。
	mcp   *mcp.Host
	relay *mcpRelay
}

// New 创建桥接对象,并把「应用系统代理」回调注入 service。
func New(a *app.App) *Bridge {
	b := &Bridge{app: a, childWindows: newChildWindowManager()}
	a.Service.SetSystemProxyApplier(b.applySystemProxy)
	a.Service.SetStaleSystemProxyCleaner(b.clearStaleSystemProxy)
	return b
}

// applySystemProxy 按开关把系统代理指向引擎实际监听端口(127.0.0.1:port)或释放。当前抓取范围方案
// 带主机白名单时指向该端口上的 PAC,白名单外的主机直连、不经 sniffy。
// 启用时先乐观置位,确保即便部分网络服务设置失败,退出时也会尝试清理。
func (b *Bridge) applySystemProxy(enabled bool) error {
	var err error
	if enabled {
		b.setSysProxyOn(true)
		port := b.app.Engine.Config().GetPort()
		if hosts := b.app.Service.ActiveCaptureProfile().Hosts; len(hosts) > 0 {
			err = sysproxy.SetPAC(sysproxy.PACURL(sysProxyHost, port, capturescope.PACVersion(hosts)))
		} else {
			err = sysproxy.Set(sysProxyHost, port)
		}
	} else {
		// 仅在确实清除成功后才置位:Clear 失败时保持 sysProxyOn=true,让退出钩子兜底重试,
		// 避免系统代理残留指向已失效端口。
		if err = sysproxy.Clear(); err == nil {
			b.setSysProxyOn(false)
		}
	}
	if err != nil {
		b.app.Logger.Warn("应用系统代理(enabled=%v)失败: %v", enabled, err)
	}
	return err
}

func (b *Bridge) setSysProxyOn(v bool) {
	b.sysProxyMu.Lock()
	b.sysProxyOn = v
	b.sysProxyMu.Unlock()
}

// ServiceName 用于日志/调试。
func (b *Bridge) ServiceName() string { return "sniffy.Bridge" }

// ServiceStartup 由 Wails v3 在启动时调用:订阅引擎事件总线并转发为 Wails 事件,
// 并按「启动时自动启用」配置决定是否接管系统代理。
func (b *Bridge) ServiceStartup(_ context.Context, _ application.ServiceOptions) error {
	ch, cancel := b.app.Service.Bus().Subscribe()
	b.cancel = cancel
	go b.forwardEvents(ch)

	// 版本检查要等订阅建立之后再起:它的结果经同一条事件通道推给界面。
	b.app.StartUpdateCheck()
	// 退出时已清除系统代理,故启动后是否生效完全由「自动启用」决定;对齐结果写回配置供前端回读。
	b.app.Service.AlignSystemProxy()
	return nil
}

// clearStaleSystemProxy 清掉上次异常退出残留的、指向本程序端口的系统代理。
func (b *Bridge) clearStaleSystemProxy() {
	if !sysproxy.PointsTo(sysProxyHost, b.app.Engine.Config().GetPort()) {
		return
	}
	if err := sysproxy.Clear(); err != nil {
		b.app.Logger.Warn("清理残留系统代理失败: %v", err)
	}
}

// ServiceShutdown 由 Wails v3 在退出时调用:停止转发、释放系统代理并关闭引擎。
func (b *Bridge) ServiceShutdown() error {
	if b.cancel != nil {
		b.cancel()
	}
	if b.mcp != nil {
		b.mcp.SetEnabled(false)
	}
	listening := b.app.Service.CloseProxy()
	b.releaseSystemProxy(listening)
	return b.app.Stop()
}

// releaseSystemProxy 退出前释放系统代理:已接管则清除;未接管但监听在运行时,只要系统代理
// 指向本程序端口也清除(标志漂移或此前清除失败),避免退出后用户无法上网。监听未运行时
// 指向该端口的设置属于占用端口的其他程序,不能动。
func (b *Bridge) releaseSystemProxy(listening bool) {
	b.sysProxyMu.Lock()
	on := b.sysProxyOn
	b.sysProxyMu.Unlock()
	if !on && !(listening && sysproxy.PointsTo(sysProxyHost, b.app.Engine.Config().GetPort())) {
		return
	}
	if err := sysproxy.Clear(); err != nil {
		b.app.Logger.Warn("退出时清除系统代理失败: %v", err)
		return
	}
	b.setSysProxyOn(false)
}

// forwardEvents 把引擎事件总线的事件转发为 Wails 事件(事件名 = 事件类型字符串,如 flow_started)。
func (b *Bridge) forwardEvents(ch <-chan core.Event) {
	wapp := application.Get()
	for e := range ch {
		if wapp == nil {
			wapp = application.Get()
		}
		if wapp != nil {
			wapp.Event.Emit(string(e.Type), e.Payload)
		}
	}
}

// ---- 绑定给前端的方法(返回值由 Wails 序列化为 JSON) ----

// SessionPage 是分页会话返回。
type SessionPage struct {
	Data  []service.HTTPSessionDTO `json:"data"`
	Total int                      `json:"total"`
	// Floor 是取完本页之后存储的序号下限（见 service.SessionFloors）。在取页之后读：
	// 取页期间被淘汰的会话序号都低于它，界面据此滤掉。
	Floor uint64 `json:"floor"`
}

func (b *Bridge) GetSessions(page, pageSize int) SessionPage {
	list, total := b.app.Service.Sessions(page, pageSize)
	return SessionPage{Data: list, Total: total, Floor: b.app.Service.SessionFloors().HTTP}
}

// GetSessionCounts 返回各类会话的条数与容量;启动回填按容量取全量。
func (b *Bridge) GetSessionCounts() service.SessionCounts { return b.app.Service.SessionCounts() }

func (b *Bridge) GetSession(id string) *service.HTTPSessionDTO {
	s, ok := b.app.Service.Session(id)
	if !ok {
		return nil
	}
	return &s
}

// GetSessionBody 按需拉取某会话请求/响应体的原始字节(base64)与 MIME,供前端预览图片等
// 二进制内容。source 取 "request" | "response"。会话不存在或无对应消息时返回 nil。
func (b *Bridge) GetSessionBody(id, source string) *service.BodyDTO {
	dto, ok := b.app.Service.MessageBody(id, source)
	if !ok {
		return nil
	}
	return dto
}

// GetSessionBodyInfo 只回消息体的 MIME 与大小,不搬运字节 —— 音视频预览据此渲染信息条,
// 内容由前端经 /body/{id} 流式取。体为空或落盘副本已被淘汰时返回 nil(预览不可用)。
func (b *Bridge) GetSessionBodyInfo(id, source string) *service.BodyInfoDTO {
	info, ok := b.app.Service.MessageBodyInfo(id, source)
	if !ok {
		return nil
	}
	return &info
}

// SearchSessionBodies 返回 q.IDs 中正文命中条件的 HTTP 会话，供流量表按请求体 / 响应体筛选。
func (b *Bridge) SearchSessionBodies(q service.BodySearch) ([]string, error) {
	return b.app.Service.SearchSessionBodies(q)
}

func (b *Bridge) DeleteSession(id string) { b.app.Service.DeleteSession(id) }
func (b *Bridge) ClearSessions()          { b.app.Service.ClearSessions() }

// WSSessionPage 是分页 WebSocket 会话返回。
type WSSessionPage struct {
	Data  []service.WSSessionDTOType `json:"data"`
	Total int                        `json:"total"`
	Floor uint64                     `json:"floor"` // 同 SessionPage.Floor
}

// GetWSSessions 回填已捕获的 WebSocket 会话(实时帧仍经 ws_message 事件推送)。
func (b *Bridge) GetWSSessions(page, pageSize int) WSSessionPage {
	list, total := b.app.Service.WSSessions(page, pageSize)
	return WSSessionPage{Data: list, Total: total, Floor: b.app.Service.SessionFloors().WebSocket}
}

// GetWSSession 返回单个 WebSocket 会话(含全部消息)。
func (b *Bridge) GetWSSession(id string) *service.WSSessionDTOType {
	s, ok := b.app.Service.WSSession(id)
	if !ok {
		return nil
	}
	return &s
}

// StreamSessionPage 是分页流式会话返回。
type StreamSessionPage struct {
	Data  []service.StreamSessionDTOType `json:"data"`
	Total int                            `json:"total"`
	Floor uint64                         `json:"floor"` // 同 SessionPage.Floor
}

// GetStreamSessions 回填已捕获的流式会话(SSE / gRPC / 分块流;实时消息经 stream_message 事件推送)。
func (b *Bridge) GetStreamSessions(page, pageSize int) StreamSessionPage {
	list, total := b.app.Service.StreamSessions(page, pageSize)
	return StreamSessionPage{Data: list, Total: total, Floor: b.app.Service.SessionFloors().Stream}
}

// GetStreamSession 返回单个流式会话(含全部消息)。
func (b *Bridge) GetStreamSession(id string) *service.StreamSessionDTOType {
	s, ok := b.app.Service.StreamSession(id)
	if !ok {
		return nil
	}
	return &s
}

func (b *Bridge) GetStatistics() service.StatisticsDTO { return b.app.Service.Statistics() }

func (b *Bridge) GetConfig() service.ConfigView { return service.PublicConfig(b.app.Service.Config()) }
func (b *Bridge) UpdateConfig(patch map[string]any) service.ConfigView {
	return service.PublicConfig(b.app.Service.UpdateConfig(patch))
}

// ListenInfo 是代理实际监听的绑定地址与端口(只读)。
type ListenInfo struct {
	Host string `json:"host"`
	Port int    `json:"port"`
}

// GetListenInfo 返回引擎实际监听的地址/端口。这是权威值(默认 < config.json <
// headless 命令行参数都已在启动期解析完成),供前端只读展示,不可经 UpdateConfig 修改。
func (b *Bridge) GetListenInfo() ListenInfo {
	c := b.app.Engine.Config()
	return ListenInfo{Host: c.GetAddress(), Port: c.GetPort()}
}

// GetProxyStatus 返回代理监听状态,前端据此决定进入工作台还是显示启动失败的恢复页。
func (b *Bridge) GetProxyStatus() service.ProxyStatus { return b.app.Service.ProxyStatus() }

// RetryProxy 在恢复页以指定端口重新启动监听,错误语义见 Service.RetryProxy。
func (b *Bridge) RetryProxy(port int) (service.ProxyStatus, error) {
	return b.app.Service.RetryProxy(port)
}

// GetVersion 返回与管理 API 同源的应用版本。
func (b *Bridge) GetVersion() string { return version.Get() }

// GetLANIPs 枚举本机所有可用内网 IPv4 候选(推荐项在前),供前端在代理监听地址里展示;
// 多网卡(同时连 WiFi 与有线、或叠加 VPN/虚拟网卡)时据此提示并让用户自选要暴露给同网段设备的地址。
func (b *Bridge) GetLANIPs() []netinfo.LANAddr { return netinfo.LANIPs() }

func (b *Bridge) StartRecording()   { b.app.Service.StartRecording() }
func (b *Bridge) StopRecording()    { b.app.Service.StopRecording() }
func (b *Bridge) IsRecording() bool { return b.app.Service.IsRecording() }
func (b *Bridge) GetCertificatePEM() string {
	return string(b.app.Service.CertificatePEM())
}

func (b *Bridge) GetRules() []*service.InterceptRule { return b.app.Service.Rules() }
func (b *Bridge) PreviewRuleRegex(input service.RuleRegexPreviewInput) service.RuleRegexPreviewResult {
	return service.PreviewRuleRegex(input)
}
func (b *Bridge) CreateRule(r *service.InterceptRule) *service.InterceptRule {
	return b.app.Service.CreateRule(r)
}
func (b *Bridge) UpdateRule(id string, r *service.InterceptRule) *service.InterceptRule {
	updated, ok := b.app.Service.UpdateRule(id, r)
	if !ok {
		return nil
	}
	return updated
}
func (b *Bridge) ToggleRule(id string, enabled bool) bool {
	_, ok := b.app.Service.ToggleRule(id, enabled)
	return ok
}
func (b *Bridge) DeleteRule(id string) { b.app.Service.DeleteRule(id) }

// CreateRuleFromFlow 以已捕获会话为蓝本新建规则；失败时的错误文本是稳定代码，前端据此本地化。
func (b *Bridge) CreateRuleFromFlow(id, kind, name string) (*service.InterceptRule, error) {
	return b.app.Service.CreateRuleFromFlow(id, kind, name)
}

// ---- 重发 / 证书重新生成 ----

// ResendFlow 以一条已捕获 flow 为蓝本重新发起请求(作为新 flow 记录)。返回是否找到原始 flow。
func (b *Bridge) ResendFlow(id string) bool { return b.app.ResendFlow(id) }

// SendRequest 按前端给定的方法/URL/有序头/体发起一次请求(构造器与「编辑后重发」共用),
// 返回新 flow 的 ID,前端据此在同一个窗口里跟踪这次往返的响应。
func (b *Bridge) SendRequest(spec flow.RequestSpec) (string, error) { return b.app.SendRequest(spec) }

// ComposeSeed 取一条已捕获请求的保真快照(有序头 + identity 体),供构造器预填。
// 会话不存在时返回 nil,前端据此退回空白草稿。
func (b *Bridge) ComposeSeed(id string) *service.ComposeSeedDTO {
	seed, ok := b.app.Service.ComposeSeed(id)
	if !ok {
		return nil
	}
	return seed
}

// ---- 构造器:出站流与 WebSocket ----

// StopStream 主动结束一条构造器发起的 SSE 流,返回是否命中进行中的流。
func (b *Bridge) StopStream(id string) bool { return b.app.StopStream(id) }

// OpenWebSocket 按 spec 建立一条出站 WebSocket 并记为一条 WSSession,返回会话 ID。
// 该 ID 与 ws_message 事件里 WSSession.id 相同,前端据此在本窗口认领自己的会话。
func (b *Bridge) OpenWebSocket(spec flow.RequestSpec) (string, error) {
	return b.app.OpenWebSocket(spec)
}

// SendWSMessage 往一条活动出站连接写一帧。msgType 取 text|binary|ping;
// binary 与 ping 的 data 是 base64 —— JSON 边界搬不动裸字节。
func (b *Bridge) SendWSMessage(flowID, msgType, data string) error {
	return b.app.SendWSMessage(flowID, msgType, data)
}

// CloseWebSocket 主动关闭一条活动出站连接(发正常关闭帧)。
func (b *Bridge) CloseWebSocket(flowID string) error { return b.app.CloseWebSocket(flowID) }

// RegenerateCA 重新生成根 CA 并返回新证书 PEM(失败返回空串)。
func (b *Bridge) RegenerateCA() string {
	pem, err := b.app.RegenerateCA()
	if err != nil {
		return ""
	}
	return pem
}

// InstallCAToSystem 把当前根 CA 写入本机信任库(macOS 用户级登录钥匙串,支持 Touch ID),
// 授权对话框由平台层弹出。
func (b *Bridge) InstallCAToSystem() error { return b.app.InstallCAToSystem() }

// IsCATrusted 检测当前根 CA 是否受本机系统信任，供启动检查使用。
func (b *Bridge) IsCATrusted() (bool, error) { return b.app.Service.IsCATrusted() }

// ---- 导入的服务端证书(应对固定证书场景) ----

// GetServerCerts 返回已按主机导入的服务端证书摘要(不含私钥)。
func (b *Bridge) GetServerCerts() []service.ServerCertDTO { return b.app.Service.ServerCerts() }

// ImportServerCert 校验并保存一条服务端证书 + 私钥(匹配域名从证书自身提取),随后热下发到引擎;失败 reject。
func (b *Bridge) ImportServerCert(certPEM, keyPEM string) (*service.ServerCertDTO, error) {
	dto, err := b.app.Service.ImportServerCert(certPEM, keyPEM)
	if err != nil {
		return nil, err
	}
	return &dto, nil
}

// DeleteServerCert 按证书指纹删除导入证书。
func (b *Bridge) DeleteServerCert(id string) { b.app.Service.DeleteServerCert(id) }

// ---- 插件 ----

func (b *Bridge) GetPlugins() []map[string]any {
	if b.app.Plugins == nil {
		return nil
	}
	return b.app.Plugins.ListPlugins()
}
func (b *Bridge) EnablePlugin(id string, enabled bool) error {
	if b.app.Plugins == nil {
		return errPluginsUnavailable
	}
	return b.app.Plugins.EnablePlugin(id, enabled)
}
func (b *Bridge) GetPluginSource(id string) (string, error) {
	if b.app.Plugins == nil {
		return "", errPluginsUnavailable
	}
	return b.app.Plugins.GetPluginSource(id)
}
func (b *Bridge) SavePluginSource(id, source string) error {
	if b.app.Plugins == nil {
		return errPluginsUnavailable
	}
	return b.app.Plugins.SavePluginSource(id, source)
}

// CreatePlugin 在用户插件目录下新建一个插件并加载,返回新建的 manifest。
func (b *Bridge) CreatePlugin(meta map[string]any, source string) (map[string]any, error) {
	if b.app.Plugins == nil {
		return nil, errPluginsUnavailable
	}
	return b.app.Plugins.CreatePlugin(meta, source)
}

// DeletePlugin 删除一个插件(实例 + 磁盘目录)。
func (b *Bridge) DeletePlugin(id string) error {
	if b.app.Plugins == nil {
		return errPluginsUnavailable
	}
	return b.app.Plugins.DeletePlugin(id)
}

// UpdatePluginManifest 更新插件 manifest 的可编辑字段并热重载。
func (b *Bridge) UpdatePluginManifest(id string, patch map[string]any) error {
	if b.app.Plugins == nil {
		return errPluginsUnavailable
	}
	return b.app.Plugins.UpdateManifest(id, patch)
}

// ClearPluginLogs 清空指定插件的日志缓冲。
func (b *Bridge) ClearPluginLogs(id string) error {
	if b.app.Plugins == nil {
		return errPluginsUnavailable
	}
	return b.app.Plugins.ClearPluginLogs(id)
}

// ---- 断点 ----

func (b *Bridge) GetBreakpoints() []*pipeline.BreakpointFlow {
	return b.app.Pipeline.Breakpoints().List()
}

// ResumeBreakpoint 放行一条暂停的 flow,edit 为 nil 表示原样放行。
//
// 两种失败刻意用不同的通道回给前端,因为界面上的处置完全不同:
//   - 返回 false:该 flow 已不在暂停中(已超时 / 已被另一个窗口处置),这一行该消失;
//   - 返回 error:编辑内容没通过校验,flow 仍被按在断点上,编辑器要留着让用户改回来。
//
// 若都走 error,前端只能去比对错误文案才分得清,而那是一句会随语言变的中文。
func (b *Bridge) ResumeBreakpoint(id string, edit *pipeline.BreakpointEdit) (bool, error) {
	return resolveBreakpoint(b.app.Pipeline.Breakpoints().Resume(id, edit))
}
func (b *Bridge) AbortBreakpoint(id string) (bool, error) {
	return resolveBreakpoint(b.app.Pipeline.Breakpoints().Abort(id))
}

func resolveBreakpoint(err error) (bool, error) {
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, pipeline.ErrBreakpointNotFound):
		return false, nil
	default:
		return false, err
	}
}

// ResumeAllBreakpoints / AbortAllBreakpoints 批量处置全部暂停项,返回处置的条数。
func (b *Bridge) ResumeAllBreakpoints() int {
	return b.app.Pipeline.Breakpoints().ResumeAll()
}
func (b *Bridge) AbortAllBreakpoints() int {
	return b.app.Pipeline.Breakpoints().AbortAll()
}

// ExtendBreakpoint 把一条暂停的超时往后推一个周期,返回该 flow 是否仍在暂停中。
// 新的截止时刻随 breakpoint_hit 事件下发,前端不必再从返回值里读一遍。
func (b *Bridge) ExtendBreakpoint(id string) bool {
	_, ok := b.app.Pipeline.Breakpoints().Extend(id)
	return ok
}
func (b *Bridge) SetGlobalBreak(onRequest, onResponse bool) {
	b.app.Pipeline.Breakpoints().SetGlobalBreak(onRequest, onResponse)
}

// GlobalBreakState 是全局断点开关的当前状态。
type GlobalBreakState struct {
	OnRequest  bool `json:"onRequest"`
	OnResponse bool `json:"onResponse"`
}

func (b *Bridge) GetGlobalBreak() GlobalBreakState {
	onReq, onResp := b.app.Pipeline.Breakpoints().GlobalBreak()
	return GlobalBreakState{OnRequest: onReq, OnResponse: onResp}
}

// ---- URL 断点规则 ----

func (b *Bridge) GetBreakRules() []*pipeline.BreakRule {
	return b.app.Pipeline.Breakpoints().ListRules()
}

// AddBreakRule 新增启用的 URL 断点规则；match 为空是默认匹配，其余见 pipeline.BreakMatchPath / BreakMatchHost。
func (b *Bridge) AddBreakRule(url, match string, onRequest, onResponse bool) (*pipeline.BreakRule, error) {
	return b.app.Pipeline.Breakpoints().AddRuleWithMatch(url, match, onRequest, onResponse, true)
}
func (b *Bridge) UpdateBreakRule(id, url string, onRequest, onResponse, enabled bool) bool {
	return b.app.Pipeline.Breakpoints().UpdateRule(id, url, onRequest, onResponse, enabled)
}
func (b *Bridge) ToggleBreakRule(id string, enabled bool) bool {
	_, ok := b.app.Pipeline.Breakpoints().ToggleRule(id, enabled)
	return ok
}
func (b *Bridge) DeleteBreakRule(id string) { b.app.Pipeline.Breakpoints().DeleteRule(id) }
