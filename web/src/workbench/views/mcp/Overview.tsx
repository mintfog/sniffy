import { useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { ChevronDown, ChevronRight, Download, ExternalLink, Stethoscope, Unplug } from 'lucide-react'
import { Bridge, type MCPStatus, type MCPTool } from '@/lib/bridge'
import { formatRelative } from '../../lib/format'
import { docsUrl, openExternal } from '../../lib/links'
import { acceptMcpStatus, selectMcpOn, updateMcpConfig, useMcp, useRelayInstall, type McpConfig } from '../../lib/mcp'
import type { Translate } from '../../lib/mcpConfig'
import { Button, Panel, Toggle } from '../../ui/controls'
import { cx, StatusDot } from '../../ui/primitives'
import { ClientList } from './Connect'
import { SelfCheckDialog } from './SelfCheckDialog'
import { CopyButton, Notice, Row } from './shared'

/**
 * 还没接入过任何客户端时只给出 MCP 服务与客户端列表；接入后再展开权限与示例。
 * 客户端列表在两种状态下占同一个位置，接入后它不重新挂载，刚接入那行的「重启客户端」提示得以保留。
 */
export function Overview() {
  const status = useMcp((s) => s.status)
  const configs = useMcp((s) => s.clientConfigs)
  const mcpOn = useMcp(selectMcpOn)
  const httpEnabled = useMcp((s) => s.config?.mcpHttpEnabled ?? false)
  const [checking, setChecking] = useState(false)
  // 检测结果没到时不知道该显示哪种状态，先不画，免得已接入的用户看到一闪而过的引导。
  if (!status || !configs) return null
  // WSL 里与别处手动配好的客户端检测不到，只看检测结果的话它们一断开页面就退回引导；
  // 「接入」与手动配置都要开启 MCP，所以 MCP 开着也算接入过。
  const setUp = mcpOn || httpEnabled || configs.some((c) => c.state === 'current')
  return (
    <div className="mx-auto flex w-full max-w-[1040px] flex-col gap-4 p-4">
      <ServiceCard setUp={setUp} onCheck={() => setChecking(true)} />
      <ClientList intro={!setUp} />
      {setUp && <AccessPanel />}
      {setUp && <Examples />}
      <Advanced onCheck={() => setChecking(true)} />
      {checking && <SelfCheckDialog onClose={() => setChecking(false)} />}
    </div>
  )
}

/* ───────────────────────── MCP 服务 ───────────────────────── */

/** 接入过却关着时，已接入的 AI 工具都连不上，按警告显示。 */
function serviceText(t: Translate, status: MCPStatus, enabled: boolean, setUp: boolean): { text: string; warn: boolean } {
  if (!enabled) return { text: t(setUp ? 'mcp.service.offSetUp' : 'mcp.service.offFirst'), warn: setUp }
  if (status.socket.state === 'in_use' || status.socket.state === 'failed') return { text: t(`mcp.notice.${status.socket.state}`), warn: true }
  if (status.clients.length > 0) return { text: t('mcp.service.online', { count: status.clients.length }), warn: false }
  return { text: t('mcp.service.waiting'), warn: false }
}

/** 只列 socket 上的会话：HTTP 是无状态的，没有长连的会话。 */
function ServiceCard({ setUp, onCheck }: { setUp: boolean; onCheck: () => void }) {
  const { t } = useTranslation()
  const status = useMcp((s) => s.status)
  const loaded = useMcp((s) => s.config !== null)
  const enabled = useMcp(selectMcpOn)
  if (!status) return null
  const clients = status.clients
  const { text, warn } = serviceText(t, status, enabled, setUp)
  const disconnect = () => {
    Bridge.disconnectMCPClients()
      .then(acceptMcpStatus)
      .catch(() => {})
  }
  return (
    <Panel
      title={t('mcp.service.title')}
      right={
        clients.length > 0 && (
          <Button size="sm" icon={<Unplug className="h-3.5 w-3.5" />} onClick={disconnect}>
            {t('mcp.online.disconnectAll')}
          </Button>
        )
      }
    >
      <div className="flex min-h-[52px] items-center gap-3 px-4 py-2.5">
        <Toggle
          aria-label={t('mcp.enable')}
          checked={enabled}
          disabled={!loaded}
          onChange={(v) => void updateMcpConfig({ mcpEnabled: v }).catch(() => {})}
        />
        <span className="shrink-0 text-[13px] font-medium text-fg">{t(enabled ? 'mcp.service.on' : 'mcp.service.off')}</span>
        <div role={warn ? 'alert' : undefined} className={cx('min-w-0 flex-1 text-[12px] leading-4', warn ? 'text-warn' : 'text-fg-muted')}>
          {text}
          {enabled && warn && status.socket.error && <span className="block font-mono text-2xs text-fg-faint">{status.socket.error}</span>}
        </div>
        {enabled && clients.length === 0 && !warn && (
          <Button size="sm" variant="ghost" icon={<Stethoscope className="h-3.5 w-3.5" />} onClick={onCheck}>
            {t('mcp.selfCheck')}
          </Button>
        )}
      </div>
      {clients.length > 0 && (
        <ul aria-label={t('mcp.online.list')} className="max-h-72 divide-y divide-line overflow-y-auto">
          {clients.map((c) => (
            <li key={c.id} className="flex items-center gap-3 px-4 py-2.5">
              <StatusDot tone="ok" />
              <span className="truncate font-mono text-[13px] text-fg">
                {c.name ? `${c.name}${c.version ? ` ${c.version}` : ''}` : t('mcp.online.unnamed')}
              </span>
              <span className="min-w-0 flex-1 truncate text-2xs text-fg-faint">{c.program || t('mcp.online.unknownProgram')}</span>
              <span className="shrink-0 font-mono text-[12px] text-fg-muted">
                {t('mcp.online.line', { pid: c.pid, active: formatRelative(Date.parse(c.lastActive)) })}
              </span>
            </li>
          ))}
        </ul>
      )}
    </Panel>
  )
}

/* ───────────────────────── AI 可以做什么 ───────────────────────── */

type AccessSwitch = 'mcpAllowModify' | 'mcpAllowNetwork' | 'mcpRevealSecrets'

function AccessToggle({ name, label }: { name: AccessSwitch; label: string }) {
  const value = useMcp((s) => s.config?.[name])
  const loaded = useMcp((s) => s.config !== null)
  return (
    <Toggle
      aria-label={label}
      checked={value ?? false}
      disabled={!loaded}
      onChange={(v) => void updateMcpConfig({ [name]: v } satisfies McpConfig).catch(() => {})}
    />
  )
}

/** 一档权限；带 tier 时可以展开这一档包含的工具。 */
function AccessRow({ tier, label, hint, children }: { tier?: MCPTool['tier']; label: string; hint: string; children: ReactNode }) {
  const { t } = useTranslation()
  const catalog = useMcp((s) => s.catalog)
  const [open, setOpen] = useState(false)
  const tools = tier ? (catalog?.tools.filter((tool) => tool.tier === tier) ?? []) : []
  return (
    <div>
      <Row
        label={label}
        hint={
          <>
            {hint}
            {tools.length > 0 && (
              <button
                type="button"
                aria-expanded={open}
                onClick={() => setOpen((v) => !v)}
                className="ml-2 inline-flex items-center gap-0.5 text-fg-faint outline-none hover:text-fg focus-visible:shadow-focus"
              >
                {t('mcp.access.tools', { count: tools.length })}
                <ChevronDown className={cx('h-3 w-3 transition-transform', open && 'rotate-180')} />
              </button>
            )}
          </>
        }
      >
        {children}
      </Row>
      {open && (
        <ul aria-label={t('mcp.access.toolList', { name: label })} className="flex flex-col gap-1 pb-3 pl-[192px] pr-4">
          {tools.map((tool) => (
            <li key={tool.name} className="flex items-baseline gap-3 text-[12px]">
              <span className="w-40 shrink-0 truncate font-mono text-fg">{tool.name}</span>
              <span className="min-w-0 flex-1 text-fg-muted">{t(`mcp.tools.names.${tool.name}`, { defaultValue: tool.title })}</span>
            </li>
          ))}
        </ul>
      )}
    </div>
  )
}

function AccessPanel() {
  const { t } = useTranslation()
  return (
    <Panel title={t('mcp.access.title')}>
      <AccessRow tier="read" label={t('mcp.access.read')} hint={t('mcp.access.readHint')}>
        <span className="text-[12px] text-fg-muted">{t('mcp.access.always')}</span>
      </AccessRow>
      <AccessRow tier="modify" label={t('mcp.access.modify')} hint={t('mcp.access.modifyHint')}>
        <AccessToggle name="mcpAllowModify" label={t('mcp.access.modify')} />
      </AccessRow>
      <AccessRow tier="network" label={t('mcp.access.network')} hint={t('mcp.access.networkHint')}>
        <AccessToggle name="mcpAllowNetwork" label={t('mcp.access.network')} />
      </AccessRow>
      <AccessRow label={t('mcp.access.reveal')} hint={t('mcp.access.revealHint')}>
        <AccessToggle name="mcpRevealSecrets" label={t('mcp.access.reveal')} />
      </AccessRow>
    </Panel>
  )
}

/* ───────────────────────── 试试这样问 ───────────────────────── */

function Examples() {
  const { t, i18n } = useTranslation()
  const prompts = useMcp((s) => s.catalog?.prompts ?? [])
  return (
    <Panel
      title={t('mcp.quick.title')}
      right={
        <Button
          size="sm"
          variant="ghost"
          icon={<ExternalLink className="h-3.5 w-3.5" />}
          onClick={() => openExternal(`${docsUrl(i18n.language)}mcp/`)}
        >
          {t('mcp.quick.docs')}
        </Button>
      }
    >
      {prompts.map((p) => {
        const example = t(`mcp.quick.prompts.${p.name}.example`, { defaultValue: p.description })
        return (
          <Row
            key={p.name}
            label={t(`mcp.quick.prompts.${p.name}.title`, { defaultValue: p.title })}
            hint={<span className="text-[13px] leading-5 text-fg">{example}</span>}
          >
            <CopyButton label={t('mcp.quick.copyExample', { name: p.name })} text={example} />
          </Row>
        )
      })}
    </Panel>
  )
}

/* ───────────────────────── 高级 ───────────────────────── */

function Advanced({ onCheck }: { onCheck: () => void }) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  return (
    <section className="overflow-hidden rounded-wb border border-line bg-surface">
      <button
        type="button"
        aria-expanded={open}
        onClick={() => setOpen((v) => !v)}
        className="flex h-control-lg w-full items-center gap-2 bg-inset px-3 text-left outline-none hover:bg-hover focus-visible:shadow-focus"
      >
        <ChevronRight className={cx('h-3.5 w-3.5 shrink-0 text-fg-faint transition-transform', open && 'rotate-90')} />
        <span className="text-[13px] font-medium text-fg">{t('mcp.advanced.title')}</span>
        <span className="text-[12px] text-fg-faint">{t('mcp.advanced.hint')}</span>
      </button>
      {open && (
        <div className="divide-y divide-line border-t border-line">
          <Row label={t('mcp.selfCheck')} hint={t('mcp.advanced.checkHint')}>
            <Button size="sm" icon={<Stethoscope className="h-3.5 w-3.5" />} onClick={onCheck}>
              {t('mcp.advanced.runCheck')}
            </Button>
          </Row>
          <RelayRow />
          <Row label={t('mcp.advanced.prompts')} hint={t('mcp.advanced.promptsHint')} />
          <Row
            label={t('mcp.advanced.resources')}
            hint={
              <>
                <code className="font-mono text-fg">sniffy://sessions/{'{id}'}</code>
                {' · '}
                <code className="font-mono text-fg">sniffy://plugins/{'{id}'}/source</code>
                <span className="block text-fg-faint">{t('mcp.advanced.resourcesHint')}</span>
              </>
            }
          />
          <Row label={t('mcp.advanced.proxy')} hint={t('mcp.advanced.proxyHint')} />
        </div>
      )}
    </section>
  )
}

function RelayRow() {
  const { t } = useTranslation()
  const relay = useMcp((s) => s.status?.relay)
  const { installing, error, install } = useRelayInstall()
  if (!relay) return null
  return (
    <div>
      <Row
        label={t('mcp.relay.title')}
        hint={
          <>
            {relay.path && <span className="block break-all font-mono text-[12px] text-fg">{relay.path}</span>}
            <span className="block">{relay.bundled ? t(`mcp.relay.states.${relay.state}`) : t('mcp.relay.notBundled')}</span>
          </>
        }
      >
        {relay.bundled && (
          <Button size="sm" icon={<Download className="h-3.5 w-3.5" />} disabled={installing} onClick={install}>
            {relay.state === 'missing' ? t('mcp.relay.install') : t('mcp.relay.reinstall')}
          </Button>
        )}
      </Row>
      {(error || relay.error) && <Notice tone="danger">{error || relay.error}</Notice>}
    </div>
  )
}
