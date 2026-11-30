import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ArrowUpRight, ClipboardList, Search } from 'lucide-react'
import type { MCPActivityEntry } from '@/lib/bridge'
import { useMcp } from '../../lib/mcp'
import { openPluginsWindow, openRulesWindow } from '../../lib/windows'
import { Button } from '../../ui/controls'
import { cx, EmptyState, StatusDot } from '../../ui/primitives'

type ResultFilter = 'all' | MCPActivityEntry['result']

const FILTERS: ResultFilter[] = ['all', 'ok', 'declined', 'error']

const RESULT_TONE = { ok: 'ok', declined: 'warn', error: 'danger' } as const

const RESULT_TEXT = { ok: 'text-fg', declined: 'text-warn', error: 'text-danger' } as const

/** 修改记录里对象的去处：规则与插件开各自的窗口，断点与会话在主窗口里看。 */
export interface ActivityNav {
  /** id 是要标出的断点规则，不传时只打开断点页。 */
  onBreakpoints: (id?: string) => void
  onSession: (id: string) => void
}

type Locate = { label: string; open: () => void }

const pad2 = (n: number) => String(n).padStart(2, '0')

/** 当天的只给时分秒，更早的带上月日：记录在内存里保留到退出，可能跨天。 */
function formatTime(iso: string, now = new Date()): string {
  const d = new Date(iso)
  const clock = `${pad2(d.getHours())}:${pad2(d.getMinutes())}:${pad2(d.getSeconds())}`
  return d.toDateString() === now.toDateString() ? clock : `${pad2(d.getMonth() + 1)}-${pad2(d.getDate())} ${clock}`
}

function clientLabel(e: MCPActivityEntry) {
  return `${e.client}${e.clientVersion ? ` ${e.clientVersion}` : ''}`
}

function transportLabel(e: MCPActivityEntry) {
  return e.pid ? `${e.transport} · ${e.pid}` : e.transport
}

/** 参数是 JSON 时排版成多行，否则原样显示（部分工具的参数摘要不是 JSON）。 */
function prettyArgs(args: string): string {
  try {
    return JSON.stringify(JSON.parse(args), null, 2)
  } catch {
    return args
  }
}

function matches(e: MCPActivityEntry, q: string): boolean {
  if (!q) return true
  const hay = [e.tool, e.client, e.clientVersion, e.transport, e.pid, e.args, e.error, ...(e.objects ?? [])]
  return hay.some((v) => v !== undefined && String(v).toLowerCase().includes(q))
}

