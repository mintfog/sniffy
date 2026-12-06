import { act, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, expect, test, vi } from 'vitest'
import { bridgeName, resetWails, wails } from '@/test/wails'
import type { MCPActivityEntry, MCPCatalog, MCPClientConfig, MCPStatus } from '@/lib/bridge'
import { useMcp } from '../lib/mcp'
import { StatusBar } from '../shell/StatusBar'
import { McpView } from './McpView'
import { SettingsView } from './SettingsView'

const RELAY = '/home/kia/.sniffy/bin/sniffy-mcp'

function mcpStatus(patch: Partial<MCPStatus> = {}): MCPStatus {
  return {
    revision: 1,
    enabled: true,
    socket: { path: '/run/user/1000/sniffy/mcp.sock', state: 'listening' },
    http: { enabled: false, port: 8899, state: 'off' },
    clients: [],
    relay: { bundled: true, path: RELAY, state: 'current' },
    ...patch,
  }
}

const catalog: MCPCatalog = {
  tools: [
    { name: 'get_status', title: 'Sniffy status', tier: 'read' },
    { name: 'search_sessions', title: 'Search captured sessions', tier: 'read' },
    { name: 'save_rule', title: 'Create or change an intercept rule', tier: 'modify' },
    { name: 'delete_rule', title: 'Delete an intercept rule', tier: 'modify' },
    { name: 'send_request', title: 'Send an HTTP request', tier: 'network' },
  ],
  prompts: [{ name: 'analyze_failures', title: 'Analyze failed requests', description: 'Find the requests that failed.' }],
}

function clientConfig(id: MCPClientConfig['id'], patch: Partial<MCPClientConfig> = {}): MCPClientConfig {
  const file = id !== 'claudeCode' && id !== 'codex'
  const paths = { claudeCode: '~/.claude.json', cursor: '~/.cursor/mcp.json', claudeDesktop: '~/.config/Claude/claude_desktop_config.json', vscode: '~/.config/Code/User/mcp.json', codex: '~/.codex/config.toml' }
  return { id, path: paths[id], state: 'absent', method: file ? 'file' : 'cli', writable: false, ...patch }
}

const entry = (patch: Partial<MCPActivityEntry>): MCPActivityEntry => ({
  time: new Date().toISOString(),
  client: 'Claude Code',
  clientVersion: '2.1.0',
  transport: 'socket',
  pid: 4242,
  tool: 'save_rule',
  args: '{"name":"mock"}',
  result: 'ok',
  objects: ['rule-1'],
  ...patch,
})

let status: MCPStatus
let config: Record<string, unknown>
let configs: MCPClientConfig[]
let activity: MCPActivityEntry[]
const nav = { onSession: vi.fn() }

beforeEach(() => {
  resetWails()
  vi.stubGlobal(
    'ResizeObserver',
    class {
      observe() {}
      disconnect() {}
    },
  )
  useMcp.setState({ status: null, config: null, activity: [], catalog: null, clientConfigs: null })
  status = mcpStatus()
  config = { mcpEnabled: true, mcpHttpEnabled: false, mcpHttpPort: 8899 }
  configs = [clientConfig('claudeCode'), clientConfig('cursor'), clientConfig('claudeDesktop'), clientConfig('vscode'), clientConfig('codex')]
  activity = []
  nav.onSession.mockReset()
  wails.handlers.set('GetMCPStatus', () => status)
  wails.handlers.set('GetConfig', () => config)
  wails.handlers.set('UpdateConfig', (patch) => ({ ...config, ...(patch as object) }))
  wails.handlers.set('GetMCPCatalog', () => catalog)
  wails.handlers.set('GetMCPClientConfigs', () => configs)
  wails.handlers.set('GetMCPActivity', () => activity)
})

const calls = (method: string) => wails.call.mock.calls.filter(([name]) => name === bridgeName(method))

function emitMcpState(revision: number) {
  act(() => wails.listeners.get('mcp_state')?.forEach((l) => l({ data: { revision } })))
}

const renderPage = () => render(<McpView nav={nav} />)

