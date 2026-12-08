/**
 * Wails v3 后端桥接层。
 *
 * 桌面端经 `@wailsio/runtime` 的 Call.ByName 直接调用 Go 侧 Bridge 的导出方法,
 * 完整方法名为 `<包导入路径>.Bridge.<方法名>`，桌面进程通过 Bridge 完成管理操作。
 *
 * 注意:方法名字符串必须与 internal/desktop/app.go 中 Bridge 的导出方法严格对应。
 */
import { Call } from '@wailsio/runtime'
import type { HttpSession, InterceptRule, Statistics, WebSocketSession, StreamSession } from '@/types'
import type { ResumePatch } from '@/workbench/views/breakpoints/model'
import type { BizStatusRule } from '@/workbench/lib/bizStatus'

/** Bridge 类型的完整限定名前缀(= Go 包导入路径 + 结构体名)。 */
const NS = 'github.com/mintfog/sniffy/internal/desktop.Bridge'

/** 调用一个 Bridge 方法并按 T 解析返回值。Call.ByName 返回 CancellablePromise。 */
function call<T>(method: string, ...args: unknown[]): Promise<T> {
  return Call.ByName(`${NS}.${method}`, ...args) as unknown as Promise<T>
}

/** floor 是取完这一页之后存储的序号下限，见 SessionFloors。 */
export interface SessionPage {
  data: HttpSession[]
  total: number
  floor: number
}

export interface WSSessionPage {
  data: WebSocketSession[]
  total: number
  floor: number
}

/** 各类会话的条数与容量（对应 Go 侧 service.SessionCounts）；超出容量时后端淘汰最旧的。 */
export interface SessionCounts {
  http: number
  httpCapacity: number
  webSocket: number
  webSocketCapacity: number
  stream: number
  streamCapacity: number
}

/**
 * 三类会话存储的序号下限（对应 Go 侧 service.SessionFloors）。后端只从最旧的一端淘汰会话，
 * 存储里的会话序号都不低于下限，且下限只增不减；会话推送与分页结果都带着它，
 * 推送之外的变化（调小容量、清空）经 session_floors 事件送达。
 */
export interface SessionFloors {
  http: number
  webSocket: number
  stream: number
}

/** flow_started / flow_updated / flow_completed 的载荷：会话摘要加推送时的 HTTP 会话下限。 */
export type HttpSessionEvent = HttpSession & { floor: number }

/** 按需拉取的原始消息体（对应 Go 侧 service.BodyDTO，用于图片等二进制内容预览）。 */
export interface SessionBody {
  mime: string
  size: number
  /** 原始字节的标准 base64；tooLarge 时为空。 */
  base64?: string
  /** 超过预览上限：不返回字节，仅元信息。 */
  tooLarge?: boolean
}

/** 消息体元信息（对应 Go 侧 service.BodyInfoDTO）：只有 MIME 与大小，内容另经 sessionBodyUrl 取。 */
export interface SessionBodyInfo {
  mime: string
  size: number
}

/** 按正文筛选会话的一次查询（对应 Go 侧 service.BodySearch）。 */
export interface BodySearch {
  side: 'request' | 'response'
  op: string
  value: string
  ids: string[]
}

/** 请求构造器发送一次请求的入参（对应 Go 侧 flow.RequestSpec）。 */
export interface RequestSpec {
  /** 空或缺省按 http 解释；graphql 与 http 共用处理路径，并附加后端标签。 */
  kind?: 'http' | 'graphql' | 'sse' | 'ws'
  method: string
  url: string
  /** 有序头部；保留大小写与重复项，后端按此顺序原样写线。 */
  headers: [string, string][]
  /**
   * 与 headers 下标对齐的值字节旁路；非空项按解码后的字节写线，空项采用对应 headers 值。
   * 列表存在时按整份头解析；全部头值为合法 UTF-8 时省略该字段。
   */
  headersB64?: string[]
  body: string
  /** 蓝本 flow id，仅作溯源标记；空串表示空白构造。 */
  fromId: string
  /** 是否让这次请求经过插件 / 重写规则 / 断点。 */
  viaPipeline: boolean
}

/** 以某条已捕获请求为蓝本预填构造器时的保真快照（对应 Go 侧 service.ComposeSeedDTO）。 */
export interface ComposeSeed {
  flowId: string
  method: string
  url: string
  headers: [string, string][]
  /**
   * 与 headers 下标对齐的值字节旁路；构造器按这里的字节值生成出站头部。
   */
  headersB64?: string[]
  body?: string
  bodySize: number
  /** 原体采用二进制形态，构造器显示体积信息。 */
  bodyBinary?: boolean
  /** 原体超过 service.MaxComposeSeedBytes，构造器显示大小限制信息。 */
  bodyTooLarge?: boolean
}

