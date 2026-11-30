import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Check, Download, ExternalLink, RefreshCw, Unplug } from 'lucide-react'
import { Bridge, type MCPClientConfig } from '@/lib/bridge'
import { formatRelative } from '../../lib/format'
import { docsUrl, openExternal } from '../../lib/links'
import {
  acceptMcpStatus,
  countTier,
  errorText,
  refreshClientConfigs,
  updateMcpConfig,
  useMcp,
  writeClientConfig,
  type McpConfig,
} from '../../lib/mcp'
import {
  agentPrompt,
  claudeAdd,
  httpConfig,
  httpPrompt,
  installLink,
  manualConfig,
  MCP_CLIENT_TABS,
  parsePort,
  type McpClientId,
  type McpClientTab,
  wslPrompt,
} from '../../lib/mcpConfig'
import { useElementSize } from '../../lib/useElementSize'
import { Button, Panel, SegTabs, TextInput, Toggle } from '../../ui/controls'
import { cx, IconButton, StatusDot } from '../../ui/primitives'
import { CopyButton, Notice, Row, Snippet } from './shared'

/** 内容区宽于此值时分左右两栏。 */
const TWO_COLUMN_MIN = 1440

export function Overview() {
  const { ref, width } = useElementSize()
  const wide = width >= TWO_COLUMN_MIN
  // 两种布局共用同一棵组件树：窄时两栏的容器是 display: contents，面板按 order 排成一列。换成两棵树的话，
  // 宽度跨过阈值时面板会重新挂载，选中的页签、端口草稿与写入失败的提示都会丢。
  const column = wide ? 'flex min-w-0 flex-col gap-4' : 'contents'
  return (
    <div ref={ref} className="p-4">
      <SocketNotice />
      <div className={wide ? 'grid grid-cols-2 items-start gap-4' : 'flex flex-col gap-4'}>
        <div className={column}>
          <div className="order-1 min-w-0">
            <OnlineClients />
          </div>
          <div className="order-2 min-w-0">
            <ClientSetup />
          </div>
          <div className="order-4 min-w-0">
            <RelayEndpoints />
          </div>
        </div>
        <div className={column}>
          <div className="order-3 min-w-0">
            <AccessTiers />
          </div>
          <div className="order-5 min-w-0">
            <QuickStart />
          </div>
        </div>
      </div>
    </div>
  )
}

/** MCP 关着，或 socket 没在监听时说明原因；中继靠 socket 连接。 */
function SocketNotice() {
  const { t } = useTranslation()
  const status = useMcp((s) => s.status)
  if (!status) return null
  let text: string | null = null
  let tone: 'warn' | 'danger' | 'muted' = 'warn'
  if (!status.enabled) {
    text = t('mcp.notice.off')
    tone = 'muted'
  } else if (status.socket.state === 'in_use' || status.socket.state === 'failed') {
    text = t(`mcp.notice.${status.socket.state}`)
  }
  if (!text) return null
  return (
    <div className="mb-4 rounded-wb border border-line bg-surface">
      <Notice tone={tone}>
        {text}
        {status.enabled && status.socket.error && (
          <span className="block font-mono text-2xs text-fg-faint">{status.socket.error}</span>
        )}
      </Notice>
    </div>
  )
}

/* ───────────────────────── 在线客户端 ───────────────────────── */

/** 只列 socket 上的会话，HTTP 是无状态的，没有长连的会话。 */
function OnlineClients() {
  const { t } = useTranslation()
  const clients = useMcp((s) => s.status?.clients ?? [])
  const disconnect = () => {
    Bridge.disconnectMCPClients()
      .then(acceptMcpStatus)
      .catch(() => {})
  }
  return (
    <Panel
      title={t('mcp.online.title', { count: clients.length })}
      right={
        <Button size="sm" icon={<Unplug className="h-3.5 w-3.5" />} disabled={clients.length === 0} onClick={disconnect}>
          {t('mcp.online.disconnectAll')}
        </Button>
      }
    >
      {clients.length > 0 ? (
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
      ) : (
        <Notice tone="muted">
          {t('mcp.online.none')}
          <span className="block text-2xs text-fg-faint">{t('mcp.online.hint')}</span>
        </Notice>
      )}
    </Panel>
  )
}

