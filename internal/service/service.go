// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package service

import (
	"crypto/tls"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mintfog/sniffy/ca"
	"github.com/mintfog/sniffy/internal/bodycache"
	"github.com/mintfog/sniffy/internal/core"
	"github.com/mintfog/sniffy/internal/flow"
	"github.com/mintfog/sniffy/internal/procinfo"
)

// Service 是整个应用的唯一真相源。两种 transport(headless / 桌面)都只调用它。
type Service struct {
	sessions    *sessionStore
	ws          *wsStore
	stream      *streamStore
	stats       *statsCollector
	rules       *ruleStore
	breakRules  *breakRuleStore
	cfg         *configStore
	cert        *certStore
	serverCerts *serverCertStore
	updates     *updateStore
	// agentTexts 缓存 Agent 读取时转码、脱敏后的整段正文。
	agentTexts *agentTextCache
	bus        *core.EventBus
	// flowUpdateMu 串行化完整快照与异步进程通知，避免完成事件之后又发布 pending 快照。
	flowUpdateMu sync.Mutex
	recording    atomic.Bool
	startTime    time.Time
	// applyMu 把「合并写入配置」与「下发到运行时」串成一个整体。configStore 自己的锁
	// 只保证写入原子:并发更新各自在锁外用自己的快照下发时,生效顺序可能与写入顺序相反,
	// 运行时就此停在旧值上,与持久化配置相矛盾。
	applyMu sync.Mutex
	proxy   proxyStartup
	tun     tunStore
	// applyUpstream 由装配层注入,把上游代理地址下发给引擎(空串=直连)。为 nil 时静默跳过。
	applyUpstream func(addr string) error
	// applyProxyAuth 由装配层注入,把 Sniffy 本地代理的客户端认证下发到监听处理器。
	applyProxyAuth func(enabled bool, username, password string) error
	// applyDecryptScope 由装配层注入,把 HTTPS 解密范围下发给引擎。为 nil 时静默跳过。
	applyDecryptScope     func(enabled bool, mode string, allow, deny []string) error
	applyTLSInsecureHosts func([]string) error
	// applyCaptureScope 由装配层注入,把当前的抓取范围方案下发给引擎。
	applyCaptureScope func(CaptureProfile)
	// mcp 让设置页改的 MCP 开关与档位即时生效，回调由装配层注入。
	mcp mcpRuntime
	// apps 由装配层注入,列出可加入应用名单的程序与图标。为 nil 时列不出联网的程序。
	apps *procinfo.Resolver
	// applyServerCertsFn 由装配层注入,把导入的服务端证书下发给引擎。为 nil 时静默跳过。
	applyServerCertsFn func([]*tls.Certificate) error
	// applySystemProxy 由桌面装配层注入,把系统代理指向监听端口(true)或释放(false)。
	// 仅桌面端注入;headless 与浏览器预览下为 nil,静默跳过。
	applySystemProxy func(enabled bool) error
	// clearStaleSystemProxy 清除指向本程序监听端口、但并非本次运行接管的系统代理设置。
	clearStaleSystemProxy func()
	// systemProxyResidual 标记接管失败且撤销也失败，系统设置可能仍部分指向本程序。
	systemProxyResidual bool
	// applyThrottle 由装配层注入,把全局网络限速开关与速率下发给代理连接层。
	applyThrottle func(enabled bool, kibPerSecond int64) error
	// applyPassthrough 由装配层注入,把大体积响应透传旁路的开关与阈值下发给 HTTP 处理器。
	applyPassthrough func(enabled bool, thresholdBytes int64) error
	// bodyCache 接收导入档案中的大体积响应体；为 nil 时这些正文留在内存。
	bodyCache *bodycache.Cache
	// biz 为 nil 表示未配置业务状态码规则,此时完成路径上只多一次原子读。
	biz atomic.Pointer[bizMatcher]
}

// SetBodyCache 把会话淘汰接到响应体落盘副本的回收上(装配层调用):会话离开存储后
// 再没人能取到它的副本。
func (s *Service) SetBodyCache(c *bodycache.Cache) {
	s.bodyCache = c
	s.sessions.setOnEvict(func(f *flow.Flow) {
		if f.Response == nil {
			return
		}
		if path, _ := f.Response.BodyFile(); path != "" {
			c.Remove(path)
		}
	})
}