/**
 * 消息体字节流的地址：指向 Go 侧挂在资源服务器上的 /body 路由（见 internal/desktop/bodyroute.go），
 * 支持 Range，可直接作为 <video>/<audio> 的 src；大体积媒体正文由 Go 侧资源路由提供。
 */
export function sessionBodyUrl(id: string, source: 'request' | 'response'): string {
  return `/body/${encodeURIComponent(id)}?source=${source}`
}

export interface StreamSessionPage {
  data: StreamSession[]
  total: number
  floor: number
}

export interface RuleRegexPreviewInput {
  pattern: string
  sample: string
  replacement?: string
  caseSensitive: boolean
}

export interface RuleRegexPreviewResult {
  matched: boolean
  output: string
  syntaxError?: string
  tooLarge?: boolean
}

/** 规则包里的一条规则（对应 Go 侧 service.SharedRule）。 */
export interface SharedRule {
  name: string
  description?: string
  priority: number
  logicOperator?: 'AND' | 'OR'
  conditions: InterceptRule['conditions']
  actions: InterceptRule['actions']
  tags?: string[]
}

export type RuleImpactLevel = 'high' | 'medium' | 'low'

export interface RuleImpact {
  action: string
  level: RuleImpactLevel
  target?: string
}

/** 导入预览里的一条规则；error 不为空时不能导入。 */
export interface RuleImportItem {
  index: number
  rule: SharedRule
  error?: string
  level?: RuleImpactLevel
  impacts?: RuleImpact[]
  anyHost?: boolean
  duplicate?: boolean
}

export interface RuleImportPreview {
  name: string
  exportedAt?: string
  rules: RuleImportItem[]
}

export interface RuleExportCheck {
  id: string
  name: string
  error?: string
}

/** 要导出的规则里一处含凭据的值（对应 Go 侧 service.RuleSecret），不带原值。 */
export interface RuleSecret {
  id: string
  ruleId: string
  section: 'conditions' | 'actions'
  index: number
  type: string
  kind: 'header' | 'url' | 'query' | 'body'
  header?: string
  fields?: string[]
  breaksImport?: boolean
}

export interface RuleExportScan {
  rules: RuleExportCheck[]
  secrets: RuleSecret[]
}

export interface RuleExport {
  bundle: string
  code: string
  rules: number
  cleared: number
}

export interface AppConfig {
  port: number
  enableHTTPS: boolean
  tlsInsecureHosts?: string[]
  recording: boolean
  maxFlows?: number
  upstream?: boolean
  upstreamAddr?: string
  upstreamAuth?: boolean
  upstreamUsername?: string
  upstreamPasswordSet?: boolean
  proxyAuth?: boolean
  proxyUsername?: string
  proxyPasswordSet?: boolean
  systemProxy?: boolean
  autoSystemProxy?: boolean
  throttle?: boolean
  throttleKiBps?: number
  /** 关闭主窗口后是否留在系统托盘;false 则关闭 = 完全退出。 */
  runInBackground?: boolean
  bizStatusRules?: BizStatusRule[]
  /** 虚拟网卡是否接管 IPv6（有 IPv6 默认路由时），下次开启时生效。 */
  tunIPv6: boolean
  /** 虚拟网卡是否拦截 QUIC（UDP 443），下次开启时生效。 */
  tunBlockQUIC: boolean
  /** 不进虚拟网卡的目标网段（规范化的 CIDR），下次开启时生效。 */
  tunBypass?: string[]
  /** MCP 总开关；关闭时 socket、本机 HTTP 端点与全部会话立即关闭。 */
  mcpEnabled?: boolean
  /** MCP 的修改档（规则、插件）与发请求档。 */
  mcpAllowModify?: boolean
  mcpAllowNetwork?: boolean
  /** 允许 AI 助手读取凭据原文。 */
  mcpRevealSecrets?: boolean
  /** 桌面版在 127.0.0.1:mcpHttpPort 上的 /mcp。 */
  mcpHttpEnabled?: boolean
  mcpHttpPort?: number
}

export type CaptureAppMode = 'all' | 'include' | 'exclude'

/** 抓取范围方案（对应 Go 侧 service.CaptureProfile）。id 为 all 的是内置方案「全部」。 */
export interface CaptureProfile {
  id: string
  name: string
  appMode: CaptureAppMode
  /** 程序名或绝对路径（后端规范化后的结果）；appMode 为 all 时保留但不生效。 */
  apps?: string[]
  /** 主机白名单，为空表示不限主机。 */
  hosts?: string[]
}

