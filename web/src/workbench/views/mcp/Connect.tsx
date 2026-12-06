import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ChevronDown, ExternalLink, RefreshCw } from 'lucide-react'
import { Bridge, type MCPClientConfig, type MCPStatus } from '@/lib/bridge'
import { openExternal } from '../../lib/links'
import { connectClient, errorText, refreshClientConfigs, selectMcpOn, updateMcpConfig, useMcp, useRelayInstall } from '../../lib/mcp'
import {
  agentPrompt,
  claudeAdd,
  httpConfig,
  httpPrompt,
  installLink,
  manualConfig,
  MCP_CLIENTS,
  parsePort,
  type McpClientId,
  type Translate,
  wslPrompt,
} from '../../lib/mcpConfig'
import { Button, Panel, TextInput, Toggle } from '../../ui/controls'
import { cx, IconButton, StatusDot } from '../../ui/primitives'
import { CopyButton, Snippet } from './shared'

const STATE_TONE = {
  absent: 'neutral',
  missing: 'neutral',
  current: 'ok',
  differs: 'warn',
  unreadable: 'danger',
} as const

const STATE_TEXT = {
  absent: 'text-fg-faint',
  missing: 'text-fg-muted',
  current: 'text-ok',
  differs: 'text-warn',
  unreadable: 'text-danger',
} as const

type Expanded = McpClientId | 'other' | null

/** intro 表示还没接入过任何客户端：换用引导标题并给出说明。 */
export function ClientList({ intro }: { intro: boolean }) {
  const { t } = useTranslation()
  const relay = useMcp((s) => s.status?.relay)
  const [expanded, setExpanded] = useState<Expanded>(null)
  const [refreshing, setRefreshing] = useState(false)
  const toggle = (key: Exclude<Expanded, null>) => setExpanded((cur) => (cur === key ? null : key))
  const refresh = () => {
    setRefreshing(true)
    void refreshClientConfigs().finally(() => setRefreshing(false))
  }
  return (
    <Panel
      title={intro ? t('mcp.setup.titleFirst') : t('mcp.setup.title')}
      right={
        <IconButton size="sm" aria-label={t('mcp.setup.redetect')} title={t('mcp.setup.redetect')} disabled={refreshing} onClick={refresh}>
          <RefreshCw className={cx('h-3.5 w-3.5', refreshing && 'animate-spin')} />
        </IconButton>
      }
    >
      {intro && <p className="px-4 py-3 text-[13px] leading-5 text-fg-muted">{t('mcp.setup.intro')}</p>}
      {relay && !relay.bundled && relay.state === 'missing' && (
        <p className="px-4 py-2.5 text-[12px] text-warn">{t('mcp.relay.notBundled')}</p>
      )}
      {MCP_CLIENTS.map((id) => (
        <ClientRow key={id} id={id} expanded={expanded === id} onToggle={() => toggle(id)} />
      ))}
      <OtherRow expanded={expanded === 'other'} onToggle={() => toggle('other')} />
    </Panel>
  )
}

function ExpandButton({ expanded, label, onClick }: { expanded: boolean; label: string; onClick: () => void }) {
  const { t } = useTranslation()
  return (
    <Button size="sm" variant="ghost" aria-label={label} aria-expanded={expanded} onClick={onClick}>
      {t('mcp.setup.manual')}
      <ChevronDown className={cx('h-3.5 w-3.5 transition-transform', expanded && 'rotate-180')} />
    </Button>
  )
}

function stateText(t: Translate, id: McpClientId, config: MCPClientConfig | undefined, detected: boolean) {
  if (!config) return detected ? t('mcp.setup.detectFailed') : t('mcp.setup.detecting')
  if (config.method === 'cli' && !config.cli && (config.state === 'missing' || config.state === 'differs'))
    return t('mcp.setup.state.noCli', { cli: id === 'codex' ? 'codex' : 'claude' })
  return t(`mcp.setup.state.${config.state}`)
}