// New 构造 Service。configDir 保存配置与规则，certDir 保存含私钥的证书数据；为空则仅内存。
func New(c ca.CA, bus *core.EventBus, configDir, certDir string) *Service {
	var rulesPath, configPath, breakRulePath, serverCertPath, replaceMarker string
	if configDir != "" {
		replaceMarker = filepath.Join(configDir, appReplaceMarkerName)
		rulesPath = filepath.Join(configDir, "rules.json")
		configPath = filepath.Join(configDir, configFileName)
		breakRulePath = filepath.Join(configDir, breakRuleFileName)
	}
	if certDir != "" {
		serverCertPath = filepath.Join(certDir, serverCertFileName)
	}
	cfgStore := newConfigStore(configPath, defaultAppConfig())
	cfg := cfgStore.get()
	svc := &Service{
		sessions:    newSessionStore(cfg.MaxFlows),
		ws:          newWSStore(0),
		stream:      newStreamStore(0),
		stats:       newStatsCollector(),
		rules:       newRuleStore(rulesPath),
		breakRules:  newBreakRuleStore(breakRulePath),
		cfg:         cfgStore,
		cert:        newCertStore(c),
		serverCerts: newServerCertStore(serverCertPath),
		updates:     newUpdateStore(replaceMarker),
		agentTexts:  newAgentTextCache(agentTextCacheMinBytes, agentTextCacheBytes),
		bus:         bus,
		startTime:   time.Now(),
	}
	svc.rules.setOnChange(func() { svc.emit(core.EventRulesChanged, nil) })
	svc.recording.Store(cfg.Recording)
	svc.biz.Store(newBizMatcher(cfg.BizStatusRules))
	svc.tun = tunStore{
		status:    TunStatus{State: TunStateOff},
		changed:   make(chan struct{}),
		isTrusted: svc.IsCATrusted,
		trustPoll: tunTrustPollInterval,
	}
	return svc
}

// Bus 返回事件总线。
func (s *Service) Bus() *core.EventBus { return s.bus }

func (s *Service) emit(t core.EventType, payload any) {
	if s.bus != nil {
		s.bus.Emit(t, payload)
	}
}

// HTTPSessionEvent 是 HTTP 会话推送的载荷：会话摘要加上推送时会话存储的序号下限（见 sequence）。
// 界面丢掉序号低于下限的会话，与存储的容量淘汰保持一致。
type HTTPSessionEvent struct {
	HTTPSessionDTO
	Floor uint64 `json:"floor"`
}

func (s *Service) emitHTTP(t core.EventType, dto HTTPSessionDTO, floor uint64) {
	s.emit(t, HTTPSessionEvent{HTTPSessionDTO: dto, Floor: floor})
}

func (s *Service) emitWS(ws *flow.WSSession, added *flow.WSMessage, seq, floor uint64) {
	d := WSDelta(ws, added)
	d.Session.Seq, d.Floor = seq, floor
	s.emit(core.EventWSMessage, d)
}

func (s *Service) emitStream(ss *flow.StreamSession, added *flow.StreamMessage, seq, floor uint64) {
	d := StreamDelta(ss, added)
	d.Session.Seq, d.Floor = seq, floor
	s.emit(core.EventStreamMessage, d)
}

// SessionFloors 是三类会话存储当前的序号下限，见 sequence。
type SessionFloors struct {
	HTTP      uint64 `json:"http"`
	WebSocket uint64 `json:"webSocket"`
	Stream    uint64 `json:"stream"`
}

func (s *Service) SessionFloors() SessionFloors {
	return SessionFloors{HTTP: s.sessions.floor(), WebSocket: s.ws.floor(), Stream: s.stream.floor()}
}

// emitFloors 广播不随会话推送送达的下限变化（调小容量、清空），没有新流量时界面也能及时删掉。
func (s *Service) emitFloors() {
	s.emit(core.EventSessionFloors, s.SessionFloors())
}

// ---- 录制 ----

// IsRecording 返回当前是否在录制(抓包写入存储)。
func (s *Service) IsRecording() bool { return s.recording.Load() }

// StartRecording 开始录制。
func (s *Service) StartRecording() { s.recording.Store(true) }

// StopRecording 停止录制。
func (s *Service) StopRecording() { s.recording.Store(false) }

// ---- Flow 记录(由内置 CaptureInterceptor 调用) ----

// RecordFlowStarted 在读到请求时记录一个 pending 会话并广播。
//
// 开始、响应头与完成三处由转发 goroutine 调用，此时 f 只归它写，DTO 在 flowUpdateMu 之外构造；
// 锁内补上异步写进 Flow 的进程信息，再与存储、广播一起完成。
func (s *Service) RecordFlowStarted(f *flow.Flow) {
	if !s.recording.Load() {
		return
	}
	s.recordFlowStarted(f)
}

// RecordResentFlowStarted 记录主窗口重发的请求开始。之后与抓到的请求一样经 Record* 更新与完成，
// 进行中被删除、清空或淘汰后不再写回；重发由用户主动发起，不看录制开关。
func (s *Service) RecordResentFlowStarted(f *flow.Flow) { s.recordFlowStarted(f) }

func (s *Service) recordFlowStarted(f *flow.Flow) {
	p := publish(f)
	s.flowUpdateMu.Lock()
	defer s.flowUpdateMu.Unlock()
	p.snapshot.setProcess(f.Process())
	_, floor := s.sessions.putWithPending(f, &p)
	s.emitHTTP(core.EventFlowStarted, p.snapshot, floor)
}