/** 全部方案与当前方案（对应 Go 侧 service.CaptureProfiles），profiles 的首项是内置方案。 */
export interface CaptureProfiles {
  active: string
  profiles: CaptureProfile[]
}

export const ALL_CAPTURE_PROFILE = 'all'

/** 可加入应用名单的一个程序（对应 Go 侧 procinfo.AppChoice）。 */
export interface AppChoice {
  /** 显示名，与条目相同时缺省。 */
  name?: string
  /** 加入名单用的条目：macOS 上是 App 名，其余是可执行文件的文件名。 */
  entry: string
  /** 可执行文件的路径，macOS 上已安装的应用是 .app 包的路径。 */
  path?: string
  iconData?: string
  iconType?: string
}

/** path 处程序的图标（对应 Go 侧 procinfo.AppIcon）。 */
export interface AppIcon {
  path: string
  iconData: string
  iconType: string
}

/** 会话右键「只抓 / 不抓这个应用」之后的结果：加入或移出名单的条目、改后的当前方案，以及它是否为此新建。 */
export interface AppCaptureChange {
  app: string
  profile: CaptureProfile
  created: boolean
}

/** 代理实际监听的绑定地址/端口（对应 Go 侧 ListenInfo，只读）。 */
export interface ListenInfo {
  host: string
  port: number
}

/** 代理监听状态（对应 Go 侧 service.ProxyStatus）；errorCode 与 proxyStartup.<code> 文案键对应。 */
export interface ProxyStatus {
  port: number
  running: boolean
  errorCode?: 'address_in_use' | 'permission_denied' | 'listen_failed'
  error?: string
}

/** 一张本机网卡上的可用内网 IPv4 候选（对应 Go 侧 netinfo.LANAddr）。 */
export interface LANAddr {
  ip: string
  /** 网卡设备名（en0/eth0/Windows 友好名）。 */
  interface: string
  /** 人类可读名（如 macOS 的 Wi-Fi/以太网）；取不到时同 interface。 */
  label: string
  /** 是否 RFC1918 私有网段。 */
  private: boolean
  /** 是否内核默认出站网卡的源地址。 */
  preferred: boolean
}

export type PluginMeta = Record<string, unknown>

/** 一条导入的服务端证书摘要（对应 Go 侧 service.ServerCertDTO，不含私钥）。 */
export interface ServerCert {
  /** 证书指纹（SHA-256 hex），删除时按它引用。 */
  id: string
  /** 从证书 SAN（无 SAN 时回退 CN）提取的匹配域名。 */
  hosts: string[]
  subject: string
  issuer: string
  /** 证书有效期截止（RFC3339）。 */
  notAfter: string
}

/** 清单里匹配本机平台的下载产物（对应 Go 侧 service.UpdateAssetDTO）。 */
export interface UpdateAsset {
  name: string
  url: string
  size: number
}

/** 对应 Go 侧 service.UpdateStateDTO，经调用返回值与 update_state 事件传递完整快照。 */
export interface UpdateState {
  /** 更新状态与更新偏好的修订号，用于丢弃迟到的旧快照。 */
  revision: number
  status: 'idle' | 'checking' | 'latest' | 'available' | 'downloading' | 'downloaded' | 'error'
  current: string
  latest?: string
  publishedAt?: string
  notesUrl?: string
  notes?: string
  asset?: UpdateAsset
  checkedAt?: string
  error?: string
  /** 失败的阶段，用于显示对应提示与重试入口。 */
  errorStage?: 'check' | 'download'
  /** 该不该提醒用户：有新版、未被跳过、且不是开发构建。 */
  notify: boolean
  skippedVersion?: string
  autoCheck: boolean
  devBuild?: boolean
  downloadedPath?: string
  downloaded?: number
  /** 下载期间为清单登记的正数大小。 */
  total?: number
  /**
   * 由产物类型与 Go 构建目标决定：run 启动安装并退出应用，open 打开镜像，
   * replace 退出后替换为新应用包并重新打开，reveal 打开所在目录。
   */
  installAction: 'run' | 'open' | 'replace' | 'reveal'
}

/** HAR 导出的脱敏选项（对应 Go 侧 service.SanitizeOptions）。 */
export interface SanitizeOptions {
  redact: boolean
  /** 额外按名称匹配的敏感字段，仅在 redact 时生效。 */
  fields?: string[]
  omitBodies: boolean
  omitClientInfo: boolean
}

/** 一次导出的脱敏结果（对应 Go 侧 service.SanitizeStats）。 */
export interface SanitizeStats {
  redacted: number
  /** 无法按字段脱敏而整段省略的正文数（解析失败、超限或 multipart）。 */
  unparsed: number
}