/* ───────────────────────── 接入客户端 ───────────────────────── */

/** 默认打开第一个装了但还没写入的客户端，都写入了就打开第一个装了的。 */
function defaultTab(configs: MCPClientConfig[] | null): McpClientTab {
  const found = configs?.filter((c) => c.state !== 'absent') ?? []
  return (found.find((c) => c.state !== 'current') ?? found[0])?.id ?? 'claudeCode'
}

/** manual 由用户自己写入或粘贴配置，agent 把提示词交给 AI 助手让它来改。 */
type SetupMode = 'manual' | 'agent'

function ModeSwitch({ mode, onChange }: { mode: SetupMode; onChange: (m: SetupMode) => void }) {
  const { t } = useTranslation()
  return (
    <div className="flex items-center gap-2 text-[12px] text-fg-muted" role="group" aria-label={t('mcp.setup.modeLabel')}>
      {t('mcp.setup.modeLabel')}
      <SegTabs
        value={mode}
        onChange={onChange}
        options={[
          { key: 'manual', label: t('mcp.setup.mode.manual') },
          { key: 'agent', label: t('mcp.setup.mode.agent') },
        ]}
      />
    </div>
  )
}

function ClientSetup() {
  const { t } = useTranslation()
  const configs = useMcp((s) => s.clientConfigs)
  const [mode, setMode] = useState<SetupMode>('manual')
  const [picked, setPicked] = useState<McpClientTab | null>(null)
  const [refreshing, setRefreshing] = useState(false)
  // 检测结果到了就定下页签，之后写入或重新检测改了状态也不跳走。
  useEffect(() => {
    if (picked === null && configs) setPicked(defaultTab(configs))
  }, [configs, picked])
  const tab = picked ?? defaultTab(configs)
  const refresh = () => {
    setRefreshing(true)
    void refreshClientConfigs().finally(() => setRefreshing(false))
  }
  return (
    <Panel
      title={t('mcp.setup.title')}
      right={
        <span className="flex items-center gap-1 text-[12px] text-fg-muted">
          {t('mcp.setup.detect')}
          <IconButton size="sm" aria-label={t('mcp.setup.redetect')} title={t('mcp.setup.redetect')} disabled={refreshing} onClick={refresh}>
            <RefreshCw className={cx('h-3.5 w-3.5', refreshing && 'animate-spin')} />
          </IconButton>
        </span>
      }
    >
      <div role="tablist" aria-label={t('mcp.setup.title')} className="flex items-stretch overflow-x-auto px-2">
        {MCP_CLIENT_TABS.map((id, i) => {
          const configured = configs?.find((c) => c.id === id)?.state === 'current'
          return (
            <span key={id} className="flex items-center">
              {i > 0 && <span aria-hidden className="h-3 w-px bg-line" />}
              <button
                type="button"
                role="tab"
                aria-selected={tab === id}
                onClick={() => setPicked(id)}
                className={cx(
                  'relative inline-flex h-10 items-center gap-1.5 whitespace-nowrap px-3 text-[13px] outline-none transition-colors focus-visible:shadow-focus',
                  tab === id ? 'font-medium text-fg' : 'text-fg-muted hover:text-fg',
                )}
              >
                {t(`mcp.clients.${id}`)}
                {configured && <span className="h-1.5 w-1.5 rounded-full bg-ok" aria-label={t('mcp.setup.configured')} />}
                {tab === id && <span aria-hidden className="absolute inset-x-2 bottom-0 h-[2px] rounded-full bg-accent" />}
              </button>
            </span>
          )
        })}
      </div>
      <div role="tabpanel" className="px-4 py-3">
        {tab === 'other' ? (
          <OtherSetup mode={mode} onMode={setMode} />
        ) : (
          <ClientGuide key={tab} id={tab} mode={mode} onMode={setMode} />
        )}
      </div>
    </Panel>
  )
}

const STATE_TONE = {
  absent: 'neutral',
  missing: 'warn',
  current: 'ok',
  differs: 'warn',
  unreadable: 'danger',
} as const