// RecordFlowCompleted 在拿到响应/完成时更新会话、累加统计并广播。
// 开始时没有入库（停录期间）的不记；进行中被删除、清空或淘汰的只计入统计，不写回。
func (s *Service) RecordFlowCompleted(f *flow.Flow) {
	// 摘要要扫一遍响应正文，而这里每个请求都会走，只为仍在存储里的会话构造。
	var dto HTTPSessionDTO
	if _, ok := s.sessions.get(f.ID); ok {
		f.Biz = s.biz.Load().extract(f)
		dto = SessionDTO(f)
	}
	s.flowUpdateMu.Lock()
	defer s.flowUpdateMu.Unlock()
	seq, floor, stored, removed := s.sessions.complete(f)
	if stored || removed {
		s.stats.record(f)
	}
	if !stored {
		return
	}
	dto.Seq = seq
	dto.setProcess(f.Process())
	s.emitHTTP(core.EventFlowCompleted, dto, floor)
}

// RecordFlowResponseHeaders 发布流式响应头快照，供持续接收期间展示。
// 须由转发 goroutine 调用；异步进程补全只读取已发布的快照。
func (s *Service) RecordFlowResponseHeaders(f *flow.Flow) {
	p := publish(f)
	s.flowUpdateMu.Lock()
	defer s.flowUpdateMu.Unlock()
	p.snapshot.setProcess(f.Process())
	if floor, ok := s.sessions.updatePending(&p); ok {
		s.emitHTTP(core.EventFlowUpdated, p.snapshot, floor)
	}
}

// RecordFlowUpdated 发布异步进程补全，复用进行中会话的快照。
func (s *Service) RecordFlowUpdated(f *flow.Flow) {
	s.flowUpdateMu.Lock()
	defer s.flowUpdateMu.Unlock()
	it, exists := s.sessions.view(f.ID)
	if !exists {
		return
	}
	dto := summaryOf(f, it.p.snapshot, it.pending)
	dto.Seq = it.seq
	s.emitHTTP(core.EventFlowUpdated, dto, s.sessions.floor())
}

// summaryOf 是会话的摘要。进行中的会话仍由转发 goroutine 改写，只能取它发布的快照，
// 进程信息另经 Flow 的并发安全访问器补上。
func summaryOf(f *flow.Flow, snapshot HTTPSessionDTO, pending bool) HTTPSessionDTO {
	if !pending {
		return SessionDTO(f)
	}
	snapshot.setProcess(f.Process())
	return snapshot
}

// ---- 会话查询 ----

// Sessions 返回最新优先的分页会话摘要与总数。
func (s *Service) Sessions(page, pageSize int) ([]HTTPSessionDTO, int) {
	views, total := s.sessions.listStable(page, pageSize)
	out := make([]HTTPSessionDTO, 0, len(views))
	for _, v := range views {
		dto := summaryOf(v.f, v.p.snapshot, v.pending)
		dto.Seq = v.seq
		out = append(out, dto)
	}
	return out, total
}

// Session 返回单个会话，带请求与响应的正文预览。
func (s *Service) Session(id string) (HTTPSessionDTO, bool) {
	return s.SessionWithBodyPreviews(id, true, true)
}

// SessionMetadata 返回不构造 Body 预览的轻量会话索引。进行中的会话取发布的快照，
// 并与 HAR 导出一样按尚无响应处理，状态码筛选不匹配它们。
func (s *Service) SessionMetadata(id string) (HTTPSessionMetadata, bool) {
	f, p, pending, ok := s.sessions.stableView(id)
	if !ok {
		return HTTPSessionMetadata{}, false
	}
	meta := HTTPSessionMetadata{ID: f.ID, RequestAt: f.Timing.RequestAt}
	if pending {
		meta.Method, meta.Host = p.snapshot.Request.Method, p.snapshot.Request.Host
		return meta, true
	}
	if f.Request != nil {
		meta.Method = f.Request.Method
		meta.Host = f.Request.Host
	}
	if f.Response != nil {
		meta.StatusCode = f.Response.Status
		meta.HasResponse = true
	}
	return meta, true
}

// SessionWithBodyPreviews 返回会话 DTO，并按调用方需要决定是否构造请求/响应 Body 预览。
// 进行中的会话返回发布的快照，请求正文取自发布的请求副本，没有响应正文。
func (s *Service) SessionWithBodyPreviews(id string, includeRequestBody, includeResponseBody bool) (HTTPSessionDTO, bool) {
	it, ok := s.sessions.view(id)
	if !ok {
		return HTTPSessionDTO{}, false
	}
	if !it.pending {
		dto := sessionDTO(it.f, includeRequestBody, includeResponseBody)
		dto.Seq = it.seq
		return dto, true
	}
	dto := it.p.snapshot
	if includeRequestBody && it.p.request != nil {
		dto.Request.Body = flow.BodyPreview(it.p.request.Body, bodyPreviewLimit)
	}
	dto.setProcess(it.f.Process())
	return dto, true
}

