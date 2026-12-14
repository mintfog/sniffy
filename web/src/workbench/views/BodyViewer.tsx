import { memo, type ReactNode, useEffect, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Check, Copy, Download, X } from 'lucide-react'
import i18n from '@/i18n'
import { Bridge, sessionBodyUrl, type SessionBody, type SessionBodyInfo } from '@/lib/bridge'
import type { ContentKind } from '../lib/types'
import { formatSize, prettyJson } from '../lib/format'
import { SegTabs } from '../ui/controls'
import { cx } from '../ui/primitives'
import { checkerStyle } from '../ui/styles'
import { usePrefs, type BodyMode } from '../prefs'
import { JsonViewer } from './JsonViewer'

/* ───────────────────────── URL 语法高亮 ───────────────────────── */

export function UrlHighlight({ url }: { url: string }) {
  const parts = useMemo(() => {
    const m = /^([a-z]+:\/\/)([^/?#]*)([^?#]*)(\?[^#]*)?(#.*)?$/i.exec(url)
    if (!m) return null
    return { scheme: m[1], host: m[2], path: m[3] || '', query: m[4] || '', hash: m[5] || '' }
  }, [url])

  if (!parts) return <span className="break-all font-mono text-[12px] text-fg">{url}</span>

  const queryNodes: ReactNode[] = []
  if (parts.query) {
    queryNodes.push(<span key="q" className="text-fg-faint">?</span>)
    const pairs = parts.query.slice(1).split('&')
    pairs.forEach((p, i) => {
      const eq = p.indexOf('=')
      if (i > 0) queryNodes.push(<span key={`amp${i}`} className="text-fg-faint">&</span>)
      if (eq >= 0) {
        queryNodes.push(<span key={`k${i}`} className="text-fg-muted">{p.slice(0, eq)}</span>)
        queryNodes.push(<span key={`e${i}`} className="text-fg-faint">=</span>)
        queryNodes.push(<span key={`v${i}`} className="text-ok">{p.slice(eq + 1)}</span>)
      } else {
        queryNodes.push(<span key={`k${i}`} className="text-fg-muted">{p}</span>)
      }
    })
  }

  return (
    <span className="break-all font-mono text-[12px] leading-relaxed">
      <span className="text-fg-faint">{parts.scheme}</span>
      <span className="text-iris">{parts.host}</span>
      <span className="text-info">{parts.path}</span>
      {queryNodes}
      {parts.hash && <span className="text-fg-faint">{parts.hash}</span>}
    </span>
  )
}

/* ───────────────────────── JSON 行内语法高亮 ───────────────────────── */

const JSON_RE = /("(?:[^"\\]|\\.)*"\s*:)|("(?:[^"\\]|\\.)*")|(-?\d+\.?\d*(?:[eE][+-]?\d+)?)|(true|false)|(null)/g

function highlightJsonLine(line: string): ReactNode[] {
  const nodes: ReactNode[] = []
  let last = 0
  let m: RegExpExecArray | null
  JSON_RE.lastIndex = 0
  let idx = 0
  while ((m = JSON_RE.exec(line)) !== null) {
    if (m.index > last) nodes.push(<span key={`p${idx}`} className="text-fg-faint">{line.slice(last, m.index)}</span>)
    if (m[1]) nodes.push(<span key={`k${idx}`} className="text-iris">{m[1]}</span>)
    else if (m[2]) nodes.push(<span key={`s${idx}`} className="text-ok">{m[2]}</span>)
    else if (m[3]) nodes.push(<span key={`n${idx}`} className="text-method-put">{m[3]}</span>)
    else if (m[4]) nodes.push(<span key={`b${idx}`} className="text-method-patch">{m[4]}</span>)
    else if (m[5]) nodes.push(<span key={`u${idx}`} className="text-fg-faint">{m[5]}</span>)
    last = m.index + m[0].length
    idx++
  }
  if (last < line.length) nodes.push(<span key={`t${idx}`} className="text-fg-muted">{line.slice(last)}</span>)
  return nodes
}

/* ───────────────────────── 行号代码块 ───────────────────────── */

interface CodeLinesProps {
  text: string
  highlight?: boolean
  wrap?: boolean
}

// 固定行号的 w-10 须与外层滚动容器的 scroll-pl-10 一致，供查找定位避开行号。行号只在不换行时 sticky：
// 换行时不会横向滚动，而每行一个 sticky 层会让页面任何一处重绘都要遍历上万个层。
// 详情面板随每批流量推送重渲染，memo 让文本没变的大正文不再逐行重建。
const CodeLines = memo(function CodeLines({ text, highlight, wrap = true }: CodeLinesProps) {
  const lines = text.replace(/\r\n/g, '\n').split('\n')
  return (
    <div className={cx('min-w-full font-mono text-[12px] leading-[1.55]', !wrap && 'w-max')}>
      {lines.map((line, i) => (
        <div key={i} className="flex hover:bg-hover">
          <span
            data-find-skip
            className={cx(
              'left-0 w-10 shrink-0 select-none border-r border-line/60 bg-inset px-2 text-right text-fg-faint tabular-nums',
              !wrap && 'sticky',
            )}
          >
            {i + 1}
          </span>
          <span
            className={cx('px-3 text-fg-muted', wrap ? 'whitespace-pre-wrap break-all' : 'whitespace-pre')}
          >
            {highlight ? highlightJsonLine(line) : line || ' '}
          </span>
        </div>
      ))}
    </div>
  )
})

/** 正文边收边发、会话里没有保存时的说明；size 为 0 表示大小未知。 */
export function BodyNotKept({ size, banner }: { size: number; banner?: boolean }) {
  const { t } = useTranslation()
  const text = size > 0 ? t('body.notKept', { size: formatSize(size) }) : t('body.notKeptNoSize')
  if (banner) return <div className="border-b border-line/60 px-3 py-1.5 text-2xs text-fg-faint">{text}</div>
  return <div className="px-3 py-6 text-center text-2xs text-fg-faint">{text}</div>
}

export function RawCode({ text, highlight, wrap }: CodeLinesProps) {
  const { t } = useTranslation()
  if (!text) return <div className="px-3 py-6 text-center text-2xs text-fg-faint">{t('body.empty')}</div>
  return (
    <div className="h-full overflow-auto scroll-pl-10">
      <CodeLines text={text} highlight={highlight} wrap={wrap} />
    </div>
  )
}

/* ───────────────────────── Hex 视图 ───────────────────────── */

function hexDumpBytes(bytes: Uint8Array): string {
  const rows: string[] = []
  for (let off = 0; off < bytes.length; off += 16) {
    const slice = bytes.slice(off, off + 16)
    const hex = Array.from(slice).map((b) => b.toString(16).padStart(2, '0')).join(' ')
    const ascii = Array.from(slice).map((b) => (b >= 32 && b < 127 ? String.fromCharCode(b) : '.')).join('')
    rows.push(`${off.toString(16).padStart(8, '0')}  ${hex.padEnd(48, ' ')}  ${ascii}`)
  }
  return rows.join('\n') || i18n.t('body.hexEmpty')
}

function hexDump(text: string): string {
  return hexDumpBytes(new TextEncoder().encode(text))
}

/* ───────────────────────── 复制按钮 ───────────────────────── */

function CopyBtn({ text }: { text: string }) {
  const { t } = useTranslation()
  const [done, setDone] = useState(false)
  return (
    <button
      type="button"
      title={t('body.copy')}
      onClick={() => navigator.clipboard?.writeText(text).then(() => { setDone(true); setTimeout(() => setDone(false), 1100) })}
      className="flex h-6 w-6 items-center justify-center rounded-control text-fg-faint transition hover:bg-hover hover:text-fg"
    >
      {done ? <Check className="h-3.5 w-3.5 text-ok" /> : <Copy className="h-3.5 w-3.5" />}
    </button>
  )
}

/* ───────────────────────── 图片预览 ───────────────────────── */

type ImgStatus = 'loading' | 'ready' | 'empty' | 'toolarge' | 'error'

/** 经 Go 侧原生保存对话框把消息体原始字节落盘；成功短暂显示对勾，写盘失败显示红叉（用户取消则静默）。 */
function SaveBodyBtn({ rowId, source, title }: { rowId: string; source: 'request' | 'response'; title?: string }) {
  const { t } = useTranslation()
  const [state, setState] = useState<'idle' | 'done' | 'fail'>('idle')
  const flash = (s: 'done' | 'fail') => {
    setState(s)
    setTimeout(() => setState('idle'), 1400)
  }
  return (
    <button
      type="button"
      title={state === 'fail' ? t('body.saveFailed') : (title ?? t('body.saveImage'))}
      onClick={() =>
        Bridge.saveSessionBody(rowId, source)
          .then((saved) => {
            if (saved) flash('done')
          })
          .catch(() => flash('fail'))
      }
      className="flex h-6 w-6 items-center justify-center rounded-control text-fg-faint transition hover:bg-hover hover:text-fg"
    >
      {state === 'done' ? (
        <Check className="h-3.5 w-3.5 text-ok" />
      ) : state === 'fail' ? (
        <X className="h-3.5 w-3.5 text-danger" />
      ) : (
        <Download className="h-3.5 w-3.5" />
      )}
    </button>
  )
}

/**
 * 图片响应预览:DTO 里二进制体被 BodyPreview 丢成空串,故按需经 bridge 拉取原始字节
 * (base64),组装 Blob URL 交 <img> 渲染;另存原始字节供 Hex 视图。fit/actual 切换缩放。
 */
function ImageBodyViewer({ rowId, source }: { rowId: string; source: 'request' | 'response' }) {
  const { t } = useTranslation()
  const [mode, setMode] = useState<'preview' | 'hex'>('preview')
  const [status, setStatus] = useState<ImgStatus>('loading')
  const [info, setInfo] = useState<SessionBody | null>(null)
  const [url, setUrl] = useState('')
  const [bytes, setBytes] = useState<Uint8Array | null>(null)
  const [dims, setDims] = useState<{ w: number; h: number } | null>(null)
  const [zoom, setZoom] = useState<'fit' | 'actual'>('fit')

  useEffect(() => {
    let alive = true
    let objectUrl = ''
    setStatus('loading')
    setInfo(null)
    setBytes(null)
    setDims(null)
    setZoom('fit')
    Bridge.getSessionBody(rowId, source)
      .then((b) => {
        if (!alive) return
        if (!b || b.size === 0) {
          setStatus('empty')
          return
        }
        setInfo(b)
        if (b.tooLarge || !b.base64) {
          setStatus('toolarge')
          return
        }
        try {
          const raw = Uint8Array.from(atob(b.base64), (c) => c.charCodeAt(0))
          objectUrl = URL.createObjectURL(new Blob([raw], { type: b.mime || 'application/octet-stream' }))
          setBytes(raw)
          setUrl(objectUrl)
          setStatus('ready')
        } catch {
          setStatus('error')
        }
      })
      .catch(() => {
        if (alive) setStatus('error')
      })
    return () => {
      alive = false
      if (objectUrl) URL.revokeObjectURL(objectUrl)
    }
  }, [rowId, source])

  const center = (node: ReactNode) => (
    <div className="flex h-full items-center justify-center px-3 py-6 text-center text-2xs text-fg-faint">{node}</div>
  )

  // 非就绪态占位文案;preview 与 hex 共用,使两种视图都如实反映加载/过大/失败/空状态。
  const placeholder =
    status === 'loading'
      ? t('body.imageLoading')
      : status === 'toolarge'
        ? t('body.imageTooLarge', { size: formatSize(info?.size ?? 0) })
        : status === 'error'
          ? t('body.imageError')
          : t('body.empty')

  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="flex items-center gap-2 border-b border-line/60 px-2 py-1.5">
        <SegTabs<'preview' | 'hex'>
          value={mode}
          onChange={setMode}
          options={[
            { key: 'preview', label: t('body.preview') },
            { key: 'hex', label: 'Hex' },
          ]}
        />
        {/* 过大或解码失败(如 webview 不支持的 TIFF)仍展示元信息与保存按钮:
            保存走 Go 侧原始字节,不依赖预览成功,也不受预览上限约束。 */}
        {info && status !== 'loading' && (
          <div className="ml-auto flex items-center gap-2 text-2xs text-fg-faint">
            <span className="font-mono">{info.mime}</span>
            {dims && <span className="tabular-nums">{dims.w}×{dims.h}</span>}
            <span className="tabular-nums">{formatSize(info.size)}</span>
            {status === 'ready' && mode === 'preview' && (
              <button
                type="button"
                onClick={() => setZoom((z) => (z === 'fit' ? 'actual' : 'fit'))}
                className="rounded-control px-1.5 py-0.5 text-fg-muted transition hover:bg-hover hover:text-fg"
              >
                {zoom === 'fit' ? t('body.zoomActual') : t('body.zoomFit')}
              </button>
            )}
            <SaveBodyBtn rowId={rowId} source={source} />
          </div>
        )}
      </div>
      <div className="min-h-0 flex-1 overflow-auto scroll-pl-10">
        {mode === 'hex' ? (
          bytes ? <CodeLines text={hexDumpBytes(bytes)} wrap={false} /> : center(placeholder)
        ) : status !== 'ready' ? (
          center(placeholder)
        ) : (
          // fit 时容器须是确定高度(h-full):min-h-full 下高度由内容决定,img 的
          // max-h-full(百分比 max-height)无法解析,超高图不会缩放。
          // actual 时按自然尺寸渲染:w-max 让容器随图收缩、min 约束保证棋盘格铺满视口;
          // img 用 mx-auto 居中——图溢出时 auto 边距归零,仍从左缘起滚动(flex 居中会令溢出区无法滚到)。
          <div
            className={zoom === 'fit' ? 'flex h-full items-center justify-center p-4' : 'w-max min-w-full min-h-full p-4'}
            style={checkerStyle}
          >
            <img
              src={url}
              alt=""
              onLoad={(e) => setDims({ w: e.currentTarget.naturalWidth, h: e.currentTarget.naturalHeight })}
              onError={() => setStatus('error')}
              className={zoom === 'fit' ? 'max-h-full max-w-full object-contain' : 'mx-auto max-w-none'}
            />
          </div>
        )}
      </div>
    </div>
  )
}

/* ───────────────────────── 音视频预览 ───────────────────────── */

/** 秒 → m:ss / h:mm:ss。format.ts 的 formatDuration 面向请求耗时（毫秒量级），此处量级不同。 */
function formatMediaClock(sec: number): string {
  if (!Number.isFinite(sec) || sec < 0) return '—'
  const s = Math.floor(sec % 60)
  const m = Math.floor(sec / 60) % 60
  const h = Math.floor(sec / 3600)
  const mm = h > 0 ? String(m).padStart(2, '0') : String(m)
  return `${h > 0 ? `${h}:` : ''}${mm}:${String(s).padStart(2, '0')}`
}

type MediaStatus = 'loading' | 'ready' | 'unavailable' | 'error'

/**
 * 音视频预览:src 直接指向 Go 侧挂在资源服务器上的 /body 路由（支持 Range，故能拖进度条），
 * 字节不经 bridge —— 媒体体走透传旁路只在磁盘上，整块 base64 化既撑内存也无法按需取段。
 *
 * WKWebView 对自定义 scheme + 媒体元素有已知限制（媒体加载不一定走 scheme handler），
 * 故播放失败时回退到 base64 → blob URL 再试一次；超过预览上限的体没有回退余地，如实提示。
 */
function MediaBodyViewer({
  rowId,
  source,
  kind,
  partial,
}: {
  rowId: string
  source: 'request' | 'response'
  kind: 'video' | 'audio'
  partial?: boolean
}) {
  const { t } = useTranslation()
  const [status, setStatus] = useState<MediaStatus>('loading')
  const [info, setInfo] = useState<SessionBodyInfo | null>(null)
  const [src, setSrc] = useState('')
  const [duration, setDuration] = useState<number | null>(null)
  const [dims, setDims] = useState<{ w: number; h: number } | null>(null)
  // 回退只做一次，且异步回来时须确认目标行没变（切行后旧请求不能污染新行的 src）。
  const target = `${rowId}|${source}`
  const targetRef = useRef(target)
  const fallbackTried = useRef(false)
  const blobUrl = useRef('')

  useEffect(() => {
    let alive = true
    targetRef.current = target
    fallbackTried.current = false
    setStatus('loading')
    setInfo(null)
    setSrc('')
    setDuration(null)
    setDims(null)
    Bridge.getSessionBodyInfo(rowId, source)
      .then((i) => {
        if (!alive) return
        if (!i || i.size === 0) {
          setStatus('unavailable')
          return
        }
        setInfo(i)
        setSrc(sessionBodyUrl(rowId, source))
        setStatus('ready')
      })
      .catch(() => {
        if (alive) setStatus('unavailable')
      })
    return () => {
      alive = false
      if (blobUrl.current) {
        URL.revokeObjectURL(blobUrl.current)
        blobUrl.current = ''
      }
    }
  }, [rowId, source, target])

  const handleError = () => {
    if (fallbackTried.current) {
      setStatus('error')
      return
    }
    fallbackTried.current = true
    Bridge.getSessionBody(rowId, source)
      .then((b) => {
        if (targetRef.current !== target) return
        if (!b?.base64) {
          setStatus('error')
          return
        }
        const raw = Uint8Array.from(atob(b.base64), (c) => c.charCodeAt(0))
        blobUrl.current = URL.createObjectURL(new Blob([raw], { type: b.mime || 'application/octet-stream' }))
        setSrc(blobUrl.current)
      })
      .catch(() => {
        if (targetRef.current === target) setStatus('error')
      })
  }

  const mediaProps = {
    src,
    controls: true,
    preload: 'metadata' as const,
    onError: handleError,
    onLoadedMetadata: (e: { currentTarget: HTMLMediaElement }) => {
      setDuration(e.currentTarget.duration)
      const v = e.currentTarget as HTMLVideoElement
      if (v.videoWidth) setDims({ w: v.videoWidth, h: v.videoHeight })
    },
  }

  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="flex items-center gap-2 border-b border-line/60 px-2 py-1.5">
        <span className="text-2xs text-fg-muted">{t('body.preview')}</span>
        {info && (
          <div className="ml-auto flex items-center gap-2 text-2xs text-fg-faint">
            <span className="font-mono">{info.mime}</span>
            {dims && <span className="tabular-nums">{dims.w}×{dims.h}</span>}
            {duration != null && <span className="tabular-nums">{formatMediaClock(duration)}</span>}
            <span className="tabular-nums">{formatSize(info.size)}</span>
            <SaveBodyBtn rowId={rowId} source={source} title={t('body.saveMedia')} />
          </div>
        )}
      </div>
      {/* 206 只是文件中的一段：多数容器缺了头就解不了码，与其让播放器静默失败，不如先说明。 */}
      {partial && status === 'ready' && (
        <div className="border-b border-line/60 bg-warn/[0.08] px-3 py-1.5 text-2xs leading-snug text-warn">
          {t('body.mediaPartial')}
        </div>
      )}
      <div className="flex min-h-0 flex-1 items-center justify-center overflow-auto p-3">
        {status === 'ready' ? (
          kind === 'video' ? (
            <video {...mediaProps} className="max-h-full max-w-full" />
          ) : (
            <audio {...mediaProps} className="w-full max-w-lg" />
          )
        ) : (
          <div className="px-3 text-center text-2xs text-fg-faint">
            {status === 'loading'
              ? t('body.mediaLoading')
              : status === 'unavailable'
                ? t('body.mediaUnavailable')
                : t('body.mediaError')}
          </div>
        )}
      </div>
    </div>
  )
}