function ClientGuide({ id, mode, onMode }: { id: McpClientId; mode: SetupMode; onMode: (m: SetupMode) => void }) {
  const { t } = useTranslation()
  const relay = useMcp((s) => s.status?.relay)
  const config = useMcp((s) => s.clientConfigs?.find((c) => c.id === id))
  const detected = useMcp((s) => s.clientConfigs !== null)
  const [writing, setWriting] = useState(false)
  const [error, setError] = useState('')
  if (!relay) return null
  const client = t(`mcp.clients.${id}`)
  const relayReady = relay.state !== 'missing' && !!relay.path
  const write = () => {
    setWriting(true)
    setError('')
    writeClientConfig(id)
      .catch((e: unknown) => setError(errorText(e)))
      .finally(() => setWriting(false))
  }
  const link = relayReady ? installLink(id, relay.path!) : undefined
  // claude mcp add 不能覆盖同名的服务，已有指向别处的 sniffy 时不一键写入，给出先删再加的两条命令。
  const replacing = id === 'claudeCode' && config?.state === 'differs'
  const manual = relayReady ? manualConfig(id, relay.path!, replacing) : undefined
  const canWrite = relayReady && !!config?.writable && config.state !== 'current'
  const path = config?.path ?? ''
  return (
    <div className="flex flex-col gap-3">
      <div className="flex items-center gap-2 text-[13px] text-fg">
        {config ? (
          <>
            <StatusDot tone={STATE_TONE[config.state]} />
            <span className="min-w-0 break-all">{t(`mcp.setup.state.${config.state}`, { client, path })}</span>
          </>
        ) : (
          <span className="text-fg-muted">{detected ? t('mcp.setup.detectFailed') : t('mcp.setup.detecting')}</span>
        )}
      </div>
      {config?.error && <div className="break-all font-mono text-2xs text-fg-faint">{config.error}</div>}

      <div className="flex flex-wrap items-center gap-2">
        {canWrite && (
          <Button variant="primary" disabled={writing} onClick={write}>
            {writing ? t('mcp.setup.writing') : config.state === 'differs' ? t('mcp.setup.rewrite') : t('mcp.setup.write')}
          </Button>
        )}
        {link && (
          <Button icon={<ExternalLink className="h-3.5 w-3.5" />} onClick={() => openExternal(link)}>
            {t('mcp.setup.openLink')}
          </Button>
        )}
        {relayReady ? (
          <span className="flex items-center gap-1 text-[12px] text-fg-muted">
            <Check className="h-3.5 w-3.5 text-ok" />
            {t('mcp.setup.relayReady')}
          </span>
        ) : (
          <RelayInstallButton />
        )}
      </div>
      {config?.method === 'cli' && relayReady && config.state !== 'absent' && (
        <div className="break-all text-2xs text-fg-faint">
          {config.cli ? t('mcp.setup.cliFound', { cli: config.cli }) : t('mcp.setup.cliMissing', { cli: id === 'codex' ? 'codex' : 'claude' })}
        </div>
      )}
      {error && <div role="alert" className="whitespace-pre-wrap break-words text-[12px] text-danger">{error}</div>}

      {manual && <ModeSwitch mode={mode} onChange={onMode} />}
      {manual && mode === 'agent' ? (
        <div className="flex flex-col gap-2 text-[13px] leading-5 text-fg">
          {t('mcp.setup.agentHint')}
          <Snippet prose text={agentPrompt(t, id, relay.path!, config?.path)} label={t('mcp.setup.copyPrompt', { client })} />
        </div>
      ) : manual ? (
        <ol className="flex list-decimal flex-col gap-2 pl-5 text-[13px] leading-5 text-fg">
          <li>
            {t(replacing ? 'mcp.setup.step.replaceManual' : `mcp.setup.step.${manual.kind}${canWrite ? '' : 'Manual'}`, { path })}
            <div className="mt-2">
              <Snippet text={manual.text} label={t('mcp.setup.copyConfig', { client })} />
            </div>
          </li>
          <li>{t(`mcp.setup.finish.${id}`)}</li>
        </ol>
      ) : (
        <div className="text-[12px] text-fg-muted">{t('mcp.setup.needRelay')}</div>
      )}
    </div>
  )
}

