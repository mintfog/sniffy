import i18n from '@/i18n'
import { decodeHeaderValue } from '@/lib/headerBytes'
import type { HttpSession, WebSocketSession } from '@/types'
import type { ContentKind, Tone, TrafficRow } from './types'

/* ───────────────────────── 格式化 ───────────────────────── */

export function formatDuration(ms?: number): string {
  if (ms == null) return '—'
  if (ms < 1) return '<1ms'
  if (ms < 1000) return `${Math.round(ms)}ms`
  if (ms < 60_000) return `${(ms / 1000).toFixed(2)}s`
  return `${(ms / 60_000).toFixed(1)}m`
}

export function formatSize(bytes?: number): string {
  if (bytes == null) return '—'
  if (bytes < 1024) return `${bytes}B`
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)}K`
  if (bytes < 1024 * 1024 * 1024) return `${(bytes / 1024 / 1024).toFixed(2)}M`
  return `${(bytes / 1024 / 1024 / 1024).toFixed(2)}G`
}

const pad2 = (n: number) => (n < 10 ? `0${n}` : `${n}`)
const pad3 = (n: number) => (n < 10 ? `00${n}` : n < 100 ? `0${n}` : `${n}`)

export function formatClock(epochMs?: number): string {
  if (!epochMs) return '—'
  const d = new Date(epochMs)
  return `${pad2(d.getHours())}:${pad2(d.getMinutes())}:${pad2(d.getSeconds())}.${pad3(d.getMilliseconds())}`
}

export function formatRelative(epochMs?: number, now = Date.now()): string {
  if (!epochMs) return '—'
  const s = Math.max(0, Math.round((now - epochMs) / 1000))
  if (s < 60) return i18n.t('format.relative.seconds', { count: s })
  if (s < 3600) return i18n.t('format.relative.minutes', { count: Math.floor(s / 60) })
  return i18n.t('format.relative.hours', { count: Math.floor(s / 3600) })
}

/* ───────────────────────── 内容类型 ───────────────────────── */

/**
 * bodyIsJson 表示正文是完整的 JSON 文档。头部声明 text/html、text/plain 等而正文其实是 JSON 的接口
 * 统一按 JSON 处理，使表格图标、JSON 筛选与详情 Tree 视图保持一致。
 */
export function detectContentKind(contentType: string, path = '', bodyIsJson = false): ContentKind {
  const kind = classifyContentType(contentType, path)
  if (bodyIsJson && (kind === 'html' || kind === 'text')) return 'json'
  return kind
}

function classifyContentType(contentType: string, path: string): ContentKind {
  const ct = (contentType || '').toLowerCase()
  const ext = path.split('?')[0].split('.').pop()?.toLowerCase() || ''

  if (ct.includes('application/json') || ct.includes('+json') || ext === 'json') return 'json'
  if (ct.includes('text/html') || ext === 'html' || ext === 'htm') return 'html'
  if (ct.includes('javascript') || ct.includes('ecmascript') || ['js', 'mjs', 'ts', 'tsx', 'jsx'].includes(ext)) return 'js'
  if (ct.includes('text/css') || ext === 'css' || ext === 'scss') return 'css'
  if (ct.includes('image/') || ['png', 'jpg', 'jpeg', 'gif', 'webp', 'svg', 'ico', 'avif'].includes(ext)) return 'image'
  if (ct.includes('font') || ['woff', 'woff2', 'ttf', 'otf', 'eot'].includes(ext)) return 'font'
  if (ct.includes('video/') || ['mp4', 'webm', 'mov', 'm3u8', 'ts'].includes(ext)) return 'video'
  if (ct.includes('audio/') || ['mp3', 'wav', 'ogg', 'flac'].includes(ext)) return 'audio'
  if (ct.includes('event-stream')) return 'stream'
  if (ct.includes('x-www-form-urlencoded') || ct.includes('multipart/form-data')) return 'form'
  if (ct.includes('xml') || ct.includes('text/') || ['txt', 'xml', 'md', 'csv'].includes(ext)) return 'text'
  if (ct.includes('pdf') || ['pdf', 'doc', 'docx', 'xls', 'xlsx', 'zip', 'gz'].includes(ext)) return 'doc'
  if (ct.includes('application/octet-stream') || ct.includes('protobuf') || ct.includes('grpc')) return 'binary'
  return 'other'
}

// 与 Go 侧 jsonSniffMax 一致：更长的正文不嗅探，沿用 content-type 判定。
const JSON_SNIFF_MAX = 256 * 1024

/**
 * 嗅探 body 是否为纯 JSON：先检查首尾括号，再使用 JSON.parse 确认。
 */
export function looksLikeJson(body: string): boolean {
  if (body.length > JSON_SNIFF_MAX) return false
  let i = 0
  let j = body.length - 1
  while (i <= j && body.charCodeAt(i) <= 0x20) i++
  while (j > i && body.charCodeAt(j) <= 0x20) j--
  if (j <= i) return false
  const first = body.charCodeAt(i)
  const last = body.charCodeAt(j)
  // 必须形如 {…} 或 […]
  if (!((first === 0x7b && last === 0x7d) || (first === 0x5b && last === 0x5d))) return false
  try {
    JSON.parse(body)
    return true
  } catch {
    return false
  }
}

export const contentKindLabel: Record<ContentKind, string> = {
  json: 'JSON',
  html: 'HTML',
  js: 'JS',
  css: 'CSS',
  image: 'Image',
  font: 'Font',
  video: 'Video',
  audio: 'Audio',
  text: 'Text',
  doc: 'Document',
  form: 'Form',
  stream: 'Stream',
  binary: 'Binary',
  other: 'Other',
}

// These response kinds are deliberately omitted from the session's text body
// preview. Keep the list here so the raw response view can explain why a
// non-empty response has no body text.
const binaryContentKinds: ContentKind[] = ['image', 'video', 'audio', 'font', 'doc', 'binary']

/* ───────────────────────── 语义色调 ───────────────────────── */

/** 省略请求状态时，仅按 HTTP 状态码着色。 */
export function statusTone(
  row: Partial<Pick<TrafficRow, 'state' | 'status' | 'blocked'>>
): Tone {
  if (row.blocked) return 'danger'
  if (row.state === 'pending') return 'pending'
  if (row.state === 'error') return 'danger'
  const s = row.status
  if (!s) return 'neutral'
  if (s >= 200 && s < 300) return 'ok'
  if (s >= 300 && s < 400) return 'info'
  if (s >= 400 && s < 500) return 'warn'
  if (s >= 500) return 'danger'
  return 'neutral'
}

export const toneText: Record<Tone, string> = {
  ok: 'text-ok',
  info: 'text-info',
  warn: 'text-warn',
  danger: 'text-danger',
  pending: 'text-warn',
  neutral: 'text-fg-faint',
}

export const toneDot: Record<Tone, string> = {
  ok: 'bg-ok',
  info: 'bg-info',
  warn: 'bg-warn',
  danger: 'bg-danger',
  pending: 'bg-warn',
  neutral: 'bg-fg-faint',
}

/** HTTP method → 文本色 class（method.* token） */
export function methodText(method: string): string {
  switch (method.toUpperCase()) {
    case 'GET': return 'text-method-get'
    case 'POST': return 'text-method-post'
    case 'PUT': return 'text-method-put'
    case 'DELETE': return 'text-method-delete'
    case 'PATCH': return 'text-method-patch'
    default: return 'text-method-other'
  }
}

export function statusLabel(row: Pick<TrafficRow, 'state' | 'status' | 'blocked'>): string {
  if (row.blocked) return 'BLOCKED'
  if (row.state === 'pending') return '···'
  if (row.state === 'error') return 'ERR'
  return row.status ? String(row.status) : '—'
}

/** HTTP 请求在途且无人干预。WS 的 pending 表示连接仍打开，断点暂停与阻断各有专属标识，均不算加载中。 */
export function isAwaitingResponse(row: Pick<TrafficRow, 'kind' | 'state' | 'paused' | 'blocked'>): boolean {
  return row.kind === 'http' && row.state === 'pending' && !row.paused && !row.blocked
}

/* ───────────────────────── 适配器：DTO → 行模型 ───────────────────────── */

function schemeFromUrl(url: string, fallback: string): TrafficRow['scheme'] {
  if (url.startsWith('https')) return 'https'
  if (url.startsWith('http')) return 'http'
  if (url.startsWith('wss')) return 'wss'
  if (url.startsWith('ws')) return 'ws'
  const f = (fallback || '').toLowerCase()
  if (f === 'https' || f === 'http' || f === 'ws' || f === 'wss') return f
  return 'https'
}

function headerCT(headers?: Record<string, string>): string {
  if (!headers) return ''
  return headers['content-type'] || headers['Content-Type'] || ''
}

export function toRowFromHttp(s: HttpSession, seq: number): TrafficRow {
  const url = s.request.url || ''
  const contentType = headerCT(s.response?.headers)
  const startedAt = Date.parse(s.request.timestamp) || Date.now()
  return {
    id: s.id,
    seq,
    kind: 'http',
    method: s.request.method || 'GET',
    scheme: schemeFromUrl(url, s.request.protocol),
    reqHttpVersion: s.request.httpVersion,
    resHttpVersion: s.response?.httpVersion,
    host: s.request.host || safeHost(url),
    // path 含 query:列表直接展示完整路径+参数。safePath 返回 pathname+search;
    // url 缺失时退回后端的 path。下游消费方(下载文件名、规则匹配)按需自行 split('?')。
    path: url ? safePath(url) : s.request.path || '',
    url,
    status: s.response?.status,
    statusText: s.response?.statusText,
    state: s.status,
    blocked: s.blocked,
    modified: s.modified,
    executions: s.executions,
    biz: s.biz,
    error: s.error,
    contentType,
    contentKind: detectContentKind(contentType, s.request.path || url, s.response?.jsonBody),
    durationMs: s.duration ?? s.response?.responseTime,
    sizeBytes: s.response?.size,
    clientIP: s.request.clientIP,
    process: s.processName,
    processPath: s.processPath,
    iconData: s.iconData,
    iconType: s.iconType,
    startedAt,
    reqHeaders: s.request.headers,
    resHeaders: s.response?.headers,
    reqHeadersB64: s.request.headersB64,
    resHeadersB64: s.response?.headersB64,
    reqText: s.request.textBody,
    resText: s.response?.textBody,
    reqBodyNotKept: s.request.bodyNotKept,
    reqSize: s.request.size,
  }
}

export function toRowFromWs(s: WebSocketSession, seq: number): TrafficRow {
  const url = s.url || ''
  // 后端会话状态：open（连接中，列表呈"进行中"脉冲）| closed（已结束）。
  const stateMap: Record<WebSocketSession['status'], TrafficRow['state']> = {
    open: 'pending',
    closed: 'completed',
  }
  const startedAt = Date.parse(s.startTime) || Date.now()
  const endedAt = s.endTime ? Date.parse(s.endTime) : undefined
  return {
    id: s.id,
    seq,
    kind: 'ws',
    method: 'WS',
    scheme: schemeFromUrl(url, 'wss'),
    host: safeHost(url),
    path: safePath(url),
    url,
    state: stateMap[s.status] ?? 'completed',
    contentType: 'websocket',
    contentKind: 'stream',
    sizeBytes: s.totalSize,
    durationMs: endedAt && endedAt >= startedAt ? endedAt - startedAt : undefined,
    process: s.processName,
    processPath: s.processPath,
    iconData: s.iconData,
    iconType: s.iconType,
    startedAt,
  }
}

function safeHost(url: string): string {
  try {
    return new URL(url).host
  } catch {
    return url.replace(/^[a-z]+:\/\//, '').split('/')[0] || ''
  }
}

function safePath(url: string): string {
  try {
    const u = new URL(url)
    return u.pathname + u.search
  } catch {
    const i = url.indexOf('/', url.indexOf('://') + 3)
    return i >= 0 ? url.slice(i) : '/'
  }
}

/** 安全美化 JSON；解析结果不可用时返回原文。 */
export function prettyJson(content: string): string {
  try {
    return JSON.stringify(JSON.parse(content), null, 2)
  } catch {
    return content
  }
}

/* ───────────────────────── 详情面板辅助 ───────────────────────── */

/**
 * 头部键值对。字节旁路值按 Latin-1 逐字节渲染，供原始报文、复制与 Cookie 解析共用。
 */
export function headerEntries(headers?: Record<string, string>, rawB64?: Record<string, string>): [string, string][] {
  return Object.entries(headers ?? {}).map(([k, v]) => [k, decodeHeaderValue(rawB64?.[k], v)?.latin1 ?? v])
}

/**
 * 头部页签专用：在 headerEntries 之外返回每行的 \xNN 转义串；alt[i] 表示该行具备字节视图。
 */
export function headerEntriesWithBytes(
  headers?: Record<string, string>,
  rawB64?: Record<string, string>,
): { rows: [string, string][]; alt: (string | undefined)[] } {
  const rows: [string, string][] = []
  const alt: (string | undefined)[] = []
  for (const [k, v] of Object.entries(headers ?? {})) {
    const bytes = decodeHeaderValue(rawB64?.[k], v)
    rows.push([k, bytes?.latin1 ?? v])
    alt.push(bytes?.escaped)
  }
  return { rows, alt }
}

/** 取头部值（大小写不敏感）；字节旁路值按 Latin-1 渲染 */
export function getHeader(
  headers: Record<string, string> | undefined,
  name: string,
  rawB64?: Record<string, string>,
): string | undefined {
  if (!headers) return undefined
  const lower = name.toLowerCase()
  for (const [k, v] of Object.entries(headers)) {
    if (k.toLowerCase() === lower) return decodeHeaderValue(rawB64?.[k], v)?.latin1 ?? v
  }
  return undefined
}

/** 解析 Cookie / Set-Cookie 头为 [名, 值] 列表 */
export function parseCookies(raw?: string): [string, string][] {
  if (!raw) return []
  return raw
    .split(/;\s*/)
    .filter((p) => p.includes('='))
    .map((p) => {
      const i = p.indexOf('=')
      return [p.slice(0, i).trim(), p.slice(i + 1).trim()] as [string, string]
    })
}

/** 解析 URL 查询参数为 [名, 值] 列表 */
export function parseQueryParams(url: string): [string, string][] {
  try {
    const u = new URL(url)
    return Array.from(u.searchParams.entries())
  } catch {
    const q = url.split('?')[1]
    if (!q) return []
    return q.split('&').map((p) => {
      const [k, ...rest] = p.split('=')
      return [decodeSafe(k), decodeSafe(rest.join('='))] as [string, string]
    })
  }
}

/** 解析 x-www-form-urlencoded 请求体为 [名, 值] 列表 */
export function parseFormParams(body?: string): [string, string][] {
  if (!body || !body.includes('=')) return []
  return body
    .split('&')
    .filter(Boolean)
    .map((p) => {
      const [k, ...rest] = p.split('=')
      return [decodeSafe(k), decodeSafe(rest.join('='))] as [string, string]
    })
}

function decodeSafe(s: string): string {
  try {
    return decodeURIComponent(s.replace(/\+/g, ' '))
  } catch {
    return s
  }
}

// Raw 视图按文本重建起始行、头部和正文；HTTP/2 的线上格式为二进制帧。
export function buildRawRequest(row: TrafficRow, body?: string): string {
  let raw = `${row.method} ${row.path || '/'} ${row.reqHttpVersion || 'HTTP/?'}\r\n`
  for (const [k, v] of headerEntries(row.reqHeaders, row.reqHeadersB64)) raw += `${k}: ${v}\r\n`
  raw += '\r\n'
  if (body) raw += body
  return raw
}

export function buildRawResponse(row: TrafficRow, body?: string): string {
  if (!row.status && !row.resHeaders && !body) return ''
  let raw = `${row.resHttpVersion || 'HTTP/?'} ${row.status ?? ''} ${row.statusText ?? ''}\r\n`
  for (const [k, v] of headerEntries(row.resHeaders, row.resHeadersB64)) raw += `${k}: ${v}\r\n`
  raw += '\r\n'
  if (body) raw += body
  // 二进制响应的 BodyPreview 为空，透传响应正文保存在磁盘；BodyLen 仍用于展示正文存在性。
  else if ((row.sizeBytes ?? 0) > 0 && binaryContentKinds.includes(row.contentKind)) {
    raw += i18n.t('body.rawBinary')
  }
  return raw
}
