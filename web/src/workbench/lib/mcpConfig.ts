import type { MCPClientConfig } from '@/lib/bridge'

export type McpClientId = MCPClientConfig['id']

/** 接入客户端的页签顺序；other 是 WSL 与 HTTP 这两种不经本机中继的接法。 */
export const MCP_CLIENT_TABS = ['claudeCode', 'cursor', 'claudeDesktop', 'vscode', 'codex', 'other'] as const

export type McpClientTab = (typeof MCP_CLIENT_TABS)[number]

/** 手动配置：command 在终端里运行，json 粘贴进配置文件。 */
export interface McpManualConfig {
  kind: 'command' | 'json'
  text: string
}

/** 双引号包住路径：路径里的空格与反斜杠在 bash、PowerShell、cmd 里都原样保留。 */
export const claudeAdd = (command: string) => `claude mcp add -s user sniffy -- "${command}"`

const codexAdd = (command: string) => `codex mcp add sniffy -- "${command}"`

/** claude mcp add 遇到同名的服务会报错，要先删；codex mcp add 原地替换。 */
const claudeRemove = 'claude mcp remove -s user sniffy'

const json = (value: unknown) => JSON.stringify(value, null, 2)

/**
 * 与一键写入写进去的内容一致，用户手动配置时照抄。replace 表示配置里已有指向别处的 sniffy，
 * Claude Code 这时要先删再加，一键写入也不提供。
 */
export function manualConfig(id: McpClientId, relay: string, replace = false): McpManualConfig {
  switch (id) {
    case 'claudeCode':
      return { kind: 'command', text: replace ? `${claudeRemove}\n${claudeAdd(relay)}` : claudeAdd(relay) }
    case 'codex':
      return { kind: 'command', text: codexAdd(relay) }
    case 'vscode':
      return { kind: 'json', text: json({ servers: { sniffy: { type: 'stdio', command: relay } } }) }
    default:
      return { kind: 'json', text: json({ mcpServers: { sniffy: { command: relay } } }) }
  }
}

function base64(text: string): string {
  let binary = ''
  for (const b of new TextEncoder().encode(text)) binary += String.fromCharCode(b)
  return btoa(binary)
}

/** 客户端自己的安装链接：打开后由客户端确认并写进它的配置。只有 Cursor 与 VS Code 支持。 */
export function installLink(id: McpClientId, relay: string): string | undefined {
  switch (id) {
    case 'cursor':
      return `cursor://anysphere.cursor-deeplink/mcp/install?name=sniffy&config=${encodeURIComponent(base64(JSON.stringify({ command: relay })))}`
    case 'vscode':
      return `vscode:mcp/install?${encodeURIComponent(JSON.stringify({ name: 'sniffy', type: 'stdio', command: relay }))}`
  }
  return undefined
}

/**
 * HTTP 端点的配置。token 写成环境变量 SNIFFY_API_TOKEN 的展开，
 * 免得 token 进了可能提交进仓库的配置文件。
 */
export function httpConfig(url: string): string {
  return json({
    mcpServers: {
      sniffy: { type: 'http', url, headers: { Authorization: 'Bearer ${SNIFFY_API_TOKEN}' } },
    },
  })
}

/** 取文案的函数，即 i18next 的 t；传进来以便这里保持与界面无关。 */
export type Translate = (key: string, options?: Record<string, unknown>) => string

/**
 * 交给 AI 助手自己配置的提示词。写明目标客户端、中继路径与要做的改动，配置内容与手动配置一致，
 * 收到它的不必是目标客户端本身：Claude Desktop 改不了自己的配置，可以交给 Claude Code 之类的编程助手。
 */
export function agentPrompt(t: Translate, id: McpClientId, relay: string, path?: string): string {
  const client = t(`mcp.clients.${id}`)
  const manual = manualConfig(id, relay)
  let step: string
  if (manual.kind === 'command')
    step =
      id === 'claudeCode'
        ? t('mcp.setup.prompt.command', { command: manual.text, remove: claudeRemove })
        : t('mcp.setup.prompt.commandReplace', { command: manual.text })
  else if (path) step = t('mcp.setup.prompt.file', { path, config: manual.text })
  else step = t('mcp.setup.prompt.fileUnknown', { client, config: manual.text })
  return [
    t('mcp.setup.prompt.intro', { client, relay }),
    step,
    t('mcp.setup.prompt.outro', { finish: t(`mcp.setup.finish.${id}`) }),
  ].join('\n\n')
}

/** 让 WSL 里的 Claude Code 经 interop 运行 Windows 侧中继的提示词。 */
export function wslPrompt(t: Translate, wslRelay: string): string {
  return [
    t('mcp.setup.prompt.wsl', { relay: wslRelay, remove: claudeRemove, command: claudeAdd(wslRelay) }),
    t('mcp.setup.prompt.outroRestart'),
  ].join('\n\n')
}

/** 只支持 HTTP 的客户端连本机端点的提示词；token 只经环境变量传入。 */
export function httpPrompt(t: Translate, url: string): string {
  return [t('mcp.setup.prompt.http', { url, config: httpConfig(url) }), t('mcp.setup.prompt.outroRestart')].join('\n\n')
}

/** 端口输入框的值：1–65535 的整数，否则为 null。 */
export function parsePort(value: string): number | null {
  if (!/^\d+$/.test(value.trim())) return null
  const n = Number(value)
  return n >= 1 && n <= 65535 ? n : null
}