/** 页签名里计数是单独的 span，jsdom 算可访问名时会在中间补空格。 */
const tabName = (text: string) => new RegExp(`^${text.replace(/[()（）/·]/g, (c) => `\\s*\\${c}`)}$`)

/** 接入过 Claude Code：页面展开权限与示例。 */
const connectedClaude = () => {
  configs[0] = clientConfig('claudeCode', { state: 'current', cli: '/usr/local/bin/claude', writable: true })
}

const callOrder = (...methods: string[]) => {
  const names = methods.map(bridgeName)
  return wails.call.mock.calls.map(([name]) => name).filter((name) => names.includes(name as string))
}

test('顶栏显示运行状态与操作记录的计数；总开关在 MCP 服务卡片里，与权限一样即时写入配置', async () => {
  const user = userEvent.setup()
  const now = new Date().toISOString()
  config = { ...config, mcpAllowModify: true }
  connectedClaude()
  activity = [entry({}), entry({ tool: 'delete_rule', result: 'error', error: 'read-only' })]
  status = mcpStatus({ clients: [{ id: 1, name: 'Cursor', version: '0.49.6', pid: 51092, connectedAt: now, lastActive: now }] })
  renderPage()
  expect(await screen.findByText(/运行中 · 1 在线/)).toBeVisible()
  expect(await screen.findByRole('tab', { name: tabName('操作记录（2 · 1 失败）') })).toBeVisible()
  expect(screen.getAllByRole('tab')).toHaveLength(2)
  expect(await screen.findByText('1 个 AI 工具在线')).toBeVisible()
  expect(screen.getByRole('list', { name: '在线的 AI 工具' })).toHaveTextContent('Cursor 0.49.6')
  expect(screen.getByText('建、改、删规则与插件，包括你自己建的')).toBeVisible()
  await waitFor(() => expect(screen.getByRole('switch', { name: '修改规则和插件' })).toBeChecked())

  expect(screen.getAllByRole('switch', { name: '开启 MCP' })).toHaveLength(1)
  const master = screen.getByRole('switch', { name: '开启 MCP' })
  expect(master).toBeChecked()
  await user.click(screen.getByRole('switch', { name: '替你发请求' }))
  await user.click(master)
  expect(calls('UpdateConfig').map(([, patch]) => patch)).toEqual([{ mcpAllowNetwork: true }, { mcpEnabled: false }])
  expect(master).not.toBeChecked()
  expect(screen.getByRole('alert')).toHaveTextContent('已接入的 AI 工具暂时连不上 Sniffy，打开左侧开关恢复。')
})

test('首次使用只给出 MCP 服务与客户端列表，说明「接入」会自动开启；手动配置时就地给出开启', async () => {
  const user = userEvent.setup()
  status = mcpStatus({ enabled: false })
  config = { ...config, mcpEnabled: false }
  configs[1] = clientConfig('cursor', { state: 'missing', writable: true })
  const { unmount } = renderPage()
  expect(await screen.findByText('把 Sniffy 接入你的 AI 工具')).toBeVisible()
  expect(screen.getByText(/默认只能查看/)).toBeVisible()
  expect(screen.getByText('AI 工具连不上 Sniffy。点下方的「接入」会自动开启；手动配置的话，配好后打开左侧开关。')).toBeVisible()
  await waitFor(() => expect(screen.getByRole('switch', { name: '开启 MCP' })).not.toBeChecked())
  expect(screen.getByText('已检测到，尚未接入')).toBeVisible()
  expect(screen.getAllByText('未检测到')).toHaveLength(4)
  expect(screen.queryByText('AI 可以做什么')).not.toBeInTheDocument()
  expect(screen.queryByText('试试这样问')).not.toBeInTheDocument()
  expect(screen.queryByRole('alert')).not.toBeInTheDocument()

  await user.click(screen.getByRole('button', { name: '手动配置 Cursor' }))
  expect(screen.getByText('MCP 还没开启，配好后要开启才能连上：')).toBeVisible()
  await user.click(screen.getByRole('button', { name: '开启 MCP' }))
  expect(calls('UpdateConfig').map(([, patch]) => patch)).toEqual([{ mcpEnabled: true }])
  expect(screen.queryByText('MCP 还没开启，配好后要开启才能连上：')).not.toBeInTheDocument()
  expect(screen.getByRole('switch', { name: '开启 MCP' })).toBeChecked()
  expect(screen.getByText('AI 可以做什么')).toBeVisible()
  expect(screen.getByRole('button', { name: '手动配置 Cursor' })).toHaveAttribute('aria-expanded', 'true')
  unmount()

  useMcp.setState({ status: null, config: null, clientConfigs: null })
  connectedClaude()
  renderPage()
  expect(await screen.findByRole('alert')).toHaveTextContent('已接入的 AI 工具暂时连不上 Sniffy，打开左侧开关恢复。')
  expect(screen.getByText('AI 工具')).toBeVisible()
  expect(screen.getByText('AI 可以做什么')).toBeVisible()
  expect(screen.getByText('试试这样问')).toBeVisible()
  await user.click(screen.getByRole('switch', { name: '开启 MCP' }))
  expect(calls('UpdateConfig').at(-1)?.[1]).toEqual({ mcpEnabled: true })
  expect(screen.queryByRole('alert')).not.toBeInTheDocument()
})