// SessionIDs 返回调用时刻的会话 ID 快照，顺序与 Sessions 一致（最新优先）。
func (s *Service) SessionIDs() []string { return s.sessions.ids() }

// SessionCounts 是各类会话的条数与容量；容量是最多保留的条数，超出时淘汰最旧的。
type SessionCounts struct {
	HTTP              int `json:"http"`
	HTTPCapacity      int `json:"httpCapacity"`
	WebSocket         int `json:"webSocket"`
	WebSocketCapacity int `json:"webSocketCapacity"`
	Stream            int `json:"stream"`
	StreamCapacity    int `json:"streamCapacity"`
}

// SessionCounts 返回调用时刻的条数。
func (s *Service) SessionCounts() SessionCounts {
	_, httpN := s.sessions.list(1, 0)
	_, wsN := s.ws.list(1, 0)
	_, streamN := s.stream.list(1, 0)
	return SessionCounts{
		HTTP: httpN, HTTPCapacity: s.sessions.capacity(),
		WebSocket: wsN, WebSocketCapacity: s.ws.cap,
		Stream: streamN, StreamCapacity: s.stream.cap,
	}
}

// RawFlow 返回底层 Flow。进行中的抓包会话仍由转发 goroutine 改写，读它的请求要用 SessionRequest；
// 构造器与重发发出的会话存的是副本，可直接读。
func (s *Service) RawFlow(id string) (*flow.Flow, bool) {
	return s.sessions.get(id)
}

// SessionRequest 返回会话可读的请求，供重发、以会话为蓝本构造请求等只读场景使用。进行中的会话
// 仍由转发 goroutine 改写：请求取它发布的副本，与详情页展示的一致；f 只可读 ID、Protocol、ConnID
// 这类创建后不再改写的字段。返回值与存储共享，调用方不得修改。
func (s *Service) SessionRequest(id string) (*flow.Flow, *flow.Request, bool) {
	f, p, pending, ok := s.sessions.stableView(id)
	if !ok {
		return nil, nil, false
	}
	r := readableRequest(f, p, pending)
	if r == nil {
		return nil, nil, false
	}
	return f, r, true
}

// messageOf 取会话 source 一侧的消息，source 缺省按 response。请求侧对进行中的会话取发布的副本；
// 响应侧只在会话结束后可读，此前响应仍由转发 goroutine 改写。
func (s *Service) messageOf(id, source string) (*flow.Request, *flow.Response, bool) {
	if source == "request" {
		_, r, ok := s.SessionRequest(id)
		return r, nil, ok
	}
	f, _, pending, ok := s.sessions.stableView(id)
	if !ok || pending || f.Response == nil {
		return nil, nil, false
	}
	return nil, f.Response, true
}

// MessageBody 按需返回会话请求或响应体的原始字节(base64)与 MIME,供 UI 预览图片等
// 二进制内容——这些内容在 SessionDTO 里被 BodyPreview 丢成空串。source 取 "request"
// 或 "response"(缺省按 response)。会话/对应消息不存在时 ok=false。
func (s *Service) MessageBody(id, source string) (*BodyDTO, bool) {
	req, res, ok := s.messageOf(id, source)
	switch {
	case !ok:
		return nil, false
	case req != nil:
		return bodyDTO(req.Body, req.Header), true
	}
	// 走过透传旁路的响应体不在内存里,按需读盘(见 internal/bodycache)。
	if path, size := res.BodyFile(); path != "" {
		return bodyDTOFromFile(path, size, res.Header), true
	}
	return bodyDTO(res.Body, res.Header), true
}

// MessageRawBody 返回会话请求或响应体的原始字节与 MIME,供另存为本地文件等场景。
// 与 MessageBody 不同:不做 base64 编码,也不受预览大小上限约束。
//
// 注意:走过透传旁路的响应体可能很大(整部视频),用这个方法会把它整块读进内存。
// 另存为一类只需要落盘的场景请改用 MessageBodySource,直接拿文件路径做流式拷贝。
func (s *Service) MessageRawBody(id, source string) ([]byte, string, bool) {
	req, res, ok := s.messageOf(id, source)
	switch {
	case !ok:
		return nil, "", false
	case req != nil:
		return req.Body, detectMIME(req.Header, req.Body), true
	}
	if path, _ := res.BodyFile(); path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, "", false
		}
		return data, detectMIME(res.Header, data), true
	}
	return res.Body, detectMIME(res.Header, res.Body), true
}

// BodySource 描述一份可另存的消息体:要么已在内存(Data),要么是一份落盘副本(Path)。
// 调用方据此选择直接写出还是做流式拷贝,避免把整部视频读进内存。
type BodySource struct {
	Path string // 非空则内容在此文件,Data 为空
	Data []byte // Path 为空时的内存字节
	Mime string
	Size int64
}