/** WSL 里的客户端经 interop 运行 Windows 侧的中继；只支持 HTTP 的客户端连本机端点。 */
function OtherSetup({ mode, onMode }: { mode: SetupMode; onMode: (m: SetupMode) => void }) {
  const { t } = useTranslation()
  const relay = useMcp((s) => s.status?.relay)
  const http = useMcp((s) => s.status?.http)
  const wsl = relay && relay.state !== 'missing' ? relay.wslPath : undefined
  const url = http?.state === 'listening' ? http.url : undefined
  const agent = mode === 'agent'
  return (
    <div className="flex flex-col gap-4">
      {(wsl || url) && <ModeSwitch mode={mode} onChange={onMode} />}
      <section className="flex flex-col gap-2">
        <div className="text-[13px] font-medium text-fg">{t('mcp.setup.wsl')}</div>
        <div className="text-[12px] text-fg-muted">{t('mcp.setup.wslHint')}</div>
        {wsl ? (
          agent ? (
            <Snippet prose text={wslPrompt(t, wsl)} label={t('mcp.setup.copyPrompt', { client: t('mcp.setup.wsl') })} />
          ) : (
            <Snippet text={claudeAdd(wsl)} label={t('mcp.setup.copyConfig', { client: t('mcp.setup.wsl') })} />
          )
        ) : (
          <div className="text-[12px] text-fg-faint">{relay?.wslPath ? t('mcp.setup.needRelay') : t('mcp.setup.wslOnlyWindows')}</div>
        )}
      </section>
      <section className="flex flex-col gap-2">
        <div className="text-[13px] font-medium text-fg">{t('mcp.setup.http')}</div>
        <div className="text-[12px] text-fg-muted">{t('mcp.setup.httpHint')}</div>
        {url ? (
          agent ? (
            <Snippet prose text={httpPrompt(t, url)} label={t('mcp.setup.copyPrompt', { client: t('mcp.setup.http') })} />
          ) : (
            <Snippet text={httpConfig(url)} label={t('mcp.setup.copyConfig', { client: t('mcp.setup.http') })} />
          )
        ) : (
          <div className="text-[12px] text-fg-faint">{t('mcp.setup.httpOff')}</div>
        )}
      </section>
    </div>
  )
}

/* ───────────────────────── 中继与端点 ───────────────────────── */

function useRelayInstall() {
  const [installing, setInstalling] = useState(false)
  const [error, setError] = useState('')
  const install = () => {
    setInstalling(true)
    setError('')
    Bridge.installMCPRelay()
      .then(acceptMcpStatus)
      .catch((e: unknown) => setError(errorText(e)))
      .finally(() => setInstalling(false))
  }
  return { installing, error, install }
}

function RelayInstallButton() {
  const { t } = useTranslation()
  const bundled = useMcp((s) => s.status?.relay.bundled ?? false)
  const { installing, error, install } = useRelayInstall()
  if (!bundled) return <span className="text-[12px] text-warn">{t('mcp.relay.notBundled')}</span>
  return (
    <>
      <Button icon={<Download className="h-3.5 w-3.5" />} disabled={installing} onClick={install}>
        {t('mcp.relay.install')}
      </Button>
      {error && <span role="alert" className="text-[12px] text-danger">{error}</span>}
    </>
  )
}

