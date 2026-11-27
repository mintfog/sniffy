/** 设置页按客户端给出的一段可复制的 MCP 配置。 */
export interface McpSnippet {
  /** i18n 键 settings.mcp.clients.<id> 下的客户端名。 */
  id: 'claudeCode' | 'claudeDesktop' | 'vscode' | 'wsl' | 'http'
  text: string
}

export interface McpSnippetInput {
  /** 中继安装后的绝对路径，没安装时不给中继的配置。 */
  relayPath?: string
  /** Windows 上 WSL 里经 interop 运行中继的路径。 */
  wslPath?: string
  /** 本机 HTTP 端点的 URL，没开启时不给 HTTP 的配置。 */
  httpUrl?: string
}

/** 双引号包住路径：路径里的空格与反斜杠在 bash、PowerShell、cmd 里都原样保留。 */
const claudeAdd = (command: string) => `claude mcp add -s user sniffy -- "${command}"`

const json = (value: unknown) => JSON.stringify(value, null, 2)

/**
 * 各客户端的配置。HTTP 的 token 写成环境变量 SNIFFY_API_TOKEN 的展开，
 * 免得 token 进了可能提交进仓库的配置文件。
 */
export function mcpSnippets({ relayPath, wslPath, httpUrl }: McpSnippetInput): McpSnippet[] {
  const out: McpSnippet[] = []
  if (relayPath) {
    out.push(
      { id: 'claudeCode', text: claudeAdd(relayPath) },
      { id: 'claudeDesktop', text: json({ mcpServers: { sniffy: { command: relayPath } } }) },
      { id: 'vscode', text: json({ servers: { sniffy: { type: 'stdio', command: relayPath } } }) },
    )
    if (wslPath) out.push({ id: 'wsl', text: claudeAdd(wslPath) })
  }
  if (httpUrl) {
    out.push({
      id: 'http',
      text: json({
        mcpServers: {
          sniffy: { type: 'http', url: httpUrl, headers: { Authorization: 'Bearer ${SNIFFY_API_TOKEN}' } },
        },
      }),
    })
  }
  return out
}

/** 端口输入框的值：1–65535 的整数，否则为 null。 */
export function parsePort(value: string): number | null {
  if (!/^\d+$/.test(value.trim())) return null
  const n = Number(value)
  return n >= 1 && n <= 65535 ? n : null
}