/* ───────────────────────── BodyViewer ───────────────────────── */

// 详情面板随每批流量推送重渲染，memo 让正文没变时跳过格式化、Hex 转换与 JSON 树的重建；props 须保持为
// 原始值，否则 memo 失效。
export const BodyViewer = memo(function BodyViewer({
  body,
  kind,
  rowId,
  source = 'response',
  partial,
  loading,
}: {
  body?: string
  kind: ContentKind
  /** 二进制体(图片 / 音视频)需按需取原始字节:提供会话 id 才启用预览。 */
  rowId?: string
  source?: 'request' | 'response'
  /** 该响应是 206 分片:音视频预览据此提示「只是文件的一段」。 */
  partial?: boolean
  /** 正文还在按需取的路上(见 data/sessionBodies)。 */
  loading?: boolean
}) {
  const { t } = useTranslation()
  // 查看模式持久化于统一偏好（跨行/跨重启记忆）。非 JSON 时 Tree 不可用，
  // 则展示 Raw，但不覆盖用户偏好（下次遇到 JSON 仍回到 Tree）。
  // hook 须全部先于条件 return：同一实例的 kind 可能翻转为 image，提前 return 会改变 hook 数量。
  const stored = usePrefs((s) => s.bodyMode)
  const setPref = usePrefs((s) => s.set)
  if (kind === 'image' && rowId) return <ImageBodyViewer rowId={rowId} source={source} />
  if (loading) return <div className="px-3 py-6 text-center text-2xs text-fg-faint">{t('body.loading')}</div>
  // 有可读文本的「音视频」是 m3u8 / mpd 一类播放列表（Go 侧刻意把它们留在内存里供直接查看），
  // 播放器对它们无意义；真正的媒体体是二进制，BodyPreview 一律丢成空串。
  if ((kind === 'video' || kind === 'audio') && rowId && !body)
    return <MediaBodyViewer rowId={rowId} source={source} kind={kind} partial={partial} />
  const isJson = kind === 'json' || kind === 'form'
  const mode: BodyMode = !isJson && stored === 'tree' ? 'raw' : stored
  const setMode = (m: BodyMode) => setPref({ bodyMode: m })

  if (!body) return <div className="px-3 py-6 text-center text-2xs text-fg-faint">{t('body.empty')}</div>

  const pretty = isJson ? prettyJson(body) : body

  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="flex items-center gap-2 border-b border-line/60 px-2 py-1.5">
        <SegTabs<BodyMode>
          value={mode}
          onChange={setMode}
          options={
            isJson
              ? [
                  { key: 'tree', label: 'Tree' },
                  { key: 'raw', label: 'Raw' },
                  { key: 'hex', label: 'Hex' },
                ]
              : [
                  { key: 'raw', label: 'Raw' },
                  { key: 'hex', label: 'Hex' },
                ]
          }
        />
        <div className="ml-auto flex items-center gap-0.5">
          <CopyBtn text={pretty} />
        </div>
      </div>
      <div className="min-h-0 flex-1 overflow-auto scroll-pl-10">
        {mode === 'tree' && <JsonViewer value={body} />}
        {mode === 'raw' && <CodeLines text={pretty} highlight={isJson} />}
        {mode === 'hex' && <CodeLines text={hexDump(body)} wrap={false} />}
      </div>
    </div>
  )
})