test('socket 被另一个实例占用时说明原因', async () => {
  status = mcpStatus({ socket: { state: 'in_use' } })
  renderPage()
  expect(await screen.findByRole('alert')).toHaveTextContent('MCP 已由另一个 Sniffy 实例提供')
  expect(screen.getByText('由另一个 Sniffy 提供')).toBeVisible()
})

test('接入：先装中继，再写入配置，最后开启 MCP；接入后提示怎么确认并展开权限', async () => {
  const user = userEvent.setup()
  status = mcpStatus({ enabled: false, relay: { bundled: true, path: RELAY, state: 'missing' } })
  config = { ...config, mcpEnabled: false }
  configs[1] = clientConfig('cursor', { state: 'missing', writable: true })
  wails.handlers.set('InstallMCPRelay', () => (status = mcpStatus({ revision: 2, enabled: false })))
  wails.handlers.set('WriteMCPClientConfig', (id) => {
    configs = configs.map((c) => (c.id === id ? { ...c, state: 'current' } : c))
    return configs
  })
  renderPage()
  await user.click(await screen.findByRole('button', { name: '接入 Cursor' }))
  expect(await screen.findByText('回到 Cursor 刷新 MCP 列表，显示已连接即完成。')).toBeVisible()
  expect(callOrder('InstallMCPRelay', 'WriteMCPClientConfig', 'UpdateConfig')).toEqual(
    ['InstallMCPRelay', 'WriteMCPClientConfig', 'UpdateConfig'].map(bridgeName),
  )
  expect(calls('WriteMCPClientConfig').map(([, id]) => id)).toEqual(['cursor'])
  expect(calls('UpdateConfig').map(([, patch]) => patch)).toEqual([{ mcpEnabled: true }])
  expect(screen.getByText('已接入')).toBeVisible()
  expect(screen.queryByRole('button', { name: '接入 Cursor' })).not.toBeInTheDocument()
  expect(screen.getByRole('switch', { name: '开启 MCP' })).toBeChecked()
  expect(screen.getByText('AI 可以做什么')).toBeVisible()
  expect(screen.queryByText('把 Sniffy 接入你的 AI 工具')).not.toBeInTheDocument()
})

test('接入失败时显示原因并重新检测，MCP 保持关闭', async () => {
  const user = userEvent.setup()
  status = mcpStatus({ enabled: false })
  config = { ...config, mcpEnabled: false }
  configs[0] = clientConfig('claudeCode', { state: 'missing', cli: '/usr/local/bin/claude', writable: true })
  wails.handlers.set('WriteMCPClientConfig', () => Promise.reject(new Error('claude mcp add 失败: exit status 1')))
  renderPage()
  const connect = await screen.findByRole('button', { name: '接入 Claude Code' })
  const before = calls('GetMCPClientConfigs').length
  await user.click(connect)
  expect(await screen.findByRole('alert')).toHaveTextContent('claude mcp add 失败')
  expect(calls('GetMCPClientConfigs').length).toBe(before + 1)
  expect(calls('InstallMCPRelay')).toHaveLength(0)
  expect(calls('UpdateConfig')).toHaveLength(0)
})