function RelayEndpoints() {
  const { t } = useTranslation()
  const relay = useMcp((s) => s.status?.relay)
  const { installing, error, install } = useRelayInstall()
  return (
    <Panel title={t('mcp.relay.title')}>
      {relay && (
        <>
          <Row
            label={t('mcp.relay.path')}
            hint={
              <>
                {relay.path && <span className="block break-all font-mono text-[12px] text-fg">{relay.path}</span>}
                <span className="block">
                  {relay.bundled ? t(`mcp.relay.states.${relay.state}`) : t('mcp.relay.notBundled')}
                </span>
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
        </>
      )}
      <HttpEndpoint />
    </Panel>
  )
}

/** 本机 HTTP 端点：开关、端口、URL 与 token。端口失焦或回车时保存。 */
function HttpEndpoint() {
  const { t } = useTranslation()
  const config = useMcp((s) => s.config)
  const http = useMcp((s) => s.status?.http)
  const enabled = useMcp((s) => s.status?.enabled ?? false)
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
  const listening = http?.state === 'listening' && !!http.url
  let hint = t('mcp.http.hint')
  if (listening) hint = ''
  else if (on && !enabled) hint = t('mcp.http.needsMcp')
  return (
    <>
      <Row
        label={t('mcp.http.title')}
        hint={listening ? <span className="break-all font-mono text-[12px] text-fg">{http.url}</span> : hint}
      >
        {listening && (
          <>
            <CopyButton label={t('mcp.http.copyUrl')} text={http.url!}>
              {t('mcp.http.copyUrl')}
            </CopyButton>
            <CopyButton label={t('mcp.http.copyToken')} text={Bridge.getMCPToken}>
              {t('mcp.http.copyToken')}
            </CopyButton>
          </>
        )}
        <Toggle
          aria-label={t('mcp.http.toggle')}
          checked={on}
          disabled={!config}
          onChange={(v) => void updateMcpConfig({ mcpHttpEnabled: v }).catch(() => {})}
        />
      </Row>
      {on && (
        <Row label={t('mcp.http.port')} hint={t('mcp.http.portHint')}>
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
        </Row>
      )}
      {invalid && <Notice tone="danger">{t('mcp.http.portInvalid')}</Notice>}
      {http?.state === 'failed' && (
        <Notice tone="danger">
          {t(`mcp.http.errors.${http.errorCode ?? 'listen_failed'}`, { port: http.port })}
          {http.error && <span className="block font-mono text-2xs text-fg-faint">{http.error}</span>}
        </Notice>
      )}
    </>
  )
}

/* ───────────────────────── 权限档位 ───────────────────────── */

type AccessSwitch = Exclude<keyof McpConfig, 'mcpHttpPort' | 'mcpHttpEnabled' | 'mcpEnabled'>

function AccessToggle({ name, label, hint }: { name: AccessSwitch; label: string; hint: string }) {
  const config = useMcp((s) => s.config)
  return (
    <Row label={label} hint={hint}>
      <Toggle
        aria-label={label}
        checked={config?.[name] ?? false}
        disabled={!config}
        onChange={(v) => void updateMcpConfig({ [name]: v }).catch(() => {})}
      />
    </Row>
  )
}

/** 读取档随总开关开启，修改档与发请求档、读取凭据原文各自单独开。 */
function AccessTiers() {
  const { t } = useTranslation()
  const catalog = useMcp((s) => s.catalog)
  const withCount = (key: string, tier: 'modify' | 'network') => {
    const count = countTier(catalog, tier)
    return count === undefined ? t(key) : `${t(key)}${t('mcp.access.toolCount', { count })}`
  }
  return (
    <Panel title={t('mcp.access.title')} right={<span className="text-[12px] text-fg-muted">{t('mcp.access.readAlways')}</span>}>
      <AccessToggle name="mcpAllowModify" label={t('mcp.access.modify')} hint={withCount('mcp.access.modifyHint', 'modify')} />
      <AccessToggle name="mcpManageAll" label={t('mcp.access.manageAll')} hint={t('mcp.access.manageAllHint')} />
      <AccessToggle name="mcpAllowNetwork" label={t('mcp.access.network')} hint={withCount('mcp.access.networkHint', 'network')} />
      <AccessToggle name="mcpRevealSecrets" label={t('mcp.access.reveal')} hint={t('mcp.access.revealHint')} />
    </Panel>
  )
}

/* ───────────────────────── 上手示例与速查 ───────────────────────── */

function QuickStart() {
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
            labelWidth="w-44"
            label={
              <>
                <span className="block">{t(`mcp.quick.prompts.${p.name}.title`, { defaultValue: p.title })}</span>
                <span className="block font-mono text-2xs font-normal text-fg-faint">{p.name}</span>
              </>
            }
            hint={<span className="text-[13px] text-fg">{example}</span>}
          >
            <CopyButton label={t('mcp.quick.copyExample', { name: p.name })} text={example} />
          </Row>
        )
      })}
      <div className="flex flex-col gap-1.5 px-4 py-3 text-[12px] leading-5 text-fg-muted">
        <div>{t('mcp.quick.promptHint')}</div>
        <div>
          {t('mcp.quick.resources')}
          <code className="font-mono text-fg">sniffy://sessions/{'{id}'}</code>
          {' · '}
          <code className="font-mono text-fg">sniffy://plugins/{'{id}'}/source</code>
          <span className="block text-fg-faint">{t('mcp.quick.resourcesHint')}</span>
        </div>
        <div>{t('mcp.quick.proxy')}</div>
      </div>
    </Panel>
  )
}