function ClientRow({ id, expanded, onToggle }: { id: McpClientId; expanded: boolean; onToggle: () => void }) {
  const { t } = useTranslation()
  const config = useMcp((s) => s.clientConfigs?.find((c) => c.id === id))
  const detected = useMcp((s) => s.clientConfigs !== null)
  const relay = useMcp((s) => s.status?.relay)
  const [connecting, setConnecting] = useState(false)
  const [connected, setConnected] = useState(false)
  const [error, setError] = useState('')
  const client = t(`mcp.clients.${id}`)
  const relayUsable = !!relay?.path && (relay.state !== 'missing' || relay.bundled)
  const canConnect = relayUsable && !!config?.writable && (config.state === 'missing' || config.state === 'differs')
  const connect = () => {
    setConnecting(true)
    setError('')
    connectClient(id)
      .then(() => setConnected(true))
      .catch((e: unknown) => setError(errorText(e)))
      .finally(() => setConnecting(false))
  }
  return (
    <div>
      <div className="flex min-h-[48px] items-center gap-3 px-4 py-2">
        <StatusDot tone={config ? STATE_TONE[config.state] : 'neutral'} />
        <span className="w-32 shrink-0 truncate text-[13px] font-medium text-fg">{client}</span>
        <div className="min-w-0 flex-1 text-[12px] leading-4">
          <div className={config ? STATE_TEXT[config.state] : 'text-fg-muted'}>{stateText(t, id, config, detected)}</div>
          {connected && config?.state === 'current' && <div className="mt-1 text-fg">{t(`mcp.setup.finish.${id}`)}</div>}
          {error && (
            <div role="alert" className="mt-1 whitespace-pre-wrap break-words text-danger">
              {error}
            </div>
          )}
        </div>
        <div className="flex shrink-0 items-center gap-1.5">
          {canConnect && (
            <Button
              size="sm"
              variant="primary"
              aria-label={t(config.state === 'differs' ? 'mcp.setup.reconnectFor' : 'mcp.setup.connectFor', { client })}
              disabled={connecting}
              onClick={connect}
            >
              {connecting ? t('mcp.setup.connecting') : config.state === 'differs' ? t('mcp.setup.reconnect') : t('mcp.setup.connect')}
            </Button>
          )}
          <ExpandButton expanded={expanded} label={t('mcp.setup.manualFor', { client })} onClick={onToggle} />
        </div>
      </div>
      {expanded && (
        <div className="border-t border-line bg-inset/50 px-4 py-3">
          <ManualSetup id={id} config={config} />
        </div>
      )}
    </div>
  )
}

/** 手动配置要中继已在固定位置：配置里写的就是它的路径。 */
function RelayRequired() {
  const { t } = useTranslation()
  const bundled = useMcp((s) => s.status?.relay.bundled ?? false)
  const { installing, error, install } = useRelayInstall()
  if (!bundled) return <div className="text-[12px] text-warn">{t('mcp.relay.notBundled')}</div>
  return (
    <div className="flex flex-wrap items-center gap-2 text-[13px] text-fg">
      {t('mcp.setup.needRelay')}
      <Button size="sm" disabled={installing} onClick={install}>
        {t('mcp.relay.install')}
      </Button>
      {error && (
        <span role="alert" className="text-[12px] text-danger">
          {error}
        </span>
      )}
    </div>
  )
}

/** 手动配置不经「接入」，不会顺带开启 MCP：MCP 关着时配好了也连不上，就地给出开启的按钮。 */
function EnableHint() {
  const { t } = useTranslation()
  const enabled = useMcp(selectMcpOn)
  if (enabled) return null
  return (
    <div className="flex flex-wrap items-center gap-2 text-[12px] text-warn">
      {t('mcp.service.enableHint')}
      <Button size="sm" onClick={() => void updateMcpConfig({ mcpEnabled: true }).catch(() => {})}>
        {t('mcp.enable')}
      </Button>
    </div>
  )
}

