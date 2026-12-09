/**
 * 工作台行视图模型 —— 流量表/详情面板的单一数据来源。
 * 由 HttpSession / WebSocketSession 适配而来（见 format.ts 的 toRow*），与后端 DTO 解耦。
 */

import type { BizStatus, FlowExecution } from '@/types'

export type RowKind = 'http' | 'ws'

export type RowState = 'pending' | 'completed' | 'error'

export type ContentKind =
  | 'json'
  | 'html'
  | 'js'
  | 'css'
  | 'image'
  | 'font'
  | 'video'
  | 'audio'
  | 'text'
  | 'doc'
  | 'form'
  | 'stream'
  | 'binary'
  | 'other'

/** 语义色调，映射到主题 token（ok/info/warn/danger/accent/neutral） */
export type Tone = 'ok' | 'info' | 'warn' | 'danger' | 'pending' | 'neutral'

/** 行高亮标记颜色（右键 → 高亮） */
export type MarkColor = 'red' | 'yellow' | 'green' | 'blue' | 'cyan'

export interface TrafficRow {
  id: string
  seq: number
  kind: RowKind
  method: string
  scheme: 'http' | 'https' | 'ws' | 'wss'
  /** 客户端到代理的 HTTP 版本。 */
  reqHttpVersion?: string
  /** 上游响应的 HTTP 版本；本地合成响应可缺省。 */
  resHttpVersion?: string
  host: string
  path: string
  url: string
  /** HTTP 响应状态码；pending / 无响应时为 undefined */
  status?: number
  statusText?: string
  state: RowState
  blocked?: boolean
  /** 正被断点按住等待处置。与 state 正交：它仍是一条进行中的请求，只是停在你手上。 */
  paused?: boolean
  modified?: boolean
  executions?: FlowExecution[]
  biz?: BizStatus
  /** 处理出错原因（如 TLS 握手失败），state 为 error 时可能有值 */
  error?: string
  contentType: string
  contentKind: ContentKind
  durationMs?: number
  sizeBytes?: number
  clientIP?: string
  process?: string
  processPath?: string
  iconData?: string
  iconType?: string
  /** 起始时间（epoch ms），用于排序与展示 */
  startedAt: number
  /** 完整请求/响应原始引用（详情面板用；可缺省） */
  reqHeaders?: Record<string, string>
  resHeaders?: Record<string, string>
  /**
   * 头值的稀疏字节旁路（后端 DTO 的 headersB64），值为原始字节的标准 base64。
   */
  reqHeadersB64?: Record<string, string>
  resHeadersB64?: Record<string, string>
  /** 两侧正文能否按文本展示。正文本身不在行里，详情与复制时按需取（见 data/sessionBodies）。 */
  reqText?: boolean
  resText?: boolean
  /** 请求体边收边发、会话里没有保存；reqSize 是它的字节数。 */
  reqBodyNotKept?: boolean
  reqSize?: number
}