export function ActivityTab({ nav }: { nav: ActivityNav }) {
  const { t } = useTranslation()
  const entries = useMcp((s) => s.activity)
  const [filter, setFilter] = useState<ResultFilter>('all')
  const [query, setQuery] = useState('')
  const [selected, setSelected] = useState<MCPActivityEntry | null>(null)

  const counts = useMemo(() => {
    const c = { all: entries.length, ok: 0, declined: 0, error: 0 }
    for (const e of entries) c[e.result]++
    return c
  }, [entries])
  const q = query.trim().toLowerCase()
  const shown = useMemo(
    () => entries.filter((e) => (filter === 'all' || e.result === filter) && matches(e, q)),
    [entries, filter, q],
  )
  // 记录按值比较：每次查询都返回新数组，选中项靠时间、工具与参数认回来。
  const current = selected && shown.find((e) => e.time === selected.time && e.tool === selected.tool && e.args === selected.args)

  const summary = (e: MCPActivityEntry) => {
    if (e.result === 'declined') return t('mcp.activity.declinedSummary')
    if (e.result === 'error') return e.error || t('mcp.activity.result.error')
    return e.args
  }

  const locate = (e: MCPActivityEntry): Locate | null => {
    const id = e.objects?.[0]
    // 删除成功后对象已不在，没有可去的地方。
    if (!id || (e.result === 'ok' && e.tool.startsWith('delete_'))) return null
    if (e.tool.endsWith('_rule')) return { label: t('mcp.activity.locateRule', { id }), open: () => void openRulesWindow(id).catch(() => {}) }
    if (e.tool.endsWith('_plugin')) return { label: t('mcp.activity.locatePlugin', { id }), open: () => void openPluginsWindow(id).catch(() => {}) }
    if (e.tool === 'add_breakpoint' || e.tool === 'delete_breakpoint')
      return { label: t('mcp.activity.locateBreakpoint', { id }), open: () => nav.onBreakpoints(id) }
    if (e.tool === 'resolve_breakpoint' || e.tool === 'send_request')
      return { label: t('mcp.activity.locateSession', { id }), open: () => nav.onSession(id) }
    return null
  }

  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="flex shrink-0 flex-wrap items-center gap-3 px-4 py-3">
        <div role="group" aria-label={t('mcp.activity.filter')} className="flex items-center gap-1">
          {FILTERS.map((f) => (
            <button
              key={f}
              type="button"
              aria-pressed={filter === f}
              onClick={() => setFilter(f)}
              className={cx(
                'inline-flex h-control-md items-center gap-1.5 rounded-control px-3 text-[13px] outline-none transition-colors focus-visible:shadow-focus',
                filter === f ? 'bg-hover font-medium text-fg' : 'text-fg-muted hover:bg-hover hover:text-fg',
              )}
            >
              {f === 'error' && counts.error > 0 && <StatusDot tone="danger" />}
              {t(`mcp.activity.filters.${f}`)}
              <span className="tabular-nums">{counts[f]}</span>
            </button>
          ))}
        </div>
        <label className="ml-auto flex h-control-md w-80 max-w-full items-center gap-2 rounded-control border border-line px-2.5 focus-within:shadow-focus">
          <Search className="h-3.5 w-3.5 shrink-0 text-fg-faint" />
          <input
            type="search"
            spellCheck={false}
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder={t('mcp.activity.search')}
            aria-label={t('mcp.activity.search')}
            className="min-w-0 flex-1 bg-transparent text-[13px] text-fg outline-none placeholder:text-fg-faint"
          />
        </label>
      </div>

      <div className="min-h-0 flex-1 overflow-auto px-4">
        {entries.length === 0 ? (
          <EmptyState icon={<ClipboardList className="h-6 w-6" />} title={t('mcp.activity.empty')} hint={t('mcp.activity.emptyHint')} />
        ) : shown.length === 0 ? (
          <EmptyState title={t('mcp.activity.noMatch')} />
        ) : (
          <table className="w-full table-fixed border-collapse text-[13px]">
            <colgroup>
              <col className="w-24" />
              <col className="w-32" />
              <col className="w-44" />
              <col className="w-36" />
              <col className="w-40" />
              <col className="w-40" />
              <col />
            </colgroup>
            <thead className="sticky top-0 z-[1] bg-inset text-left text-[12px] font-medium text-fg-muted">
              <tr className="border-b border-line">
                {(['status', 'time', 'tool', 'client', 'transport', 'objects', 'summary'] as const).map((c) => (
                  <th key={c} className="h-9 px-3 font-medium">
                    {t(`mcp.activity.columns.${c}`)}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {shown.map((e, i) => {
                const active = current === e
                return (
                  <tr
                    key={`${e.time}-${i}`}
                    aria-selected={active}
                    onClick={() => setSelected(e)}
                    className={cx(
                      'h-9 cursor-default border-b border-line',
                      active ? 'bg-row-selected' : 'hover:bg-hover',
                    )}
                  >
                    {/* 竖条画在首格上：折叠边框的表格行不渲染 box-shadow。 */}
                    <td className={cx('px-3', active && 'wb-row-current')}>
                      <span className={cx('flex items-center gap-2', RESULT_TEXT[e.result])}>
                        <StatusDot tone={RESULT_TONE[e.result]} />
                        {t(`mcp.activity.result.${e.result}`)}
                      </span>
                    </td>
                    <td className="px-3 font-mono tabular-nums text-fg-muted">{formatTime(e.time)}</td>
                    <td className="truncate px-3 font-mono text-fg">{e.tool}</td>
                    <td className="truncate px-3 text-fg">{e.client}</td>
                    <td className="truncate px-3 font-mono text-fg-muted">{transportLabel(e)}</td>
                    <td className="truncate px-3 font-mono text-fg-muted">{e.objects?.join(', ') || '—'}</td>
                    <td className="truncate px-3 text-fg-muted" title={summary(e)}>
                      {summary(e)}
                    </td>
                  </tr>
                )
              })}
            </tbody>
          </table>
        )}
      </div>

      {current && <ActivityDetail entry={current} locate={locate(current)} />}
    </div>
  )
}

function ActivityDetail({ entry: e, locate }: { entry: MCPActivityEntry; locate: Locate | null }) {
  const { t } = useTranslation()
  return (
    <section aria-label={t('mcp.activity.detail')} className="max-h-[45%] shrink-0 overflow-auto border-t border-line bg-surface">
      <header className="flex flex-wrap items-center gap-x-3 gap-y-1 border-b border-line px-4 py-2.5">
        <span className="font-mono text-[14px] font-semibold text-fg">{e.tool}</span>
        <span className="h-3 w-px bg-line" />
        <span className={cx('text-[13px]', RESULT_TEXT[e.result])}>{t(`mcp.activity.result.${e.result}`)}</span>
        <span className="h-3 w-px bg-line" />
        <span className="font-mono text-[12px] text-fg-muted">
          {[clientLabel(e), e.transport, e.pid ? t('mcp.activity.pid', { pid: e.pid }) : '', formatTime(e.time)].filter(Boolean).join(' · ')}
        </span>
        {locate && (
          <Button size="sm" className="ml-auto" icon={<ArrowUpRight className="h-3.5 w-3.5" />} onClick={locate.open}>
            {locate.label}
          </Button>
        )}
      </header>
      <div className="flex flex-col gap-2 px-4 py-3">
        {e.result === 'error' && e.error && (
          <div className="whitespace-pre-wrap break-words text-[13px] text-danger">{t('mcp.activity.error', { error: e.error })}</div>
        )}
        {e.result === 'declined' && <div className="text-[13px] text-warn">{t('mcp.activity.declinedSummary')}</div>}
        {e.objects && e.objects.length > 1 && (
          <div className="font-mono text-[12px] text-fg-muted">{t('mcp.activity.objects', { objects: e.objects.join(', ') })}</div>
        )}
        <div className="text-[12px] text-fg-muted">{t('mcp.activity.args')}</div>
        <pre className="overflow-x-auto whitespace-pre-wrap break-all rounded-wb border border-line bg-inset px-3 py-2.5 font-mono text-[12px] leading-[18px] text-fg">
          {prettyArgs(e.args) || '—'}
        </pre>
      </div>
    </section>
  )
}