/** 虚拟网卡的状态快照（对应 Go 侧 service.TunStatus），经调用返回值与 tun_state 事件传递。 */
export interface TunStatus {
  /** 每次状态变化时递增，用于丢弃迟到的旧快照。 */
  revision: number
  state: 'off' | 'starting' | 'running' | 'stopping' | 'failed'
  /** 虚拟网卡在系统里的名字，运行中才有。 */
  name?: string
  /** 根证书未被系统信任：经虚拟网卡的 HTTPS 一律直接转发、不解密，只抓明文 HTTP。 */
  caUntrusted?: boolean
  /** failed 时是失败原因；stopping 时是没能及时关掉网卡或开启失败的原因，此时网卡可能还在。 */
  error?: string
  /** failed 时失败原因的分类（对应 Go 侧 TunError* 常量），没有分类的缺省。 */
  errorCode?: 'elevation_unavailable'
}

/** 直通名单里的一条（对应 Go 侧 service.DecryptBypassEntry）：到该主机的透明连接不解密、直接转发。 */
export interface DecryptBypassEntry {
  /** 小写的 host:port。 */
  host: string
  /** 进名单的原因，取值见 Go 侧 DecryptBypassEntry.Reason；未知取值原样展示。 */
  reason: string
  /** 记录生效的时间（RFC 3339）。 */
  since: string
}

/** 一个在线的 MCP 客户端（对应 Go 侧 mcp.Client）。 */
export interface MCPClient {
  id: number
  /** 客户端报上的名称与版本，还没报时缺省。 */
  name?: string
  version?: string
  /** 连上来的程序；经中继连接时是拉起中继的程序。查不到时缺省。 */
  program?: string
  pid: number
  /** RFC 3339。 */
  connectedAt: string
  lastActive: string
}

/** 一次 MCP 修改档的调用（对应 Go 侧 mcp.AuditEntry），MCP 页的操作记录列出最近 500 条。 */
export interface MCPActivityEntry {
  /** RFC 3339。 */
  time: string
  client: string
  clientVersion?: string
  transport: 'socket' | 'http'
  /** 经 socket 连接时的对端进程。 */
  pid?: number
  tool: string
  /** 脱敏后的参数摘要。 */
  args: string
  result: 'ok' | 'error' | 'declined'
  error?: string
  /** 创建或改动的对象，例如规则 ID。 */
  objects?: string[]
}

/** MCP 页的状态（对应 Go 侧 desktop.MCPStatus），状态变化经 mcp_state 事件通知。 */
export interface MCPStatus {
  /** 每次状态变化时递增，用于丢弃迟到的旧快照。 */
  revision: number
  enabled: boolean
  socket: {
    path?: string
    /** in_use 表示另一个 Sniffy 实例已在提供 MCP。 */
    state: 'off' | 'listening' | 'in_use' | 'failed'
    error?: string
  }
  http?: {
    enabled: boolean
    port: number
    state: 'off' | 'listening' | 'failed'
    url?: string
    /** failed 时失败原因的分类（对应 Go 侧 ProxyError* 常量）。 */
    errorCode?: 'address_in_use' | 'permission_denied' | 'listen_failed'
    error?: string
  }
  clients: MCPClient[]
  relay: {
    /** 这个构建是否随包带着中继，没有时不能安装。 */
    bundled: boolean
    path?: string
    /** installed 表示已安装，但构建没有随包的中继可比较。 */
    state: 'missing' | 'current' | 'outdated' | 'installed'
    /** Windows 上 WSL 里经 interop 运行中继的路径。 */
    wslPath?: string
    error?: string
  }
}

/** MCP 的一个工具（对应 Go 侧 mcp.ToolInfo）；档位没开启的工具客户端看不到。 */
export interface MCPTool {
  name: string
  title: string
  tier: 'read' | 'modify' | 'network'
}

/** MCP 的一个提示词（对应 Go 侧 mcp.PromptInfo），客户端里通常以斜杠命令出现。 */
export interface MCPPrompt {
  name: string
  title: string
  description: string
  arguments?: { name: string; description: string; required?: boolean }[]
}

/** MCP 提供的全部工具与提示词（对应 Go 侧 mcp.Catalog）。 */
export interface MCPCatalog {
  tools: MCPTool[]
  prompts: MCPPrompt[]
}