// MessageBodySource 返回会话请求/响应体的来源(内存字节或落盘副本路径)与 MIME,
// 供「另存为」按最省内存的方式落盘。会话/消息不存在或体为空时 ok=false。
func (s *Service) MessageBodySource(id, source string) (BodySource, bool) {
	req, res, ok := s.messageOf(id, source)
	switch {
	case !ok:
		return BodySource{}, false
	case req != nil:
		if len(req.Body) == 0 {
			return BodySource{}, false
		}
		return BodySource{Data: req.Body, Mime: detectMIME(req.Header, req.Body), Size: int64(len(req.Body))}, true
	}
	if path, size := res.BodyFile(); path != "" {
		if _, err := os.Stat(path); err != nil {
			return BodySource{}, false // 副本已被淘汰
		}
		// 落盘副本没有内容可嗅探,MIME 只能取自响应头(媒体响应一定带 Content-Type)。
		return BodySource{Path: path, Mime: detectMIME(res.Header, nil), Size: size}, true
	}
	if len(res.Body) == 0 {
		return BodySource{}, false
	}
	return BodySource{Data: res.Body, Mime: detectMIME(res.Header, res.Body), Size: int64(len(res.Body))}, true
}

// BodyInfoDTO 是消息体的元信息(不含字节)。
type BodyInfoDTO struct {
	Mime string `json:"mime"`
	Size int64  `json:"size"`
}

// MessageBodyInfo 只回消息体的 MIME 与大小,不搬运内容 —— 音视频预览据此渲染信息条,
// 字节另经 ServeMessageBody 按需流式取。消息体为空或落盘副本已被淘汰时 ok=false。
func (s *Service) MessageBodyInfo(id, source string) (BodyInfoDTO, bool) {
	src, ok := s.MessageBodySource(id, source)
	if !ok {
		return BodyInfoDTO{}, false
	}
	return BodyInfoDTO{Mime: src.Mime, Size: src.Size}, true
}

// DeleteSession 删除一个 HTTP 会话或 WebSocket 连接；流式会话与它所属的 HTTP 会话同 ID，一并删除。
func (s *Service) DeleteSession(id string) {
	if f, ok := s.sessions.get(id); ok {
		s.agentTexts.drop(f)
	}
	s.sessions.delete(id)
	s.ws.delete(id)
	s.stream.delete(id)
}

// ClearSessions 清空 HTTP、WebSocket 和流式会话。
func (s *Service) ClearSessions() {
	s.sessions.clear()
	s.ws.clear()
	s.stream.clear()
	s.agentTexts.drop(nil)
	s.emitFloors()
}

// ---- WebSocket 会话 ----

// RecordWSSession 存储/更新一条 WebSocket 会话并广播。停录期间不新建，已在记录的连接照常更新到关闭。
// added 是本次新增的消息(仅元数据变化时为 nil),只有它会被推给 UI —— 见 WSDeltaDTO。
func (s *Service) RecordWSSession(ws *flow.WSSession, added *flow.WSMessage) {
	if seq, floor, ok := s.ws.update(ws, s.recording.Load); ok {
		s.emitWS(ws, added, seq, floor)
	}
}

// WSSessions 返回分页 WebSocket 会话。
func (s *Service) WSSessions(page, pageSize int) ([]WSSessionDTOType, int) {
	list, total := s.ws.list(page, pageSize)
	out := make([]WSSessionDTOType, 0, len(list))
	for _, e := range list {
		dto := WSSessionDTO(e.v)
		dto.Seq = e.seq
		out = append(out, dto)
	}
	return out, total
}

// WSSession 返回单个 WebSocket 会话。
func (s *Service) WSSession(id string) (WSSessionDTOType, bool) {
	e, ok := s.ws.entry(id)
	if !ok {
		return WSSessionDTOType{}, false
	}
	dto := WSSessionDTO(e.v)
	dto.Seq = e.seq
	return dto, true
}

// ---- 流式会话(SSE / gRPC / 分块流) ----

// RecordStreamSession 存储/更新一条流会话并广播。added 语义同 RecordWSSession。
// 流会话与所属 HTTP 会话同 ID，只在 HTTP 会话仍在存储里时新建：停录期间开始、或等响应头时被删除的请求不留流会话。
func (s *Service) RecordStreamSession(ss *flow.StreamSession, added *flow.StreamMessage) {
	if seq, floor, ok := s.stream.update(ss, func() bool { return s.sessions.has(ss.ID) }); ok {
		s.emitStream(ss, added, seq, floor)
	}
}

// RecordResentStreamSession 同 RecordStreamSession，供主窗口的重发使用，另返回所属 HTTP 会话是否仍在存储里：
// 为假表示这条重发已被删除、清空或淘汰，调用方据此停止它。
//
// 先核对再写入：写入会发出推送，收到推送后才发生的删除、清空或淘汰由下一次写回发现。
func (s *Service) RecordResentStreamSession(ss *flow.StreamSession, added *flow.StreamMessage) bool {
	kept := s.sessions.has(ss.ID)
	s.RecordStreamSession(ss, added)
	return kept
}