test('手动配置：给出配置、完成方式、安装链接与交给 AI 的提示词，同时只展开一行', async () => {
  const user = userEvent.setup()
  configs[1] = clientConfig('cursor', { state: 'missing', writable: true })
  renderPage()
  await user.click(await screen.findByRole('button', { name: '手动配置 Cursor' }))
  expect(screen.getByRole('button', { name: '手动配置 Cursor' })).toHaveAttribute('aria-expanded', 'true')
  expect(screen.getByText('把下方配置合并进 ~/.cursor/mcp.json：')).toBeVisible()
  expect(screen.getByText(/"command": "\/home\/kia\/.sniffy\/bin\/sniffy-mcp"/)).toBeVisible()
  expect(screen.getByText('回到 Cursor 刷新 MCP 列表，显示已连接即完成。')).toBeVisible()

  await user.click(screen.getByRole('button', { name: '在 Cursor 里安装' }))
  const link = new URL(wails.openURL.mock.calls[0][0] as string)
  expect(link.protocol).toBe('cursor:')
  expect(JSON.parse(atob(link.searchParams.get('config')!))).toEqual({ command: RELAY })

  await user.click(screen.getByRole('button', { name: '复制给 AI 的 Cursor 配置提示词' }))
  const prompt = await navigator.clipboard.readText()
  expect(prompt).toContain('请帮我把 Sniffy 的 MCP 服务配置到 Cursor')
  expect(prompt).toContain(`中继的绝对路径是 ${RELAY}`)
  expect(prompt).toContain('请把下面的配置合并进 ~/.cursor/mcp.json')
  expect(prompt).toContain('调用 sniffy 的 get_status 工具')

  await user.click(screen.getByRole('button', { name: '手动配置 Codex' }))
  expect(screen.queryByText('把下方配置合并进 ~/.cursor/mcp.json：')).not.toBeInTheDocument()
  expect(screen.getByText('在终端运行下方命令：')).toBeVisible()
  expect(screen.getByText(`codex mcp add sniffy -- "${RELAY}"`)).toBeVisible()
  expect(screen.queryByRole('button', { name: /里安装$/ })).not.toBeInTheDocument()
})

test('找不到命令行时不给「接入」；Claude Code 里已有指向别处的 sniffy 时给出先删再加的命令', async () => {
  const user = userEvent.setup()
  configs[0] = clientConfig('claudeCode', { state: 'differs', cli: '/usr/local/bin/claude', writable: false })
  configs[2] = clientConfig('claudeDesktop', { state: 'differs', writable: true })
  configs[4] = clientConfig('codex', { state: 'missing' })
  renderPage()
  expect(await screen.findByText('没找到 codex 命令行，请手动配置')).toBeVisible()
  expect(screen.queryByRole('button', { name: '接入 Codex' })).not.toBeInTheDocument()
  expect(screen.getAllByText('已有 sniffy 配置，但指向别的位置')).toHaveLength(2)
  expect(screen.getByRole('button', { name: '重新接入 Claude Desktop' })).toBeVisible()
  expect(screen.queryByRole('button', { name: '重新接入 Claude Code' })).not.toBeInTheDocument()
  await user.click(screen.getByRole('button', { name: '手动配置 Claude Code' }))
  expect(screen.getByText('在终端依次运行下方命令，先删掉原来的 sniffy 再添加：')).toBeVisible()
  expect(screen.getByText(/claude mcp remove -s user sniffy\s+claude mcp add -s user sniffy/)).toBeVisible()
})

