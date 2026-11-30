import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ArrowUpRight, CircleDot, Puzzle, Shuffle, type LucideIcon } from 'lucide-react'
import { Bridge, type MCPTool } from '@/lib/bridge'
import { toolAvailable, useMcp } from '../../lib/mcp'
import { agentSource } from '../../lib/rulesMap'
import { useElementSize } from '../../lib/useElementSize'
import { openPluginsWindow, openRulesWindow } from '../../lib/windows'
import { Panel } from '../../ui/controls'
import { cx, StatusDot } from '../../ui/primitives'
import { toPlugin } from '../plugins/model'

const TIERS: MCPTool['tier'][] = ['read', 'modify', 'network']

/** 内容区宽于此值时工具与对象左右并排。 */
const TWO_COLUMN_MIN = 1100

export function ToolsTab({ onBreakpoints }: { onBreakpoints: (id: string) => void }) {
  const { ref, width } = useElementSize()
  return (
    <div ref={ref} className={cx('grid items-start gap-4 p-4', width >= TWO_COLUMN_MIN ? 'grid-cols-2' : 'grid-cols-1')}>
      <ToolList />
      <AgentObjects onBreakpoints={onBreakpoints} />
    </div>
  )
}

function ToolList() {
  const { t } = useTranslation()
  const catalog = useMcp((s) => s.catalog)
  const config = useMcp((s) => s.config)
  const tools = catalog?.tools ?? []
  const available = tools.filter((tool) => toolAvailable(tool, config)).length
  return (
    <Panel title={t('mcp.tools.title', { available, total: tools.length })}>
      {TIERS.map((tier) => {
        const group = tools.filter((tool) => tool.tier === tier)
        if (group.length === 0) return null
        const on = toolAvailable(group[0], config)
        const state = !config?.mcpEnabled ? 'mcpOff' : tier === 'read' ? 'always' : on ? 'on' : 'off'
        return (
          <section key={tier} aria-label={t(`mcp.tools.tiers.${tier}`)}>
            <header className="flex items-center gap-2 bg-inset/60 px-4 py-1.5 text-[12px]">
              <span className="font-medium text-fg">{t(`mcp.tools.tiers.${tier}`)}</span>
              <span className="tabular-nums text-fg-faint">{group.length}</span>
              <span className={cx('ml-auto', on ? 'text-ok' : 'text-fg-faint')}>{t(`mcp.tools.${state}`)}</span>
            </header>
            <ul className="divide-y divide-line">
              {group.map((tool) => (
                <li key={tool.name} className={cx('flex items-center gap-3 px-4 py-2', !on && 'opacity-60')}>
                  <span className="w-44 shrink-0 truncate font-mono text-[12px] text-fg">{tool.name}</span>
                  <span className="min-w-0 flex-1 truncate text-[12px] text-fg-muted" title={tool.title}>
                    {t(`mcp.tools.names.${tool.name}`, { defaultValue: tool.title })}
                  </span>
                </li>
              ))}
            </ul>
          </section>
        )
      })}
    </Panel>
  )
}

interface AgentObject {
  kind: 'rule' | 'plugin' | 'breakpoint'
  id: string
  name: string
  client: string
  enabled: boolean
  expiresAt?: string
}

const KIND_ICON: Record<AgentObject['kind'], LucideIcon> = { rule: Shuffle, plugin: Puzzle, breakpoint: CircleDot }

/** 经 MCP 创建的规则、插件与断点。AI 每次改动都会递增 mcp_state 的修订号，据此重新查询。 */
function useAgentObjects(): AgentObject[] | null {
  const revision = useMcp((s) => s.status?.revision)
  const [objects, setObjects] = useState<AgentObject[] | null>(null)
  useEffect(() => {
    let alive = true
    const source = (createdBy?: string) => agentSource({ createdBy })
    Promise.all([
      Bridge.getRules().catch(() => []),
      Bridge.getPlugins().catch(() => []),
      Bridge.getBreakRules().catch(() => []),
    ]).then(([rules, plugins, breaks]) => {
      if (!alive) return
      const out: AgentObject[] = []
      for (const r of rules ?? []) {
        const client = source(r.createdBy)
        if (client) out.push({ kind: 'rule', id: r.id, name: r.name, client, enabled: r.enabled, expiresAt: r.expiresAt })
      }
      for (const m of plugins ?? []) {
        const p = toPlugin(m)
        const client = source(p.createdBy)
        if (client) out.push({ kind: 'plugin', id: p.id, name: p.name, client, enabled: p.enabled })
      }
      for (const b of breaks ?? []) {
        const client = source(b.createdBy)
        if (client) out.push({ kind: 'breakpoint', id: b.id, name: b.url, client, enabled: b.enabled, expiresAt: b.expiresAt })
      }
      setObjects(out)
    })
    return () => {
      alive = false
    }
  }, [revision])
  return objects
}

function AgentObjects({ onBreakpoints }: { onBreakpoints: (id: string) => void }) {
  const { t } = useTranslation()
  const objects = useAgentObjects()
  const open = (o: AgentObject) => {
    if (o.kind === 'rule') void openRulesWindow(o.id).catch(() => {})
    else if (o.kind === 'plugin') void openPluginsWindow(o.id).catch(() => {})
    else onBreakpoints(o.id)
  }
  return (
    <Panel title={t('mcp.objects.title', { count: objects?.length ?? 0 })} right={<span className="text-[12px] text-fg-muted">{t('mcp.objects.hint')}</span>}>
      {objects && objects.length === 0 && <div className="px-4 py-3 text-[12px] text-fg-muted">{t('mcp.objects.none')}</div>}
      {(['rule', 'plugin', 'breakpoint'] as const).map((kind) => {
        const group = objects?.filter((o) => o.kind === kind) ?? []
        if (group.length === 0) return null
        const Icon = KIND_ICON[kind]
        return (
          <section key={kind} aria-label={t(`mcp.objects.kinds.${kind}`)}>
            <header className="flex items-center gap-2 bg-inset/60 px-4 py-1.5 text-[12px]">
              <Icon className="h-3.5 w-3.5 text-fg-muted" />
              <span className="font-medium text-fg">{t(`mcp.objects.kinds.${kind}`)}</span>
              <span className="tabular-nums text-fg-faint">{group.length}</span>
            </header>
            <ul className="divide-y divide-line">
              {group.map((o) => (
                <li key={o.id}>
                  <button
                    type="button"
                    onClick={() => open(o)}
                    className="group flex w-full items-center gap-3 px-4 py-2 text-left outline-none hover:bg-hover focus-visible:shadow-focus"
                  >
                    <StatusDot tone={o.enabled ? 'ok' : 'neutral'} />
                    <span className="min-w-0 flex-1">
                      <span className="block truncate text-[13px] text-fg">{o.name || o.id}</span>
                      <span className="block truncate font-mono text-2xs text-fg-faint">
                        {[o.name === o.id ? '' : o.id, t('mcp.objects.by', { client: o.client }), o.enabled ? '' : t('mcp.objects.disabled'), o.expiresAt ? t('mcp.objects.expires', { time: new Date(o.expiresAt).toLocaleString() }) : '']
                          .filter(Boolean)
                          .join(' · ')}
                      </span>
                    </span>
                    <ArrowUpRight className="h-3.5 w-3.5 shrink-0 text-fg-faint opacity-0 group-hover:opacity-100" />
                  </button>
                </li>
              ))}
            </ul>
          </section>
        )
      })}
    </Panel>
  )
}