/** 复制交给 AI 助手代为配置的提示词。 */
function PromptCopy({ text, client }: { text: string; client: string }) {
  const { t } = useTranslation()
  return (
    <div className="flex flex-wrap items-center gap-x-2 gap-y-1 text-[12px] text-fg-muted">
      <CopyButton label={t('mcp.setup.copyPrompt', { client })} text={text}>
        {t('mcp.setup.copyPromptShort')}
      </CopyButton>
      {t('mcp.setup.agentHint')}
    </div>
  )
}

function ManualSetup({ id, config }: { id: McpClientId; config: MCPClientConfig | undefined }) {
  const { t } = useTranslation()
  const relay = useMcp((s) => s.status?.relay)
  if (!relay) return null
  if (relay.state === 'missing' || !relay.path) return <RelayRequired />
  const client = t(`mcp.clients.${id}`)
  // claude mcp add 不能覆盖同名的服务，已有指向别处的 sniffy 时给出先删再加的两条命令。
  const replacing = id === 'claudeCode' && config?.state === 'differs'
  const manual = manualConfig(id, relay.path, replacing)
  const link = installLink(id, relay.path)
  return (
    <div className="flex flex-col gap-2 text-[13px] leading-5 text-fg">
      <div>{t(replacing ? 'mcp.setup.step.replace' : `mcp.setup.step.${manual.kind}`, { path: config?.path ?? '' })}</div>
      <Snippet text={manual.text} label={t('mcp.setup.copyConfig', { client })} />
      <div className="text-[12px] text-fg-muted">{t(`mcp.setup.finish.${id}`)}</div>
      <EnableHint />
      {config?.error && <div className="break-all font-mono text-2xs text-fg-faint">{config.error}</div>}
      <div className="flex flex-wrap items-center gap-2 pt-1">
        <PromptCopy text={agentPrompt(t, id, relay.path, config?.path)} client={client} />
        {link && (
          <Button size="sm" className="ml-auto" icon={<ExternalLink className="h-3.5 w-3.5" />} onClick={() => openExternal(link)}>
            {t('mcp.setup.openIn', { client })}
          </Button>
        )}
      </div>
    </div>
  )
}

/* ───────────────────────── 其他方式：WSL 与本机 HTTP ───────────────────────── */

const HTTP_TONE = { off: 'neutral', listening: 'ok', failed: 'danger' } as const

/** 端点没能监听时错误直接显示在这一行，不必展开才看得到。 */
function OtherState({ http, wsl }: { http: MCPStatus['http']; wsl: boolean }) {
  const { t } = useTranslation()
  if (http?.state === 'listening') return <div className="text-ok">{t('mcp.setup.httpOn')}</div>
  if (http?.state === 'failed')
    return (
      <div role="alert" className="text-danger">
        {t(`mcp.http.errors.${http.errorCode ?? 'listen_failed'}`, { port: http.port })}
        {http.error && <span className="block break-all font-mono text-2xs text-fg-faint">{http.error}</span>}
      </div>
    )
  return <div className="text-fg-muted">{wsl ? t('mcp.setup.otherHintWsl') : t('mcp.setup.otherHint')}</div>
}

function OtherRow({ expanded, onToggle }: { expanded: boolean; onToggle: () => void }) {
  const { t } = useTranslation()
  const wsl = useMcp((s) => s.status?.relay.wslPath)
  const http = useMcp((s) => s.status?.http)
  const other = t('mcp.setup.other')
  return (
    <div>
      <div className="flex min-h-[48px] items-center gap-3 px-4 py-2">
        <StatusDot tone={HTTP_TONE[http?.state ?? 'off']} />
        <span className="w-32 shrink-0 truncate text-[13px] font-medium text-fg">{other}</span>
        <div className="min-w-0 flex-1 text-[12px] leading-4">
          <OtherState http={http} wsl={!!wsl} />
        </div>
        <ExpandButton expanded={expanded} label={t('mcp.setup.manualFor', { client: other })} onClick={onToggle} />
      </div>
      {expanded && (
        <div className="flex flex-col gap-4 border-t border-line bg-inset/50 px-4 py-3">
          {wsl && <WslSetup wslPath={wsl} />}
          <HttpSetup />
        </div>
      )}
    </div>
  )
}