// StreamSessions 返回分页流会话。
func (s *Service) StreamSessions(page, pageSize int) ([]StreamSessionDTOType, int) {
	list, total := s.stream.list(page, pageSize)
	out := make([]StreamSessionDTOType, 0, len(list))
	for _, e := range list {
		dto := StreamSessionDTO(e.v)
		dto.Seq = e.seq
		out = append(out, dto)
	}
	return out, total
}

// StreamSession 返回单个流会话。
func (s *Service) StreamSession(id string) (StreamSessionDTOType, bool) {
	e, ok := s.stream.entry(id)
	if !ok {
		return StreamSessionDTOType{}, false
	}
	dto := StreamSessionDTO(e.v)
	dto.Seq = e.seq
	return dto, true
}

// ---- 统计 ----

// Statistics 返回统计快照。
func (s *Service) Statistics() StatisticsDTO { return s.stats.snapshot() }

// ---- 规则 ----

func (s *Service) Rules() []*InterceptRule               { return s.rules.list() }
func (s *Service) Rule(id string) (*InterceptRule, bool) { return s.rules.get(id) }

// CreateRule 新建界面或 REST 的规则：来源与到期时刻只由 MCP 设置，这里清空。
func (s *Service) CreateRule(r *InterceptRule) *InterceptRule {
	r.CreatedBy, r.ExpiresAt = "", ""
	return s.rules.create(r)
}
func (s *Service) UpdateRule(id string, r *InterceptRule) (*InterceptRule, bool) {
	return s.rules.update(id, r)
}
func (s *Service) ToggleRule(id string, enabled bool) (*InterceptRule, bool) {
	return s.rules.toggle(id, enabled)
}
func (s *Service) DeleteRule(id string) { s.rules.delete(id) }

// ---- 配置 ----

func (s *Service) Config() AppConfig { return s.cfg.get() }

// SetUpstreamApplier 注入「下发上游代理地址到引擎」的回调(装配层在 New 之后调用)。
func (s *Service) SetUpstreamApplier(fn func(addr string) error) { s.applyUpstream = fn }

// SetProxyAuthApplier 注入「下发 Sniffy 本地代理客户端认证」的回调,并立即应用
// 已持久化的初始配置。
func (s *Service) SetProxyAuthApplier(fn func(enabled bool, username, password string) error) {
	s.applyProxyAuth = fn
	if fn != nil {
		c := s.cfg.get()
		_ = fn(c.ProxyAuth, c.ProxyUsername, c.ProxyPassword)
	}
}

// SetDecryptScopeApplier 注入「下发 HTTPS 解密范围到引擎」的回调(装配层在 New 之后调用)。
func (s *Service) SetDecryptScopeApplier(fn func(enabled bool, mode string, allow, deny []string) error) {
	s.applyDecryptScope = fn
}

// SetTLSInsecureHostsApplier 注入下发器并立即应用当前名单,与配置更新串行执行。
func (s *Service) SetTLSInsecureHostsApplier(fn func([]string) error) {
	s.applyMu.Lock()
	defer s.applyMu.Unlock()
	s.applyTLSInsecureHosts = fn
	if fn != nil {
		_ = fn(s.cfg.get().TLSInsecureHosts)
	}
}

// applyScope 以当前配置把解密范围下发给引擎(幂等)。
func (s *Service) applyScope(c AppConfig) {
	if s.applyDecryptScope != nil {
		_ = s.applyDecryptScope(c.EnableHTTPS, c.DecryptScope, c.DecryptAllow, c.DecryptDeny)
	}
}

// SetSystemProxyApplier 注入「把系统代理指向/释放监听端口」的回调(桌面装配层调用)。
func (s *Service) SetSystemProxyApplier(fn func(enabled bool) error) { s.applySystemProxy = fn }

// SetStaleSystemProxyCleaner 注入「清除残留的指向本程序端口的系统代理」回调(桌面装配层调用)。
func (s *Service) SetStaleSystemProxyCleaner(fn func()) { s.clearStaleSystemProxy = fn }

// SetThrottleApplier 注入「启用 / 关闭网络限速」的回调(装配层调用)。
func (s *Service) SetThrottleApplier(fn func(enabled bool, kibPerSecond int64) error) {
	s.applyThrottle = fn
}

// SetPassthroughApplier 注入「大体积响应透传旁路」的开关与阈值回调(装配层调用),
// 并立即以持久化的当前配置应用一次。
func (s *Service) SetPassthroughApplier(fn func(enabled bool, thresholdBytes int64) error) {
	s.applyPassthrough = fn
	c := s.cfg.get()
	_ = fn(c.LargeBodyPassthrough, c.LargeBodyKiB*1024)
}