test('手动配置要先装中继；没附带中继的构建不给接入与安装', async () => {
  const user = userEvent.setup()
  status = mcpStatus({ relay: { bundled: true, path: RELAY, state: 'missing' } })
  wails.handlers.set('InstallMCPRelay', () => (status = mcpStatus({ revision: 2 })))
  const { unmount } = renderPage()
  await user.click(await screen.findByRole('button', { name: '手动配置 Claude Code' }))
  expect(screen.getByText(/手动配置要用到 Sniffy 的中继程序/)).toBeVisible()
  await user.click(screen.getByRole('button', { name: '安装中继' }))
  expect(await screen.findByText(`claude mcp add -s user sniffy -- "${RELAY}"`)).toBeVisible()
  await user.click(screen.getByRole('button', { name: '复制 Claude Code 的配置' }))
  expect(await navigator.clipboard.readText()).toBe(`claude mcp add -s user sniffy -- "${RELAY}"`)
  unmount()

  useMcp.setState({ status: null, clientConfigs: null })
  status = mcpStatus({ relay: { bundled: false, path: RELAY, state: 'missing' } })
  configs[1] = clientConfig('cursor', { state: 'missing', writable: true })
  renderPage()
  expect(await screen.findByText('这个构建没有附带中继，请使用正式发行的安装包或压缩包')).toBeVisible()
  expect(screen.queryByRole('button', { name: '接入 Cursor' })).not.toBeInTheDocument()
  await user.click(screen.getByRole('button', { name: '手动配置 Cursor' }))
  expect(screen.getAllByText('这个构建没有附带中继，请使用正式发行的安装包或压缩包')).toHaveLength(2)
  expect(screen.queryByRole('button', { name: '安装中继' })).not.toBeInTheDocument()
})

test('收到修订号更新的 mcp_state 才重新查询，连上的 AI 工具可以全部断开', async () => {
  const user = userEvent.setup()
  const now = new Date().toISOString()
  status = mcpStatus({ revision: 5, clients: [{ id: 1, name: 'claude-code', version: '2.1.0', program: 'claude', pid: 4242, connectedAt: now, lastActive: now }] })
  renderPage()
  expect(await screen.findByText('claude-code 2.1.0')).toBeVisible()
  expect(screen.getByRole('list', { name: '在线的 AI 工具' })).toBeVisible()
  expect(screen.getByText('claude')).toBeVisible()
  expect(screen.getByText(/PID 4242 ·/)).toBeVisible()
  const before = calls('GetMCPStatus').length
  emitMcpState(4)
  expect(calls('GetMCPStatus')).toHaveLength(before)
  status = mcpStatus({ revision: 6, clients: [{ ...status.clients[0], id: 2, name: undefined, program: undefined }] })
  emitMcpState(6)
  expect(await screen.findByText('未报名称的客户端')).toBeVisible()
  expect(screen.getByText('未知程序')).toBeVisible()

  wails.handlers.set('DisconnectMCPClients', () => (status = mcpStatus({ revision: 7 })))
  await user.click(screen.getByRole('button', { name: '全部断开' }))
  await waitFor(() => expect(screen.queryByRole('list', { name: '在线的 AI 工具' })).not.toBeInTheDocument())
  expect(screen.queryByRole('button', { name: '全部断开' })).not.toBeInTheDocument()
})

test('迟到的旧快照不覆盖新的', async () => {
  status = mcpStatus({ revision: 3 })
  renderPage()
  await waitFor(() => expect(useMcp.getState().status?.revision).toBe(3))
  act(() => useMcp.setState({ status: mcpStatus({ revision: 9 }) }))
  status = mcpStatus({ revision: 8 })
  emitMcpState(10)
  await waitFor(() => expect(calls('GetMCPStatus').length).toBeGreaterThan(1))
  expect(useMcp.getState().status?.revision).toBe(9)
})


