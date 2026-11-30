import { useCallback, useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { AlertTriangle, CheckCircle2, MinusCircle, Stethoscope, X, XCircle } from 'lucide-react'
import { Bridge, type MCPClientConfig, type MCPHandshake, type MCPStatus } from '@/lib/bridge'
import { acceptMcpStatus, errorText, refreshClientConfigs, useMcp } from '../../lib/mcp'
import { Button } from '../../ui/controls'
import { cx, LoadingSpinner } from '../../ui/primitives'

type CheckState = 'ok' | 'warn' | 'fail' | 'skip' | 'running'

interface CheckItem {
  id: 'enabled' | 'socket' | 'relay' | 'handshake' | 'http' | 'clients'
  state: CheckState
  /** 标题之外的说明：失败原因、路径或已写入的客户端。 */
  detail?: string
}

type Handshake = { state: 'running' } | { state: 'ok'; result: MCPHandshake } | { state: 'fail'; error: string } | { state: 'skip' }

const ICON = {
  ok: <CheckCircle2 className="h-4 w-4 text-ok" />,
  warn: <AlertTriangle className="h-4 w-4 text-warn" />,
  fail: <XCircle className="h-4 w-4 text-danger" />,
  skip: <MinusCircle className="h-4 w-4 text-fg-faint" />,
  running: <LoadingSpinner className="h-4 w-4" />,
}

/** 握手要中继装好、本实例的 socket 在监听：socket 被另一个实例占着时，中继连上的是那个实例。 */
function canHandshake(status: MCPStatus): boolean {
  return status.enabled && status.socket.state === 'listening' && status.relay.state !== 'missing' && !!status.relay.path
}

function buildItems(
  status: MCPStatus,
  httpEnabled: boolean,
  configs: MCPClientConfig[] | null,
  handshake: Handshake,
  clientName: (id: MCPClientConfig['id']) => string,
  separator: string,
): CheckItem[] {
  const items: CheckItem[] = [{ id: 'enabled', state: status.enabled ? 'ok' : 'fail' }]
  const { socket, relay } = status
  if (!status.enabled) items.push({ id: 'socket', state: 'skip' })
  else
    items.push({
      id: 'socket',
      state: socket.state === 'listening' ? 'ok' : socket.state === 'in_use' ? 'warn' : 'fail',
      detail: socket.error || socket.path,
    })
  items.push({
    id: 'relay',
    state: relay.state === 'missing' ? 'fail' : relay.state === 'outdated' ? 'warn' : 'ok',
    detail: relay.error || relay.path,
  })
  if (handshake.state === 'ok')
    items.push({
      id: 'handshake',
      state: 'ok',
      detail: `${handshake.result.server} ${handshake.result.version} · ${handshake.result.protocol} · ${handshake.result.millis} ms`,
    })
  else if (handshake.state === 'fail') items.push({ id: 'handshake', state: 'fail', detail: handshake.error })
  else items.push({ id: 'handshake', state: handshake.state })
  if (httpEnabled) {
    const http = status.http
    items.push({
      id: 'http',
      state: !status.enabled ? 'skip' : http?.state === 'listening' ? 'ok' : 'fail',
      detail: http?.error || http?.url,
    })
  }
  if (configs) {
    const written = configs.filter((c) => c.state === 'current')
    items.push({
      id: 'clients',
      state: written.length > 0 ? 'ok' : 'warn',
      detail: written.map((c) => clientName(c.id)).join(separator) || undefined,
    })
  }
  return items
}

/** 环境自检：逐项检查客户端照配置接入 Sniffy 的链路，再像客户端那样经中继真实握手一次。 */
export function SelfCheckDialog({ onClose }: { onClose: () => void }) {
  const { t } = useTranslation()
  const status = useMcp((s) => s.status)
  const configs = useMcp((s) => s.clientConfigs)
  const httpEnabled = useMcp((s) => s.config?.mcpHttpEnabled ?? false)
  const [handshake, setHandshake] = useState<Handshake>({ state: 'running' })
  const [runs, setRuns] = useState(0)

  const run = useCallback(() => {
    let alive = true
    setHandshake({ state: 'running' })
    void Promise.all([Bridge.getMCPStatus(), refreshClientConfigs()])
      .then(async ([fresh]) => {
        acceptMcpStatus(fresh)
        if (!canHandshake(fresh)) {
          if (alive) setHandshake({ state: 'skip' })
          return
        }
        const next: Handshake = await Bridge.checkMCPRelay().then(
          (result) => ({ state: 'ok', result }),
          (e: unknown) => ({ state: 'fail', error: errorText(e) }),
        )
        if (alive) setHandshake(next)
      })
      .catch((e: unknown) => alive && setHandshake({ state: 'fail', error: errorText(e) }))
    return () => {
      alive = false
    }
  }, [])
  useEffect(() => run(), [run, runs])

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') onClose()
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [onClose])

  const items = status ? buildItems(status, httpEnabled, configs, handshake, (id) => t(`mcp.clients.${id}`), t('mcp.check.listSeparator')) : []
  const failed = items.filter((i) => i.state === 'fail').length
  const warned = items.filter((i) => i.state === 'warn').length
  const running = handshake.state === 'running'
  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-overlay p-4" onClick={onClose} role="presentation">
      <div
        className="w-full max-w-lg overflow-hidden rounded-lg border border-line bg-popover shadow-dialog"
        onClick={(e) => e.stopPropagation()}
        role="dialog"
        aria-modal="true"
        aria-labelledby="mcp-check-title"
      >
        <header className="flex items-center gap-2 border-b border-line px-4 py-3">
          <Stethoscope className="h-4 w-4 text-accent" />
          <span id="mcp-check-title" className="text-[15px] font-semibold leading-[22px] text-fg">
            {t('mcp.check.title')}
          </span>
          <button type="button" aria-label={t('mcp.check.close')} onClick={onClose} className="ml-auto text-fg-faint hover:text-fg">
            <X className="h-4 w-4" />
          </button>
        </header>
        <ul aria-label={t('mcp.check.title')} className="divide-y divide-line">
          {items.map((item) => (
            <li key={item.id} className="flex items-start gap-3 px-4 py-2.5" data-state={item.state}>
              <span className="mt-0.5 shrink-0">{ICON[item.state]}</span>
              <span className="min-w-0 flex-1">
                <span className="block text-[13px] text-fg">{t(`mcp.check.items.${item.id}.${item.state}`)}</span>
                {item.detail && (
                  <span className={cx('block break-all font-mono text-2xs', item.state === 'fail' ? 'text-danger' : 'text-fg-faint')}>
                    {item.detail}
                  </span>
                )}
              </span>
            </li>
          ))}
        </ul>
        <footer className="flex items-center gap-2 border-t border-line px-4 py-2.5">
          <span role="status" className={cx('text-[12px]', failed ? 'text-danger' : warned ? 'text-warn' : 'text-fg-muted')}>
            {running ? t('mcp.check.running') : failed ? t('mcp.check.failed', { count: failed }) : warned ? t('mcp.check.warned', { count: warned }) : t('mcp.check.passed')}
          </span>
          <Button className="ml-auto" disabled={running} onClick={() => setRuns((n) => n + 1)}>
            {t('mcp.check.rerun')}
          </Button>
          <Button variant="primary" onClick={onClose}>
            {t('mcp.check.close')}
          </Button>
        </footer>
      </div>
    </div>
  )
}