// UpdateConfig 合并配置补丁、持久化,并把受影响的项下发到运行时。整个过程由 applyMu
// 串行;配置更新是用户手动触发的低频操作,串行化的代价可以忽略。MCP 设置在 applyMu 之外下发,见 applyMCP。
func (s *Service) UpdateConfig(patch map[string]any) AppConfig {
	c, mcpChange := s.updateConfigAndMCP(patch)
	if mcpChange != nil {
		s.applyMCP(*mcpChange)
	}
	return c
}

// updateConfigAndMCP 在 applyMu 内合并配置补丁，并把其中的 MCP 设置并入运行中的状态；
// 补丁里没有 MCP 设置时第二个返回值为 nil。
func (s *Service) updateConfigAndMCP(patch map[string]any) (AppConfig, *mcpChange) {
	s.applyMu.Lock()
	defer s.applyMu.Unlock()
	return s.updateConfigLocked(patch), s.mergeMCPPatchLocked(patch)
}

// updateConfigLocked 即 UpdateConfig，供要先读配置再据此生成补丁的调用方在同一次持锁里完成。调用方持有 applyMu。
func (s *Service) updateConfigLocked(patch map[string]any) AppConfig {
	// 配置与修订号一起写入,保证相同修订号对应同一份更新偏好。
	s.updates.mu.Lock()
	previous := s.cfg.get()
	c := s.cfg.update(patch)
	updateChanged := previous.UpdateCheck != c.UpdateCheck || previous.UpdateSkipped != c.UpdateSkipped
	if updateChanged {
		s.updates.rev++
	}
	s.updates.mu.Unlock()

	if v, ok := patch["recording"].(bool); ok {
		s.recording.Store(v)
	}
	if v, ok := patch["maxFlows"].(float64); ok && int(v) > 0 {
		s.sessions.setCap(int(v))
		s.emitFloors()
	}
	// 上游代理开关/地址即时生效:以合并后的最终配置下发(幂等,地址未变时引擎内部不会动连接池)。
	if s.applyUpstream != nil {
		_ = s.applyUpstream(c.EffectiveUpstream())
	}
	if s.applyProxyAuth != nil {
		_, authChanged := patch["proxyAuth"].(bool)
		_, usernameChanged := patch["proxyUsername"].(string)
		_, passwordChanged := patch["proxyPassword"].(string)
		if authChanged || usernameChanged || passwordChanged {
			_ = s.applyProxyAuth(c.ProxyAuth, c.ProxyUsername, c.ProxyPassword)
		}
	}
	// HTTPS 解密范围(总开关 / 模式 / 白黑名单)即时生效。
	s.applyScope(c)
	if s.applyTLSInsecureHosts != nil && !slices.Equal(previous.TLSInsecureHosts, c.TLSInsecureHosts) {
		_ = s.applyTLSInsecureHosts(slices.Clone(c.TLSInsecureHosts))
	}
	// 前端每次推送都带 systemProxy,故以「值变化」为准,避免无关配置变更反复执行外部命令;
	// 接管失败留下残留时,关闭请求即使值未变也要再清理一次。
	if v, ok := patch["systemProxy"].(bool); ok && s.applySystemProxy != nil {
		changed := v != previous.SystemProxy
		cleanupResidual := !v && s.systemProxyResidual
		if changed || cleanupResidual {
			switched := s.switchSystemProxy(v)
			// 未达成时退回原开关,前端据此把开关拨回;只为清残留的请求没有改动开关,无需回退。
			if !switched && changed {
				s.cfg.setSystemProxy(previous.SystemProxy)
				c.SystemProxy = previous.SystemProxy
			}
		}
	}
	_, throttleChanged := patch["throttle"].(bool)
	rate, throttleRateChanged := patchInt64(patch["throttleKiBps"])
	throttleRateChanged = throttleRateChanged && validThrottleKiBps(rate)
	if (throttleChanged || throttleRateChanged) && s.applyThrottle != nil {
		_ = s.applyThrottle(c.Throttle, c.ThrottleKiBps)
	}
	_, passthroughChanged := patch["largeBodyPassthrough"].(bool)
	size, passthroughSizeChanged := patchInt64(patch["largeBodyKiB"])
	passthroughSizeChanged = passthroughSizeChanged && size > 0
	if (passthroughChanged || passthroughSizeChanged) && s.applyPassthrough != nil {
		_ = s.applyPassthrough(c.LargeBodyPassthrough, c.LargeBodyKiB*1024)
	}
	if _, ok := patch["bizStatusRules"]; ok {
		s.biz.Store(newBizMatcher(c.BizStatusRules))
	}
	if updateChanged {
		s.emitUpdateState()
	}
	return c
}

// ---- 证书 ----

// CertificatePEM 返回根 CA 证书 PEM。
func (s *Service) CertificatePEM() []byte { return s.cert.ExportPEM() }

// IOSMobileconfig 返回内嵌根证书的 iOS 配置描述文件(.mobileconfig)。
func (s *Service) IOSMobileconfig() []byte { return s.cert.ExportMobileconfig() }