test('其他方式：本机 HTTP 端点的端口失焦时保存，无效时提示；监听时给出地址、token 与配置', async () => {
  const user = userEvent.setup()
  config = { ...config, mcpHttpEnabled: true }
  renderPage()
  expect(await screen.findByText('只支持 HTTP 的客户端')).toBeVisible()
  await user.click(screen.getByRole('button', { name: '手动配置 其他方式' }))
  expect(screen.queryByText('WSL 里的 Claude Code')).not.toBeInTheDocument()
  expect(screen.getByRole('switch', { name: '开启本机 HTTP 端点' })).toBeChecked()
  const port = screen.getByRole('spinbutton', { name: '端口' })
  await waitFor(() => expect(port).toHaveValue(8899))
  await user.clear(port)
  await user.type(port, '70000')
  await user.tab()
  expect(screen.getByRole('alert')).toHaveTextContent('请输入 1–65535 的整数')
  expect(calls('UpdateConfig')).toHaveLength(0)
  await user.clear(port)
  await user.type(port, '9000{Enter}')
  expect(calls('UpdateConfig').map(([, patch]) => patch)).toEqual([{ mcpHttpPort: 9000 }])
  expect(port).toHaveValue(9000)

  status = mcpStatus({ revision: 2, http: { enabled: true, port: 9000, state: 'failed', errorCode: 'address_in_use', error: 'bind: address already in use' } })
  emitMcpState(2)
  expect(await screen.findByText('端口 9000 已被占用，请换一个端口。')).toBeVisible()

  status = mcpStatus({ revision: 3, http: { enabled: true, port: 9000, state: 'listening', url: 'http://127.0.0.1:9000/mcp' } })
  emitMcpState(3)
  wails.handlers.set('GetMCPToken', () => 'tok-123')
  await user.click(await screen.findByRole('button', { name: '复制 Token' }))
  expect(await navigator.clipboard.readText()).toBe('tok-123')
  await user.click(screen.getByRole('button', { name: '复制地址' }))
  expect(await navigator.clipboard.readText()).toBe('http://127.0.0.1:9000/mcp')
  expect(screen.getByText(/"url": "http:\/\/127.0.0.1:9000\/mcp"/)).toBeVisible()
  await user.click(screen.getByRole('button', { name: '复制给 AI 的 HTTP 配置提示词' }))
  const prompt = await navigator.clipboard.readText()
  expect(prompt).toContain('"Authorization": "Bearer ${SNIFFY_API_TOKEN}"')
  expect(prompt).toContain('不要把 token 原文写进任何文件')
})

test('其他方式：本机 HTTP 端点的状态显示在这一行，没能监听时不展开也看得到错误', async () => {
  config = { ...config, mcpHttpEnabled: true }
  status = mcpStatus({ http: { enabled: true, port: 8899, state: 'failed', errorCode: 'address_in_use', error: 'bind: address already in use' } })
  renderPage()
  expect(await screen.findByRole('alert')).toHaveTextContent('端口 8899 已被占用，请换一个端口。')
  expect(screen.getByText('bind: address already in use')).toBeVisible()
  expect(screen.getByRole('button', { name: '手动配置 其他方式' })).toHaveAttribute('aria-expanded', 'false')

  status = mcpStatus({ revision: 2, http: { enabled: true, port: 8899, state: 'listening', url: 'http://127.0.0.1:8899/mcp' } })
  emitMcpState(2)
  expect(await screen.findByText('本机 HTTP 端点已开启')).toBeVisible()
  expect(screen.queryByRole('alert')).not.toBeInTheDocument()
})

test('MCP 开着就算接入过：WSL 里这类检测不到配置的客户端断开后，权限与示例仍在', async () => {
  status = mcpStatus({ relay: { bundled: true, path: RELAY, state: 'current', wslPath: '/mnt/c/Users/kia/.sniffy/bin/sniffy-mcp.exe' } })
  renderPage()
  expect(await screen.findByText('还没有 AI 工具连上。接入的工具重启后会出现在这里。')).toBeVisible()
  expect(screen.getByText('AI 可以做什么')).toBeVisible()
  expect(screen.queryByText('把 Sniffy 接入你的 AI 工具')).not.toBeInTheDocument()
})

test('其他方式：Windows 上给出 WSL 里 Claude Code 的命令与提示词', async () => {
  const user = userEvent.setup()
  const wsl = '/mnt/c/Users/kia/.sniffy/bin/sniffy-mcp.exe'
  status = mcpStatus({ relay: { bundled: true, path: RELAY, state: 'current', wslPath: wsl } })
  renderPage()
  expect(await screen.findByText('WSL 里的 Claude Code、只支持 HTTP 的客户端')).toBeVisible()
  await user.click(screen.getByRole('button', { name: '手动配置 其他方式' }))
  expect(screen.getByText(`claude mcp add -s user sniffy -- "${wsl}"`)).toBeVisible()
  await user.click(screen.getByRole('button', { name: '复制给 AI 的 WSL 里的 Claude Code 配置提示词' }))
  expect(await navigator.clipboard.readText()).toContain('请帮我在 WSL 里把 Sniffy 的 MCP 服务配置到 Claude Code')
})