/** 本机一个 MCP 客户端的配置状态（对应 Go 侧 clientconfig.Status）。 */
export interface MCPClientConfig {
  id: 'claudeCode' | 'cursor' | 'claudeDesktop' | 'vscode' | 'codex'
  /** 配置文件，用户目录写成 ~。 */
  path: string
  /** absent：没找到客户端；unreadable：配置解析不了，不自动写入。 */
  state: 'absent' | 'missing' | 'current' | 'differs' | 'unreadable'
  /** file 直接合并写入配置文件，cli 调用客户端自己的命令行。 */
  method: 'file' | 'cli'
  /** 找到的客户端命令行，只在 cli 方式下有。 */
  cli?: string
  writable: boolean
  error?: string
}

/** 经中继握手一次的结果（对应 Go 侧 mcp.Handshake）。 */
export interface MCPHandshake {
  server: string
  version: string
  protocol: string
  millis: number
}

/** 全局断点开关状态（对应 Go 侧 GlobalBreakState）。 */
export interface GlobalBreakState {
  onRequest: boolean
  onResponse: boolean
}

/** URL 断点规则（对应 Go 侧 pipeline.BreakRule）。 */
export interface BreakRule {
  id: string
  url: string
  /** 缺省为通配 / 子串匹配；'path' / 'host' 见 Go 侧 pipeline.BreakMatchPath / BreakMatchHost。 */
  match?: 'path' | 'host'
  onRequest: boolean
  onResponse: boolean
  enabled: boolean
}

