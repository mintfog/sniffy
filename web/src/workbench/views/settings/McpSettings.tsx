import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Check, Copy, Download, Unplug } from 'lucide-react'
import { Bridge, type MCPActivityEntry, type MCPStatus } from '@/lib/bridge'
import { copyText } from '../../lib/clipboard'
import { formatRelative } from '../../lib/format'
import { acceptMcpStatus, updateMcpConfig, useMcp, useMcpSync, type McpConfig } from '../../lib/mcp'
import { mcpSnippets, parsePort } from '../../lib/mcpConfig'
import { Button, TextInput, Toggle } from '../../ui/controls'
import { SettingsField } from './SettingsLayout'

type McpSwitch = Exclude<keyof McpConfig, 'mcpHttpPort'>

const errorText = (e: unknown) => (e instanceof Error ? e.message : String(e))

function ConfigToggle({ name, label, hint }: { name: McpSwitch; label: string; hint: string }) {
  const config = useMcp((s) => s.config)
  return (
    <SettingsField label={label} hint={hint}>
      <Toggle
        aria-label={label}
        checked={config?.[name] ?? false}
        disabled={!config}
        onChange={(v) => void updateMcpConfig({ [name]: v }).catch(() => {})}
      />
    </SettingsField>
  )
}

/** 复制按钮：复制成功后短暂显示对勾。text 为函数时在点击时取值。 */
function CopyButton({ label, text }: { label: string; text: string | (() => Promise<string>) }) {
  const { t } = useTranslation()
  const [copied, setCopied] = useState(false)
  useEffect(() => {
    if (!copied) return
    const timer = setTimeout(() => setCopied(false), 1500)
    return () => clearTimeout(timer)
  }, [copied])
  const copy = async () => {
    const value = typeof text === 'string' ? text : await text().catch(() => '')
    if (value && (await copyText(value))) setCopied(true)
  }
  return (
    <Button
      size="sm"
      aria-label={label}
      icon={copied ? <Check className="h-3.5 w-3.5" /> : <Copy className="h-3.5 w-3.5" />}
      onClick={() => void copy()}
    >
      {copied ? t('settings.mcp.copied') : t('settings.mcp.copy')}
    </Button>
  )
}

/** 总开关与档位。读取档随总开关开启，修改档与发请求档、读取凭据原文各自单独开。 */
export function McpAccess() {
  const { t } = useTranslation()
  useMcpSync()
  const status = useMcp((s) => s.status)
  return (
    <>
      <ConfigToggle name="mcpEnabled" label={t('settings.mcp.enabled')} hint={t('settings.mcp.enabledHint')} />
      {status?.enabled && <SocketNotice socket={status.socket} />}
      <ConfigToggle name="mcpAllowModify" label={t('settings.mcp.allowModify')} hint={t('settings.mcp.allowModifyHint')} />
      <ConfigToggle name="mcpManageAll" label={t('settings.mcp.manageAll')} hint={t('settings.mcp.manageAllHint')} />
      <ConfigToggle name="mcpAllowNetwork" label={t('settings.mcp.allowNetwork')} hint={t('settings.mcp.allowNetworkHint')} />
      <ConfigToggle name="mcpRevealSecrets" label={t('settings.mcp.reveal')} hint={t('settings.mcp.revealHint')} />
    </>
  )
}

/** socket 没在监听时说明原因；中继靠 socket 连接。 */
function SocketNotice({ socket }: { socket: MCPStatus['socket'] }) {
  const { t } = useTranslation()
  if (socket.state === 'listening' || socket.state === 'off') return null
  return (
    <div role="alert" className="px-4 py-2.5 text-[12px] leading-relaxed text-warn">
      {t(`settings.mcp.socket.${socket.state}`)}
      {socket.error && <span className="block font-mono text-2xs text-fg-faint">{socket.error}</span>}
    </div>
  )
}