test('权限可以展开这一档包含的工具', async () => {
  const user = userEvent.setup()
  connectedClaude()
  renderPage()
  await screen.findByText('AI 可以做什么')
  const expanders = screen.getAllByRole('button', { name: /项工具$/ })
  expect(expanders.map((b) => b.textContent)).toEqual(['2 项工具', '2 项工具', '1 项工具'])
  await user.click(expanders[0])
  const read = screen.getByRole('list', { name: '「查看抓包内容」包含的工具' })
  expect(within(read).getByText('search_sessions')).toBeVisible()
  expect(within(read).getByText('按条件搜索抓到的会话')).toBeVisible()
  await user.click(expanders[2])
  expect(within(screen.getByRole('list', { name: '「替你发请求」包含的工具' })).getByText('send_request')).toBeVisible()
  await user.click(expanders[0])
  expect(screen.queryByRole('list', { name: '「查看抓包内容」包含的工具' })).not.toBeInTheDocument()
})

test('环境自检：MCP 开着但还没有 AI 工具连上时给出入口，也在「高级」里；前置项没通过时不握手', async () => {
  const user = userEvent.setup()
  configs[1] = clientConfig('cursor', { state: 'current', writable: true })
  wails.handlers.set('CheckMCPRelay', () => ({ server: 'sniffy', version: '1.4.2', protocol: '2026-07-28', millis: 12 }))
  const { unmount } = renderPage()
  expect(await screen.findByText('还没有 AI 工具连上。接入的工具重启后会出现在这里。')).toBeVisible()
  await user.click(screen.getByRole('button', { name: '环境自检' }))
  const dialog = screen.getByRole('dialog', { name: '环境自检' })
  expect(await within(dialog).findByText('经中继连上了 Sniffy')).toBeVisible()
  expect(within(dialog).getByText('sniffy 1.4.2 · 2026-07-28 · 12 ms')).toBeVisible()
  expect(within(dialog).getByText('已写入配置的客户端')).toBeVisible()
  expect(within(dialog).getByText('Cursor')).toBeVisible()
  expect(within(dialog).getByRole('status')).toHaveTextContent('全部通过')
  await user.click(within(dialog).getByRole('button', { name: '重新检查' }))
  await waitFor(() => expect(calls('CheckMCPRelay')).toHaveLength(2))
  unmount()

  useMcp.setState({ status: null, clientConfigs: null })
  configs[1] = clientConfig('cursor')
  status = mcpStatus({ enabled: false, relay: { bundled: true, path: RELAY, state: 'missing' } })
  config = { ...config, mcpEnabled: false }
  renderPage()
  const advanced = await screen.findByRole('button', { name: /^高级/ })
  expect(advanced).toHaveAttribute('aria-expanded', 'false')
  expect(screen.queryByRole('button', { name: '环境自检' })).not.toBeInTheDocument()
  await user.click(advanced)
  expect(screen.getByText(RELAY)).toBeVisible()
  expect(screen.getByRole('button', { name: '安装中继' })).toBeVisible()
  await user.click(screen.getByRole('button', { name: '运行自检' }))
  const again = screen.getByRole('dialog', { name: '环境自检' })
  expect(await within(again).findByText('经中继握手：前面几项通过后才检查')).toBeVisible()
  expect(within(again).getByText('中继还没安装')).toBeVisible()
  expect(within(again).getByRole('status')).toHaveTextContent('2 项未通过')
  expect(calls('CheckMCPRelay')).toHaveLength(2)
})