/** WSL2 连不到 Windows 上的 socket，WSL 里的客户端经 interop 运行 Windows 侧的中继。 */
function WslSetup({ wslPath }: { wslPath: string }) {
  const { t } = useTranslation()
  const missing = useMcp((s) => s.status?.relay.state === 'missing')
  const name = t('mcp.setup.wsl')
  return (
    <section className="flex flex-col gap-2">
      <div>
        <div className="text-[13px] font-medium text-fg">{name}</div>
        <div className="text-[12px] text-fg-muted">{t('mcp.setup.wslHint')}</div>
      </div>
      {missing ? (
        <RelayRequired />
      ) : (
        <>
          <Snippet text={claudeAdd(wslPath)} label={t('mcp.setup.copyConfig', { client: name })} />
          <EnableHint />
          <PromptCopy text={wslPrompt(t, wslPath)} client={name} />
        </>
      )}
    </section>
  )
}

/** 保存端口会立即换绑监听，所以等失焦或回车再保存，输入中途的值不提交。 */
function HttpSetup() {
  const { t } = useTranslation()
  const config = useMcp((s) => s.config)
  const http = useMcp((s) => s.status?.http)
  const saved = config?.mcpHttpPort ?? 8899
  const [draft, setDraft] = useState<string | null>(null)
  const port = draft ?? String(saved)
  const invalid = draft !== null && parsePort(draft) === null
  const commit = () => {
    const next = draft === null ? null : parsePort(draft)
    if (next === null) return
    setDraft(null)
    if (next !== saved) void updateMcpConfig({ mcpHttpPort: next }).catch(() => {})
  }
  const on = config?.mcpHttpEnabled ?? false
  const url = http?.state === 'listening' ? http.url : undefined
  const name = t('mcp.setup.httpName')
  return (
    <section className="flex flex-col gap-2">
      <div className="flex items-center gap-3">
        <div className="min-w-0 flex-1">
          <div className="text-[13px] font-medium text-fg">{t('mcp.setup.http')}</div>
          <div className="text-[12px] text-fg-muted">{t('mcp.http.hint')}</div>
        </div>
        <Toggle
          aria-label={t('mcp.http.toggle')}
          checked={on}
          disabled={!config}
          onChange={(v) => void updateMcpConfig({ mcpHttpEnabled: v }).catch(() => {})}
        />
      </div>
      {on && (
        <>
          <div className="flex flex-wrap items-center gap-2 text-[12px] text-fg-muted">
            <span className="text-[13px] text-fg">{t('mcp.http.port')}</span>
            <TextInput
              aria-label={t('mcp.http.port')}
              aria-invalid={invalid || undefined}
              type="number"
              min={1}
              max={65535}
              value={port}
              disabled={!config}
              onChange={(e) => setDraft(e.target.value)}
              onBlur={commit}
              onKeyDown={(e) => {
                if (e.key === 'Enter') commit()
              }}
              width={120}
            />
            {t('mcp.http.portHint')}
          </div>
          {invalid && (
            <div role="alert" className="text-[12px] text-danger">
              {t('mcp.http.portInvalid')}
            </div>
          )}
          <EnableHint />
        </>
      )}
      {url && (
        <>
          <div className="flex flex-wrap items-center gap-2">
            <span className="break-all font-mono text-[12px] text-fg">{url}</span>
            <CopyButton label={t('mcp.http.copyUrl')} text={url}>
              {t('mcp.http.copyUrl')}
            </CopyButton>
            <CopyButton label={t('mcp.http.copyToken')} text={Bridge.getMCPToken}>
              {t('mcp.http.copyToken')}
            </CopyButton>
          </div>
          <div className="text-[12px] text-fg-muted">{t('mcp.setup.httpHint')}</div>
          <Snippet text={httpConfig(url)} label={t('mcp.setup.copyConfig', { client: name })} />
          <PromptCopy text={httpPrompt(t, url)} client={name} />
        </>
      )}
    </section>
  )
}