// SetCA 替换证书存储使用的 CA(用于重新生成 CA 后刷新导出)。
func (s *Service) SetCA(c ca.CA) {
	s.cert.setCA(c)
	// 换上的根证书多半还没有被系统信任，虚拟网卡开启期间要立即改为盲转发。
	s.RecheckTunCATrust()
}

// CertificateExportAs 按 format(pem/crt/der/p12/bundle)导出根证书;p12 需 password。
func (s *Service) CertificateExportAs(format, password string) ([]byte, string, error) {
	return s.cert.ExportAs(format, password)
}

// ---- 导入的服务端证书(应对固定证书场景) ----

// SetServerCertsApplier 注入「下发导入的服务端证书到引擎」的回调(装配层在 New 之后调用),
// 注入后立即以当前持久化的证书应用一次。
func (s *Service) SetServerCertsApplier(fn func([]*tls.Certificate) error) {
	s.applyServerCertsFn = fn
	s.applyServerCerts()
}

// applyServerCerts 以当前持久化的导入证书构建证书列表并下发给引擎(幂等)。
func (s *Service) applyServerCerts() {
	if s.applyServerCertsFn != nil {
		_ = s.applyServerCertsFn(s.serverCerts.certList())
	}
}

// ServerCerts 返回已导入的服务端证书摘要(不含私钥)。
func (s *Service) ServerCerts() []ServerCertDTO { return s.serverCerts.dtos() }

// ImportServerCert 校验并保存一条服务端证书 + 私钥,匹配域名从证书自身(SAN/CN)提取,随后热下发到引擎。
// 证书与私钥不匹配、或证书不含可用域名时返回错误。
func (s *Service) ImportServerCert(certPEM, keyPEM string) (ServerCertDTO, error) {
	dto, err := s.serverCerts.importCert(certPEM, keyPEM)
	if err != nil {
		return ServerCertDTO{}, err
	}
	s.applyServerCerts()
	return dto, nil
}

// DeleteServerCert 按证书指纹删除导入证书并热下发。
func (s *Service) DeleteServerCert(id string) {
	s.serverCerts.delete(id)
	s.applyServerCerts()
}

// ---- 外部产生的会话(重发 / 构造器) ----
//
// 本段方法一律不看 recording 开关:用户亲手点的请求,不该因为抓包正暂停就丢掉记录。
//
// 调用方契约:传入对象的指针会被直接存进 store,而 emit 出去的事件由订阅者在别的
// goroutine 上消费,故传进来的必须是深拷贝快照,交出之后不再写它。

// ImportFlowStarted 广播一条进行中的外部 flow(如重发)并存入会话。
func (s *Service) ImportFlowStarted(f *flow.Flow) {
	s.emitImported(core.EventFlowStarted, f)
}

// ImportFlowCompleted 更新并广播一条完成的外部 flow,累加统计。
// 构造器页签与 MCP 的 send_request 靠这些推送拿到终态，所以外部 flow 及其流式、WebSocket 会话
// 在进行中被删除或清空后仍随进展写回。
func (s *Service) ImportFlowCompleted(f *flow.Flow) {
	f.Biz = s.biz.Load().extract(f)
	s.stats.record(f)
	s.emitImported(core.EventFlowCompleted, f)
}

// ImportFlowUpdated 更新并广播一条仍在进行中的外部 flow(如构造器已收到 SSE 响应头、
// 消息还在陆续到达)。与 ImportFlowCompleted 只差一处:不累加统计 —— 一条流在收尾时
// 由 ImportFlowCompleted 计一次,中途每刷新一次都记会把一次请求算成很多次。
func (s *Service) ImportFlowUpdated(f *flow.Flow) {
	s.emitImported(core.EventFlowUpdated, f)
}

// emitImported 存入一条外部 flow 并广播其摘要。
func (s *Service) emitImported(t core.EventType, f *flow.Flow) {
	seq, floor := s.sessions.put(f)
	dto := SessionDTO(f)
	dto.Seq = seq
	s.emitHTTP(t, dto, floor)
}

// ImportStreamSession 存储/更新一条由 UI 主动发起(构造器)的流会话并广播。
// 不看录制开关 —— 否则暂停录制时用构造器发 SSE,只会留下一条没有任何消息的空壳会话。
func (s *Service) ImportStreamSession(ss *flow.StreamSession, added *flow.StreamMessage) {
	seq, floor := s.stream.put(ss)
	s.emitStream(ss, added, seq, floor)
}

// ImportWSSession 存储/更新一条由构造器发起的 WebSocket 会话并广播,同样不看录制开关。
func (s *Service) ImportWSSession(ws *flow.WSSession, added *flow.WSMessage) {
	seq, floor := s.ws.put(ws)
	s.emitWS(ws, added, seq, floor)
}

// ---- 状态 ----

// UptimeSeconds 返回运行时长(秒)。
func (s *Service) UptimeSeconds() int64 {
	return int64(time.Since(s.startTime).Seconds())
}