test('页面与状态栏共用一份 mcp_state 订阅，全部卸载后取消；状态栏只在 MCP 开着时显示', async () => {
  const user = userEvent.setup()
  const onGoMcp = vi.fn()
  const bar = <StatusBar proxyAddr="127.0.0.1:8080" capturing total={0} filtered={0} connected onGoMcp={onGoMcp} onInstallCert={() => {}} />
  const { unmount } = render(
    <>
      <McpView nav={nav} />
      {bar}
    </>,
  )
  await waitFor(() => expect(useMcp.getState().status).not.toBeNull())
  expect(wails.listeners.get('mcp_state')?.size).toBe(1)
  await user.click(screen.getByRole('button', { name: 'MCP · 0 在线' }))
  expect(onGoMcp).toHaveBeenCalled()
  unmount()
  expect(wails.listeners.get('mcp_state')?.size).toBe(0)

  useMcp.setState({ status: null })
  status = mcpStatus({ enabled: false })
  render(bar)
  await waitFor(() => expect(useMcp.getState().status).not.toBeNull())
  expect(screen.queryByRole('button', { name: /^MCP/ })).not.toBeInTheDocument()
  expect(calls('GetMCPCatalog')).toHaveLength(1)
})


test('操作记录按结果筛选与搜索，详情给出错误、脱敏参数与对象的去处', async () => {
  const user = userEvent.setup()
  activity = [
    entry({ tool: 'delete_rule', result: 'error', error: '规则 rule_user_1 为用户自建', objects: ['rule_user_1'], args: '{"id":"rule_user_1"}', client: 'Cursor', clientVersion: '0.49.6', pid: 51092 }),
    entry({ tool: 'delete_plugin', result: 'declined', objects: undefined, args: '{"id":"tagger"}' }),
    entry({ tool: 'send_request', objects: ['f104'], args: '{"method":"GET"}' }),
    entry({ tool: 'delete_rule', objects: ['rule-2'], args: '{"id":"rule-2"}' }),
  ]
  renderPage()
  await user.click(await screen.findByRole('tab', { name: tabName('操作记录（4 · 1 失败）') }))
  const filters = screen.getByRole('group', { name: '按结果筛选' })
  expect(within(filters).getByRole('button', { name: '全部 4' })).toHaveAttribute('aria-pressed', 'true')
  expect(screen.getByText('用户在客户端取消了确认')).toBeVisible()

  await user.click(within(filters).getByRole('button', { name: '失败 1' }))
  expect(screen.getAllByRole('row')).toHaveLength(2)
  await user.click(screen.getByText('规则 rule_user_1 为用户自建'))
  const detail = screen.getByRole('region', { name: '记录详情' })
  expect(within(detail).getByText('错误：规则 rule_user_1 为用户自建')).toBeVisible()
  expect(within(detail).getByText(/Cursor 0\.49\.6 · socket · PID 51092/)).toBeVisible()
  expect(within(detail).getByText(/"id": "rule_user_1"/)).toBeVisible()
  await user.click(within(detail).getByRole('button', { name: '定位规则 rule_user_1' }))
  expect(calls('OpenWindow').at(-1)?.slice(1)).toEqual(['rules', 'rule=rule_user_1'])

  await user.click(within(filters).getByRole('button', { name: '全部 4' }))
  await user.type(screen.getByRole('searchbox', { name: '搜索工具、客户端或对象…' }), 'f104')
  expect(screen.getAllByRole('row')).toHaveLength(2)
  await user.click(screen.getByText('send_request'))
  await user.click(screen.getByRole('button', { name: '定位会话 f104' }))
  expect(nav.onSession).toHaveBeenCalledWith('f104')

  await user.clear(screen.getByRole('searchbox'))
  await user.type(screen.getByRole('searchbox'), 'rule-2')
  await user.click(screen.getByText('delete_rule'))
  expect(screen.queryByRole('button', { name: /定位规则/ })).not.toBeInTheDocument()

  const before = calls('GetMCPActivity').length
  emitMcpState(1)
  status = mcpStatus({ revision: 2 })
  emitMcpState(2)
  await waitFor(() => expect(calls('GetMCPActivity').length).toBe(before + 1))
})


test('设置页的 MCP 分类跳到主窗口的 MCP 页', async () => {
  const user = userEvent.setup()
  render(<SettingsView />)
  await user.click(screen.getByRole('button', { name: 'MCP' }))
  await user.click(screen.getByRole('button', { name: '打开 MCP 页' }))
  expect(wails.emit).toHaveBeenCalledWith('main_nav', 'mcp')
})
