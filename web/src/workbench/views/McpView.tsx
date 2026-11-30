import { useState, type ReactNode } from 'react'
import { Trans, useTranslation } from 'react-i18next'
import { Plug, Stethoscope } from 'lucide-react'
import type { MCPStatus } from '@/lib/bridge'
import { toolAvailable, updateMcpConfig, useMcp, useMcpSync } from '../lib/mcp'
import type { Tone } from '../lib/types'
import { Button, Toggle } from '../ui/controls'
import { cx, StatusDot } from '../ui/primitives'
import { ActivityTab, type ActivityNav } from './mcp/ActivityTab'
import { Overview } from './mcp/Overview'
import { SelfCheckDialog } from './mcp/SelfCheckDialog'
import { ToolsTab } from './mcp/ToolsTab'

type McpTab = 'overview' | 'activity' | 'tools'

function mcpRunState(status: MCPStatus): { tone: Tone; key: string } {
  if (!status.enabled) return { tone: 'neutral', key: 'off' }
  if (status.socket.state === 'in_use') return { tone: 'warn', key: 'inUse' }
  if (status.socket.state === 'failed') return { tone: 'danger', key: 'failed' }
  return { tone: 'ok', key: 'running' }
}

/** AI 助手（MCP）页：接入与权限、AI 的修改记录、工具与 AI 创建的对象。 */
export function McpView({ nav }: { nav: ActivityNav }) {
  const { t } = useTranslation()
  useMcpSync()
  const status = useMcp((s) => s.status)
  const config = useMcp((s) => s.config)
  const activity = useMcp((s) => s.activity)
  const catalog = useMcp((s) => s.catalog)
  const [tab, setTab] = useState<McpTab>('overview')
  const [checking, setChecking] = useState(false)

  const failed = activity.filter((e) => e.result === 'error').length
  const tools = catalog?.tools ?? []
  const available = tools.filter((tool) => toolAvailable(tool, config)).length
  const counts: Record<McpTab, ReactNode> = {
    overview: null,
    activity:
      activity.length === 0 ? null : failed > 0 ? (
        <Trans
          i18nKey="mcp.tabCount.activityFailed"
          values={{ count: activity.length, failed }}
          components={{ bad: <span className="text-danger" /> }}
        />
      ) : (
        t('mcp.tabCount.activity', { count: activity.length })
      ),
    tools: tools.length ? t('mcp.tabCount.tools', { available, total: tools.length }) : null,
  }
  const run = status && mcpRunState(status)
  const enabled = config?.mcpEnabled ?? false

  return (
    <div className="flex min-h-0 flex-1 flex-col bg-base">
      <header className="flex h-12 shrink-0 items-stretch gap-6 border-b border-line bg-inset px-4">
        <div className="flex shrink-0 items-center gap-2.5">
          <Plug className="h-4 w-4 text-fg" />
          <h1 className="text-[14px] font-semibold text-fg">{t('mcp.title')}</h1>
          {run && (
            <span className="flex items-center gap-1.5 text-[12px] text-fg-muted">
              <StatusDot tone={run.tone} />
              {t(`mcp.state.${run.key}`)}
              {run.key === 'running' && ` · ${t('mcp.state.online', { count: status.clients.length })}`}
            </span>
          )}
        </div>
        <div role="tablist" aria-label={t('mcp.title')} className="flex min-w-0 items-stretch gap-1 overflow-x-auto">
          {(['overview', 'activity', 'tools'] as const).map((key) => (
            <button
              key={key}
              type="button"
              role="tab"
              aria-selected={tab === key}
              onClick={() => setTab(key)}
              className={cx(
                'relative inline-flex items-center whitespace-nowrap px-3 text-[13px] outline-none transition-colors focus-visible:shadow-focus',
                tab === key ? 'font-medium text-fg' : 'text-fg-muted hover:text-fg',
              )}
            >
              {/* 包一层行内元素：flex 子项开头的空格会被吞掉，英文的「Activity (6)」会粘在一起。 */}
              <span>
                {t(`mcp.tabs.${key}`)}
                {counts[key] && <span className="tabular-nums">{counts[key]}</span>}
              </span>
              {tab === key && <span aria-hidden className="absolute inset-x-2 bottom-0 h-[2px] rounded-full bg-accent" />}
            </button>
          ))}
        </div>
        <div className="ml-auto flex shrink-0 items-center gap-3">
          <Button size="sm" icon={<Stethoscope className="h-3.5 w-3.5" />} disabled={!status} onClick={() => setChecking(true)}>
            {t('mcp.selfCheck')}
          </Button>
          <span className="flex items-center gap-2 text-[13px] text-fg">
            <Toggle
              aria-label={t('mcp.enable')}
              checked={enabled}
              disabled={!config}
              onChange={(v) => void updateMcpConfig({ mcpEnabled: v }).catch(() => {})}
            />
            {t('mcp.enable')}
          </span>
        </div>
      </header>

      <div role="tabpanel" aria-label={t(`mcp.tabs.${tab}`)} className={cx('min-h-0 flex-1', tab === 'activity' ? 'flex flex-col' : 'overflow-auto')}>
        {tab === 'overview' ? <Overview /> : tab === 'activity' ? <ActivityTab nav={nav} /> : <ToolsTab onBreakpoints={nav.onBreakpoints} />}
      </div>

      {checking && <SelfCheckDialog onClose={() => setChecking(false)} />}
    </div>
  )
}