/** 中继的安装状态与安装按钮。 */
export function McpRelay() {
  const { t } = useTranslation()
  useMcpSync()
  const relay = useMcp((s) => s.status?.relay)
  const [installing, setInstalling] = useState(false)
  const [error, setError] = useState('')
  if (!relay) return null
  const install = () => {
    setInstalling(true)
    setError('')
    Bridge.installMCPRelay()
      .then(acceptMcpStatus)
      .catch((e: unknown) => setError(errorText(e)))
      .finally(() => setInstalling(false))
  }
  const installed = relay.state !== 'missing'
  return (
    <>
      <SettingsField
        label={t('settings.mcp.relay')}
        hint={relay.bundled ? t(`settings.mcp.relayStates.${relay.state}`) : t('settings.mcp.relayNotBundled')}
      >
        {relay.bundled && (
          <Button size="sm" icon={<Download className="h-3.5 w-3.5" />} disabled={installing} onClick={install}>
            {installed ? t('settings.mcp.reinstall') : t('settings.mcp.install')}
          </Button>
        )}
      </SettingsField>
      {relay.path && (
        <div className="px-4 py-2.5">
          <div className="settings-field-label">{t('settings.mcp.relayPath')}</div>
          <div className="mt-1 break-all font-mono text-[12px] text-fg-muted">{relay.path}</div>
        </div>
      )}
      {(error || relay.error) && (
        <div role="alert" className="px-4 py-2.5 text-[12px] leading-relaxed text-danger">
          {error || relay.error}
        </div>
      )}
    </>
  )
}

/** 本机 HTTP 端点：开关、端口、URL 与 token。端口失焦或回车时保存。 */
export function McpHttp() {
  const { t } = useTranslation()
  useMcpSync()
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
  return (
    <>
      <ConfigToggle name="mcpHttpEnabled" label={t('settings.mcp.http')} hint={t('settings.mcp.httpHint')} />
      <SettingsField label={t('settings.mcp.httpPort')} hint={t('settings.mcp.httpPortHint')}>
        <TextInput
          aria-label={t('settings.mcp.httpPort')}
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
      </SettingsField>
      {invalid && (
        <div role="alert" className="px-4 py-2 text-[12px] text-danger">
          {t('settings.mcp.httpPortInvalid')}
        </div>
      )}
      {config?.mcpHttpEnabled && !enabled && (
        <div className="px-4 py-2.5 text-[12px] text-fg-muted">{t('settings.mcp.httpNeedsMcp')}</div>
      )}
      {http?.state === 'failed' && (
        <div role="alert" className="px-4 py-2.5 text-[12px] leading-relaxed text-danger">
          {t(`settings.mcp.httpErrors.${http.errorCode ?? 'listen_failed'}`, { port: http.port })}
          {http.error && <span className="block font-mono text-2xs text-fg-faint">{http.error}</span>}
        </div>
      )}
      {http?.state === 'listening' && http.url && (
        <SettingsField label={t('settings.mcp.httpUrl')} hint={http.url}>
          <div className="flex gap-2">
            <CopyButton label={t('settings.mcp.copyUrl')} text={http.url} />
            <CopyButton label={t('settings.mcp.copyToken')} text={Bridge.getMCPToken} />
          </div>
        </SettingsField>
      )}
    </>
  )
}

/** 各客户端的配置。中继没安装时提示先安装。 */
export function McpClientConfigs() {
  const { t } = useTranslation()
  useMcpSync()
  const status = useMcp((s) => s.status)
  if (!status) return null
  const relayReady = status.relay.state !== 'missing'
  const snippets = mcpSnippets({
    relayPath: relayReady ? status.relay.path : undefined,
    wslPath: relayReady ? status.relay.wslPath : undefined,
    httpUrl: status.http?.state === 'listening' ? status.http.url : undefined,
  })
  return (
    <>
      {!relayReady && <div className="px-4 py-2.5 text-[12px] text-fg-muted">{t('settings.mcp.configsNeedRelay')}</div>}
      {snippets.map((s) => (
        <div key={s.id} className="px-4 py-2.5">
          <div className="flex items-center gap-2">
            <div className="settings-field-label min-w-0 flex-1">{t(`settings.mcp.clients.${s.id}`)}</div>
            <CopyButton label={t('settings.mcp.copyConfig', { client: t(`settings.mcp.clients.${s.id}`) })} text={s.text} />
          </div>
          <pre className="mt-1.5 overflow-x-auto whitespace-pre rounded-wb border border-line bg-inset px-2 py-1.5 font-mono text-[12px] text-fg">
            {s.text}
          </pre>
        </div>
      ))}
    </>
  )
}

