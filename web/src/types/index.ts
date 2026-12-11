// HTTP 请求/响应类型
export interface HttpRequest {
  id: string
  method: string
  url: string
  headers: Record<string, string>
  /**
   * 稀疏值字节旁路：键对应 headers 中值含非 UTF-8 字节的首值，使用标准 base64 编码。
   * 全部头值为合法 UTF-8 时省略该字段。
   */
  headersB64?: Record<string, string>
  /** 正文文本预览，只在读取单条会话时带上；列表与推送里缺省。 */
  body?: string
  /** 正文字节数。 */
  size: number
  /** 正文能按文本展示（单条会话里 body 有内容）；列表与推送不带 body，靠它判断有没有正文可复制。 */
  textBody?: boolean
  /** 请求体边收边发、会话里没有保存，只知道 size；与真的没有请求体区分开。 */
  bodyNotKept?: boolean
  timestamp: string
  clientIP: string
  host: string
  path: string
  protocol: string
  httpVersion?: string
  userAgent?: string
  serverIP?: string
  serverPort?: number
}

export interface HttpResponse {
  id: string
  requestId: string
  status: number
  statusText: string
  httpVersion?: string
  headers: Record<string, string>
  /**
   * 稀疏值字节旁路：键对应 headers 中值含非 UTF-8 字节的首值，使用标准 base64 编码。
   * 全部头值为合法 UTF-8 时省略该字段。
   */
  headersB64?: Record<string, string>
  /** 同 HttpRequest.body。 */
  body?: string
  timestamp: string
  size: number
  /** 同 HttpRequest.textBody。 */
  textBody?: boolean
  responseTime: number
  /** Content-Type 没有声明 JSON、正文却是完整的 JSON 文档。 */
  jsonBody?: boolean
}

export interface FlowExecution {
  kind: 'rule' | 'plugin'
  id: string
  name: string
  phase: 'request' | 'response'
}

/** 按用户规则从响应 JSON 顶级字段取出的业务状态。 */
export interface BizStatus {
  code: string
  message?: string
  /** 配了成功值且取值不在其中。 */
  failed?: boolean
}

export interface HttpSession {
  id: string
  /** 入库序号（后端按入库先后分配，清空后也不归零）；低于存储下限的会话已被淘汰。 */
  seq: number
  request: HttpRequest
  response?: HttpResponse
  duration?: number
  status: 'pending' | 'completed' | 'error'
  blocked?: boolean
  modified?: boolean
  executions?: FlowExecution[]
  biz?: BizStatus
  /** 处理出错原因（如 TLS 握手失败）；仅 error 状态可能有值 */
  error?: string
  // 进程信息
  processName?: string
  processId?: number
  processPath?: string
  processUser?: string
  // 进程图标信息
  iconData?: string     // Base64编码的图标数据
  iconType?: string     // 图标类型 (ico, png, svg)
  iconSize?: string     // 图标尺寸 (16x16, 32x32, etc.)
  hasIcon?: boolean     // 是否有图标
  iconCategory?: string // 图标类别 (browser, development, system, etc.)
}

// WebSocket 类型
export interface WebSocketMessage {
  id: string
  sessionId: string
  direction: 'inbound' | 'outbound'
  type: 'text' | 'binary'
  /** 文本帧为原文；二进制帧（binary=true）为 base64，前端按需 hex 展示 */
  data: string
  /** true 时 data 为 base64 编码的二进制帧 */
  binary?: boolean
  timestamp: string
  /** 载荷真实字节数，可能大于 data 还原出来的长度（见 truncated） */
  size: number
  /** data 只是载荷开头一段：会话保留策略或预览上限所致 */
  truncated?: boolean
}

export interface WebSocketSession {
  id: string
  /** 同 HttpSession.seq。 */
  seq: number
  url: string
  /** 后端取值：open（连接中）| closed（已关闭） */
  status: 'open' | 'closed'
  startTime: string
  endTime?: string
  messageCount: number
  totalSize: number
  messages: WebSocketMessage[]
  // 进程信息
  processName?: string
  processId?: number
  processPath?: string
  processUser?: string
  // 进程图标信息
  iconData?: string     // Base64编码的图标数据
  iconType?: string     // 图标类型 (ico, png, svg)
  iconSize?: string     // 图标尺寸 (16x16, 32x32, etc.)
  hasIcon?: boolean     // 是否有图标
  iconCategory?: string // 图标类别 (browser, development, system, etc.)
}