/** 桥接 API:每个方法对应 Go 侧 Bridge 的一个导出方法。 */
export const Bridge = {
  // 会话
  /** 返回 null 表示用户取消了文件选择。 */
  exportSessions: (ids: string[], sanitize: SanitizeOptions) =>
    call<SanitizeStats | null>('ExportSessions', ids, sanitize),
  importSessions: () => call<{ imported: number; dropped?: number; ids: string[] } | null>('ImportSessions'),
  getSessions: (page: number, pageSize: number) => call<SessionPage>('GetSessions', page, pageSize),
  getSessionCounts: () => call<SessionCounts>('GetSessionCounts'),
  /** 列表与推送里的会话不带正文，读取单条会话才带上正文预览。 */
  getSession: (id: string) => call<HttpSession | null>('GetSession', id),
  /** 返回 ids 中正文命中条件的会话。 */
  searchSessionBodies: (q: BodySearch) => call<string[]>('SearchSessionBodies', q),
  /** 按需拉取请求/响应体原始字节（base64），用于预览图片等二进制内容。 */
  getSessionBody: (id: string, source: 'request' | 'response') =>
    call<SessionBody | null>('GetSessionBody', id, source),
  /** 只取消息体的 MIME 与大小（不搬运字节）；体为空或落盘副本已被清理时返回 null。 */
  getSessionBodyInfo: (id: string, source: 'request' | 'response') =>
    call<SessionBodyInfo | null>('GetSessionBodyInfo', id, source),
  /** 把请求/响应体原始字节另存为本地文件（系统保存对话框；不受预览大小上限约束）。 */
  saveSessionBody: (id: string, source: 'request' | 'response') =>
    call<boolean>('SaveSessionBody', id, source),
  deleteSession: (id: string) => call<void>('DeleteSession', id),
  clearSessions: () => call<void>('ClearSessions'),

  // WebSocket 会话（实时帧仍经 ws_message 事件推送；这里用于启动/重连时回填历史会话）
  getWSSessions: (page: number, pageSize: number) => call<WSSessionPage>('GetWSSessions', page, pageSize),
  getWSSession: (id: string) => call<WebSocketSession | null>('GetWSSession', id),

  // 流式会话(SSE / gRPC / 分块流;实时消息经 stream_message 事件推送,这里回填历史)
  getStreamSessions: (page: number, pageSize: number) => call<StreamSessionPage>('GetStreamSessions', page, pageSize),
  getStreamSession: (id: string) => call<StreamSession | null>('GetStreamSession', id),

  // 统计
  getStatistics: () => call<Statistics>('GetStatistics'),

  // 配置
  getConfig: () => call<AppConfig>('GetConfig'),
  updateConfig: (patch: Record<string, unknown>) => call<AppConfig>('UpdateConfig', patch),
  /** 代理实际监听的绑定地址/端口（只读，启动期确定，不可经 updateConfig 修改）。 */
  getListenInfo: () => call<ListenInfo>('GetListenInfo'),
  /** 代理监听状态；未运行时主窗口显示启动失败的恢复页。 */
  getProxyStatus: () => call<ProxyStatus>('GetProxyStatus'),
  /** 以指定端口重新启动监听。监听仍失败时 resolve 为 running=false；reject 表示请求被拒绝（端口非法或正在退出）。 */
  retryProxy: (port: number) => call<ProxyStatus>('RetryProxy', port),
  /** 构建期注入的版本号（对应 Go 侧 internal/version.Get）；浏览器直开时 reject，调用方回退前端常量。 */
  getVersion: () => call<string>('GetVersion'),
  /** 本机所有可用内网 IPv4 候选(推荐项在前)；多网卡时供用户自选。非 Wails 环境会 reject。 */
  getLanIPs: () => call<LANAddr[]>('GetLANIPs'),

  // 更新
  getUpdateState: () => call<UpdateState>('GetUpdateState'),
  /** 立即查一次发布清单；清单源连不上时状态里带失败原因，不会 reject。 */
  checkUpdate: () => call<UpdateState>('CheckUpdate'),
  /** 后台下载本机平台的安装包；本平台没有对应产物时 reject。进度经事件推送。 */
  downloadUpdate: () => call<UpdateState>('DownloadUpdate'),
  cancelUpdateDownload: () => call<UpdateState>('CancelUpdateDownload'),
  /** 开关启动后的静默检查（持久化到 config.json）。 */
  setUpdateAutoCheck: (enabled: boolean) => call<UpdateState>('SetUpdateAutoCheck', enabled),
  /** 记下不再提醒的版本号；空串表示跳过当前查到的最新版。 */
  skipUpdateVersion: (version = '') => call<UpdateState>('SkipUpdateVersion', version),
  clearSkippedUpdateVersion: () => call<UpdateState>('ClearSkippedUpdateVersion'),
  /** 在系统文件管理器里打开安装包所在目录；返回是否已打开。 */
  revealUpdateDownload: () => call<boolean>('RevealUpdateDownload'),
  /** 执行 installAction；run 与 replace 成功后应用随即退出，调用可能无法返回。 */
  installUpdate: () => call<boolean>('InstallUpdate'),

  // 虚拟网卡（TUN）
  getTunStatus: () => call<TunStatus>('GetTunStatus'),
  /** 开始开启并立即返回 starting，结果经 tun_state 事件推送；上一次开启的网卡还没消失时 reject。 */
  startTun: () => call<TunStatus>('StartTun'),
  /** 等网卡消失后返回；没能及时关掉时报错，状态停在 stopping。 */
  stopTun: () => call<TunStatus>('StopTun'),
  getDecryptBypass: () => call<DecryptBypassEntry[]>('GetDecryptBypass'),
  /** 删掉一条记录，此后到该主机的透明连接重新尝试解密；返回删除后的名单。 */
  forgetDecryptBypass: (host: string) => call<DecryptBypassEntry[]>('ForgetDecryptBypass', host),
  /** 清空直通名单，返回清空后的名单。 */
  clearDecryptBypass: () => call<DecryptBypassEntry[]>('ClearDecryptBypass'),
  /** 会话右键的「只抓这个应用」（capture 为 true）与「不抓这个应用」，规则见 Go 侧 Service.SetAppCaptured。 */
  setAppCaptured: (processPath: string, processName: string, capture: boolean) =>
    call<AppCaptureChange>('SetAppCaptured', processPath, processName, capture),
  // 抓取范围方案
  getCaptureProfiles: () => call<CaptureProfiles>('GetCaptureProfiles'),
  /** 新建（id 为空）或修改方案，返回后端规范化的结果。 */
  saveCaptureProfile: (profile: CaptureProfile) => call<CaptureProfile>('SaveCaptureProfile', profile),
  deleteCaptureProfile: (id: string) => call<void>('DeleteCaptureProfile', id),
  setActiveCaptureProfile: (id: string) => call<CaptureProfile>('SetActiveCaptureProfile', id),
  /** 此刻有网络连接的程序，要查看全部进程的连接，只在打开选择列表时调用。 */
  getNetworkApps: () => call<AppChoice[]>('GetNetworkApps'),
  /** 本机安装的应用（Windows、macOS），不带图标。 */
  getInstalledApps: () => call<AppChoice[]>('GetInstalledApps'),
  /** 这些路径处程序的图标，提不出的不返回。 */
  getAppIcons: (paths: string[]) => call<AppIcon[]>('GetAppIcons', paths),
  /** 名单里的每一项此刻有没有进程在运行，与 apps 一一对应。 */
  getAppsRunning: (apps: string[]) => call<boolean[]>('GetAppsRunning', apps),
  /** 弹出系统的选择文件对话框，返回选中的程序路径，取消时为空串。 */
  pickProgram: (title: string) => call<string>('PickProgram', title),

  // MCP（开关与端口走 updateConfig）
  getMCPStatus: () => call<MCPStatus>('GetMCPStatus'),
  /** 把随包的中继安装或重新安装到固定位置；失败时 reject。 */
  installMCPRelay: () => call<MCPStatus>('InstallMCPRelay'),
  disconnectMCPClients: () => call<MCPStatus>('DisconnectMCPClients'),
  /** 本机 /mcp 校验的 token，与 headless 的管理 API 共用。 */
  getMCPToken: () => call<string>('GetMCPToken'),
  getMCPActivity: () => call<MCPActivityEntry[]>('GetMCPActivity'),
  getMCPCatalog: () => call<MCPCatalog>('GetMCPCatalog'),
  getMCPClientConfigs: () => call<MCPClientConfig[]>('GetMCPClientConfigs'),
  /** 把中继写进客户端的配置，返回各客户端最新的状态。 */
  writeMCPClientConfig: (id: MCPClientConfig['id']) => call<MCPClientConfig[]>('WriteMCPClientConfig', id),
  /** 像客户端那样经已安装的中继握手一次。 */
  checkMCPRelay: () => call<MCPHandshake>('CheckMCPRelay'),

  // 录制
  startRecording: () => call<void>('StartRecording'),
  stopRecording: () => call<void>('StopRecording'),
  isRecording: () => call<boolean>('IsRecording'),

  // 证书
  getCertificatePEM: () => call<string>('GetCertificatePEM'),

  // 拦截规则
  getRules: () => call<InterceptRule[]>('GetRules'),
  previewRuleRegex: (input: RuleRegexPreviewInput) =>
    call<RuleRegexPreviewResult>('PreviewRuleRegex', input),
  createRule: (rule: InterceptRule) => call<InterceptRule>('CreateRule', rule),
  updateRule: (id: string, rule: InterceptRule) => call<InterceptRule | null>('UpdateRule', id, rule),
  toggleRule: (id: string, enabled: boolean) => call<boolean>('ToggleRule', id, enabled),
  deleteRule: (id: string) => call<void>('DeleteRule', id),
  /** 以已捕获会话为蓝本新建规则；失败时的错误文本是稳定代码（见 Go 侧 service.ErrMockBody* 等）。 */
  createRuleFromFlow: (id: string, kind: string, name: string) =>
    call<InterceptRule>('CreateRuleFromFlow', id, kind, name),
  previewRuleImport: (text: string) => call<RuleImportPreview>('PreviewRuleImport', text),
  /** 规则以停用状态导入；失败时的错误文本是稳定代码（rule_bundle_invalid 等）。 */
  importRules: (text: string, indexes: number[]) =>
    call<{ rules: InterceptRule[] }>('ImportRules', text, indexes),
  /** 弹出选择文件对话框并返回文件内容，取消时为空串。 */
  readRuleImportFile: (title: string) => call<string>('ReadRuleImportFile', title),
  scanRuleExport: (ids: string[]) => call<RuleExportScan>('ScanRuleExport', ids),
  exportRules: (ids: string[], name: string, keep: string[]) =>
    call<RuleExport>('ExportRules', { ids, name, keep }),

  // 重发 / 构造器 / 证书
  resendFlow: (id: string) => call<boolean>('ResendFlow', id),
  /** 按给定内容发起一次请求，返回新 flow 的 id；URL 无法解析等输入问题会 reject。 */
  sendRequest: (spec: RequestSpec) => call<string>('SendRequest', spec),
  /** 取一条已捕获请求的保真快照供构造器预填；会话不存在返回 null。 */
  composeSeed: (id: string) => call<ComposeSeed | null>('ComposeSeed', id),
  /** 停止一条构造器发起的 SSE 流；返回是否命中进行中的流。 */
  stopStream: (flowId: string) => call<boolean>('StopStream', flowId),
  /** 建立一条出站 WebSocket，返回会话 id；该 id 即 ws_message 事件里 WebSocketSession.id。 */
  openWebSocket: (spec: RequestSpec) => call<string>('OpenWebSocket', spec),
  /** 往一条活动连接写一帧；type 为 'binary'/'ping' 时 data 是 base64。 */
  sendWSMessage: (flowId: string, type: 'text' | 'binary' | 'ping', data: string) =>
    call<void>('SendWSMessage', flowId, type, data),
  closeWebSocket: (flowId: string) => call<void>('CloseWebSocket', flowId),
  regenerateCA: () => call<string>('RegenerateCA'),
  isCATrusted: () => call<boolean>('IsCATrusted'),
  /** 把根证书装入本机系统信任库;授权对话框由后端按平台触发。 */
  installCAToSystem: () => call<void>('InstallCAToSystem'),
  /** 按格式弹保存对话框写盘根证书;format ∈ pem|crt|der|p12|bundle;password 仅 p12 生效。 */
  exportCACertAs: (format: 'pem' | 'crt' | 'der' | 'p12' | 'bundle', password: string) =>
    call<boolean>('ExportCACertAs', format, password),
  /** 弹打开对话框选择要导入的根证书文件(.p12/.pfx/.pem/.crt),返回绝对路径或空串。 */
  pickImportCAFile: () => call<string>('PickImportCAFile'),
  /** 从给定路径导入根证书（自动分流 PKCS12 与 PEM Bundle），返回新根 PEM。 */
  importCAFromFile: (path: string, password: string) => call<string>('ImportCAFromFile', path, password),

  // 导入的服务端证书(应对固定证书场景:用真实证书 + 私钥替代 MITM 现签的伪造证书)
  /** 列出已按主机导入的服务端证书摘要(不含私钥)。 */
  getServerCerts: () => call<ServerCert[]>('GetServerCerts'),
  /** 校验并导入一条服务端证书 + 私钥(PEM),匹配域名从证书自身提取;不匹配或无可用域名时 reject。 */
  importServerCert: (certPEM: string, keyPEM: string) =>
    call<ServerCert>('ImportServerCert', certPEM, keyPEM),
  /** 按证书指纹删除导入证书。 */
  deleteServerCert: (id: string) => call<void>('DeleteServerCert', id),

  // 插件
  getPlugins: () => call<PluginMeta[]>('GetPlugins'),
  enablePlugin: (id: string, enabled: boolean) => call<void>('EnablePlugin', id, enabled),
  getPluginSource: (id: string) => call<string>('GetPluginSource', id),
  savePluginSource: (id: string, source: string) => call<void>('SavePluginSource', id, source),
  createPlugin: (meta: PluginMeta, source: string) => call<PluginMeta>('CreatePlugin', meta, source),
  deletePlugin: (id: string) => call<void>('DeletePlugin', id),
  updatePluginManifest: (id: string, patch: PluginMeta) => call<void>('UpdatePluginManifest', id, patch),
  clearPluginLogs: (id: string) => call<void>('ClearPluginLogs', id),

  // 断点（暂停的 flow）。载荷形状见 workbench/views/breakpoints/model.ts 的 parsePausedFlow。
  getBreakpoints: () => call<unknown[]>('GetBreakpoints'),
  /**
   * 放行；edit 为 null 表示原样放行。
   * 返回 false 表示该条已解除暂停；reject 表示编辑校验错误，flow 保持暂停。
   */
  resumeBreakpoint: (id: string, edit: ResumePatch | null) => call<boolean>('ResumeBreakpoint', id, edit),
  abortBreakpoint: (id: string) => call<boolean>('AbortBreakpoint', id),
  /** 批量处置全部暂停项，返回实际处置的条数。 */
  resumeAllBreakpoints: () => call<number>('ResumeAllBreakpoints'),
  abortAllBreakpoints: () => call<number>('AbortAllBreakpoints'),
  /** 把自动放行时刻整体推后一个周期；新时刻随 breakpoint_hit 事件下发。 */
  extendBreakpoint: (id: string) => call<boolean>('ExtendBreakpoint', id),
  setGlobalBreak: (onRequest: boolean, onResponse: boolean) =>
    call<void>('SetGlobalBreak', onRequest, onResponse),
  getGlobalBreak: () => call<GlobalBreakState>('GetGlobalBreak'),

  // URL 断点规则
  getBreakRules: () => call<BreakRule[]>('GetBreakRules'),
  addBreakRule: (url: string, onRequest: boolean, onResponse: boolean, match: '' | 'path' | 'host' = '') =>
    call<BreakRule>('AddBreakRule', url, match, onRequest, onResponse),
  updateBreakRule: (id: string, url: string, onRequest: boolean, onResponse: boolean, enabled: boolean) =>
    call<boolean>('UpdateBreakRule', id, url, onRequest, onResponse, enabled),
  deleteBreakRule: (id: string) => call<void>('DeleteBreakRule', id),

  // 窗口（桌面外壳）
  /** 打开（或聚焦已存在的）独立系统窗口承载某个页面：settings | tools | about | plugins | rules | compose。 */
  openWindow: (view: string, query = '') => call<void>('OpenWindow', view, query),
  /** 把主窗口带到前台。 */
  focusMain: () => call<void>('FocusMain'),
  /** 用菜单模型重建 macOS 顶部系统菜单栏（仅 mac 调用；见 workbench/shell/nativeMenu.ts）。 */
  setMenu: (items: unknown[]) => call<void>('SetMenu', items),
  /** 弹系统「保存文件」对话框并由 Go 写盘；返回是否已保存。 */
  saveTextFile: (defaultName: string, content: string) => call<boolean>('SaveTextFile', defaultName, content),
}