/** 在线的客户端与「全部断开」。只列 socket 上的会话，HTTP 是无状态的，没有长连的会话。 */
export function McpOnlineClients() {
  const { t } = useTranslation()
  useMcpSync()
  const clients = useMcp((s) => s.status?.clients ?? [])
  const disconnect = () => {
    Bridge.disconnectMCPClients()
      .then(acceptMcpStatus)
      .catch(() => {})
  }
  return (
    <div className="settings-host-list">
      <div className="flex items-start gap-2">
        <div className="min-w-0 flex-1">
          <div className="settings-field-label">{t('settings.mcp.online')}</div>
          <div className="settings-field-hint">{t('settings.mcp.onlineHint')}</div>
        </div>
        <Button size="sm" icon={<Unplug className="h-3.5 w-3.5" />} disabled={clients.length === 0} onClick={disconnect}>
          {t('settings.mcp.disconnectAll')}
        </Button>
      </div>
      {clients.length > 0 ? (
        <ul aria-label={t('settings.mcp.online')} className="mt-2.5 max-h-72 divide-y divide-line overflow-y-auto border-y border-line">
          {clients.map((c) => (
            <li key={c.id} className="py-2">
              <div className="truncate text-[13px] text-fg">
                {c.name ? `${c.name}${c.version ? ` ${c.version}` : ''}` : t('settings.mcp.unnamed')}
              </div>
              <div className="truncate text-2xs text-fg-faint">
                {t('settings.mcp.clientLine', {
                  program: c.program || t('settings.mcp.unknownProgram'),
                  pid: c.pid,
                  active: formatRelative(Date.parse(c.lastActive)),
                })}
              </div>
            </li>
          ))}
        </ul>
      ) : (
        <div className="mt-2.5 text-[12px] text-fg-faint">{t('settings.mcp.noClients')}</div>
      )}
    </div>
  )
}

/** 最近的 MCP 修改记录，最新的在前。记录不单独推送，mcp_state 的修订号变了才重新查询。 */
export function McpActivity() {
  const { t } = useTranslation()
  useMcpSync()
  const revision = useMcp((s) => s.status?.revision)
  const [entries, setEntries] = useState<MCPActivityEntry[]>([])
  useEffect(() => {
    if (revision === undefined) return
    let alive = true
    Bridge.getMCPActivity()
      .then((list) => alive && setEntries(list ?? []))
      .catch(() => {})
    return () => {
      alive = false
    }
  }, [revision])
  return (
    <div className="settings-host-list">
      <div className="settings-field-label">{t('settings.mcp.activity')}</div>
      <div className="settings-field-hint">{t('settings.mcp.activityHint')}</div>
      {entries.length > 0 ? (
        <ul aria-label={t('settings.mcp.activity')} className="mt-2.5 max-h-72 divide-y divide-line overflow-y-auto border-y border-line">
          {entries.map((e, i) => (
            <li key={`${e.time}-${i}`} className="py-2">
              <div className="flex items-baseline gap-2 text-[13px] text-fg">
                <span className="truncate font-mono">{e.tool}</span>
                <span className={e.result === 'ok' ? 'text-2xs text-fg-faint' : 'text-2xs text-warn'}>
                  {t(`settings.mcp.activityResult.${e.result}`)}
                </span>
                <span className="ml-auto shrink-0 text-2xs text-fg-faint">{formatRelative(Date.parse(e.time))}</span>
              </div>
              <div className="truncate text-2xs text-fg-faint" title={e.args}>
                {t('settings.mcp.activityLine', {
                  client: `${e.client}${e.clientVersion ? ` ${e.clientVersion}` : ''}`,
                  transport: e.pid ? `${e.transport} · ${t('settings.mcp.pid', { pid: e.pid })}` : e.transport,
                  objects: e.objects?.join(', ') || '—',
                })}
              </div>
              {e.error && <div className="truncate text-2xs text-warn" title={e.error}>{e.error}</div>}
            </li>
          ))}
        </ul>
      ) : (
        <div className="mt-2.5 text-[12px] text-fg-faint">{t('settings.mcp.noActivity')}</div>
      )}
    </div>
  )
}