// 双向流类型(SSE / gRPC / 分块流)。StreamSession.id == 所属 HTTP Flow 的 id。
export type StreamKind = 'sse' | 'grpc' | 'chunk'

export interface StreamMessage {
  id: string
  sessionId: string
  direction: 'inbound' | 'outbound' // server->client | client->server
  kind: StreamKind
  /** SSE 的 event 名;gRPC/chunk 为空 */
  eventType?: string
  /** 缺省为数据事件；注释和控制记录的 data 保留 SSE 原始块 */
  sseType?: 'comment' | 'control'
  /** 文本按原文;二进制(binary=true)为 base64 */
  data: string
  binary?: boolean
  timestamp: string
  seq: number
  /** 载荷真实字节数，可能大于 data 还原出来的长度（见 truncated） */
  size: number
  /** data 只是载荷开头一段：会话保留策略或预览上限所致 */
  truncated?: boolean
}

export interface StreamSession {
  id: string
  /** 同 HttpSession.seq。 */
  seq: number
  url: string
  kind: StreamKind
  method?: string
  statusCode?: number
  status: 'open' | 'closed'
  startTime: string
  endTime?: string
  messageCount: number
  totalSize: number
  messages: StreamMessage[]
  /** 流由 Sniffy 自己发出（构造器、重发），进行中可用 Bridge.stopStream 停止。 */
  outbound?: boolean
  // 进程信息
  processName?: string
  processId?: number
  iconData?: string
  iconType?: string
  hasIcon?: boolean
  iconCategory?: string
}

/**
 * 长连接会话的实时推送载荷（对应 Go 侧 service.WSDeltaDTO / StreamDeltaDTO）。
 *
 * ws_message / stream_message 每帧携带一条新增消息，前端按增量累加会话时间线。
 *
 * - `session.messages` 恒为空数组，会话正文由前端自己累加。
 * - `message` 缺省表示这次只有元数据变化（建会话 / 补进程 / 关闭）。
 * - `retained` 是后端裁剪后保留的条数，本地时间线据此裁到同样长度。
 * - `session.messageCount` 兼作序号：它按真实收到的条数递增、不受裁剪影响。事件总线
 *   对慢订阅者是直接丢弃的，跳号即意味着漏帧，须整条重拉（见 mergeDelta 的 gap）。
 * - `floor` 是推送时这类会话存储的序号下限，见 SessionFloors。
 */
export interface SessionDelta<S, M> {
  session: S
  message?: M
  retained: number
  floor: number
}

export type WsDelta = SessionDelta<WebSocketSession, WebSocketMessage>
export type StreamDelta = SessionDelta<StreamSession, StreamMessage>

// 连接类型
export interface Connection {
  id: string
  clientIP: string
  serverIP: string
  clientPort: number
  serverPort: number
  protocol: 'HTTP' | 'HTTPS' | 'WebSocket' | 'TCP'
  startTime: string
  endTime?: string
  status: 'active' | 'closed' | 'error'
  bytesIn: number
  bytesOut: number
  duration?: number
  // 进程信息
  processName?: string
  processId?: number
  processPath?: string
  processUser?: string
}

// 过滤器和搜索类型
export interface Filter {
  method?: string[]
  status?: number[]
  host?: string[]
  contentType?: string[]
  protocol?: string[]
  timeRange?: {
    start: string
    end: string
  }
}

export interface SearchQuery {
  term: string
  field?: 'url' | 'headers' | 'body' | 'all'
  caseSensitive?: boolean
  regex?: boolean
}

// API 响应类型
export interface ApiResponse<T> {
  data: T
  success: boolean
  message?: string
  timestamp: string
}

export interface PaginatedResponse<T> {
  data: T[]
  total: number
  page: number
  pageSize: number
  hasNext: boolean
  hasPrev: boolean
}

// 配置类型
export interface SniffyConfig {
  port: number
  host: string
  enableHTTPS: boolean
  tlsInsecureHosts?: string[]
  caCertPath?: string
  plugins: PluginConfig[]
  filters: Filter
  recording: boolean
}

export interface PluginConfig {
  name: string
  enabled: boolean
  config: Record<string, unknown>
}

// 统计数据类型
export interface Statistics {
  totalRequests: number
  totalSessions: number
  totalBytes: number
  requestsPerSecond: number
  averageResponseTime: number
  statusCodeDistribution: Record<number, number>
  methodDistribution: Record<string, number>
  topHosts: Array<{ host: string; count: number }>
}

// UI 状态类型
export interface UIState {
  sidebarCollapsed: boolean
  darkMode: boolean
  selectedSession?: string
  filterPanelOpen: boolean
  currentView: 'sessions' | 'requests' | 'websockets' | 'dashboard'
}

// 拦截器类型
export interface InterceptRule {
  id: string
  name: string
  description?: string
  enabled: boolean
  conditions: InterceptCondition[]
  actions: InterceptAction[]
  priority: number
  logicOperator: 'AND' | 'OR' // 条件之间的逻辑关系
  tags?: string[]
  createdAt: string
  updatedAt: string
  /** 经 MCP 创建时形如 mcp:Claude Code，界面与 REST 创建的为空；只由后端设置。 */
  createdBy?: string
  /** 临时规则的到期时刻（RFC 3339），到期后后端删除它；只由 MCP 设置。 */
  expiresAt?: string
}

// 匹配条件类型
export type ConditionType = 
  // URL相关
  | 'url' | 'url_host' | 'url_path' | 'url_query' | 'url_fragment'
  // HTTP相关
  | 'method' | 'scheme' | 'port'
  // 请求相关
  | 'request_header' | 'request_body' | 'request_size' | 'content_type'
  // 响应相关  
  | 'response_status' | 'response_header' | 'response_body' | 'response_size'
  // 文件类型
  | 'file_extension' | 'mime_type'
  // 时间相关
  | 'time_of_day' | 'day_of_week'
  // 其他
  | 'client_ip' | 'server_ip' | 'user_agent'

// 操作符类型
export type ConditionOperator = 
  // 文本匹配
  | 'equals' | 'not_equals' | 'contains' | 'not_contains'
  | 'starts_with' | 'ends_with' | 'regex' | 'not_regex'
  // 数值比较
  | 'greater_than' | 'less_than' | 'between'
  // 存在性检查
  | 'exists' | 'not_exists' | 'is_empty' | 'not_empty'
  // 列表匹配
  | 'in_list' | 'not_in_list'

export interface InterceptCondition {
  type: ConditionType
  operator: ConditionOperator
  value: string | number | string[]
  value2?: string | number // 用于 between 操作符
  caseSensitive?: boolean
  negate?: boolean // 取反
  headerName?: string // 当type为header时，指定header名称
}

// 动作类型
export type ActionType = 
  // 请求控制
  | 'block' | 'allow' | 'redirect' | 'auto_respond'
  // 请求修改
  | 'modify_url' | 'modify_method' | 'modify_headers' | 'modify_body' | 'replace_body'
  // 响应修改
  | 'modify_status' | 'modify_response_headers' | 'modify_response_body'
  // 流量控制
  | 'delay' | 'timeout' | 'bandwidth_limit'
  // 调试相关
  | 'breakpoint' | 'log'

export interface InterceptAction {
  type: ActionType
  parameters: ActionParameters
  enabled?: boolean
  description?: string
}

// 动作参数类型
export interface ActionParameters {
  // 阻止/允许
  message?: string
  statusCode?: number
  
  // 重定向
  url?: string
  preserveQuery?: boolean
  
  // 自动响应
  response?: {
    status: number
    /** 数组值逐项回放（如多条 Set-Cookie）。 */
    headers?: Record<string, string | string[]>
    body?: string
    contentType?: string
  }
  /** 原样回放从会话固化的响应，命中后响应阶段的规则与插件不再处理它。 */
  final?: boolean
  
  // URL修改
  newUrl?: string
  urlPattern?: string
  replacement?: string
  
  // 方法修改
  newMethod?: string
  
  // 头部修改
  headers?: {
    add?: Record<string, string>
    modify?: Record<string, string>
    remove?: string[]
  }
  name?: string
  value?: string
  
  // 请求体修改
  body?: string
  bodyPattern?: string
  bodyReplacement?: string
  contentType?: string
  
  // 响应修改
  responseHeaders?: {
    add?: Record<string, string>
    modify?: Record<string, string>
    remove?: string[]
  }
  responseBody?: string
  responseBodyPattern?: string
  responseBodyReplacement?: string
  
  // 延迟
  milliseconds?: number
  randomDelay?: boolean
  minDelay?: number
  maxDelay?: number
  
  // 超时
  timeoutMs?: number
  
  // 带宽限制
  bytesPerSecond?: number
  
  // 断点
  breakOnRequest?: boolean
  breakOnResponse?: boolean
  
  // 日志
  logLevel?: 'info' | 'warn' | 'error'
  logMessage?: string
  
  // 其他
  [key: string]: unknown
}
