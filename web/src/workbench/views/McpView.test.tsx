import { act, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, expect, onTestFinished, test, vi } from 'vitest'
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
    { name: 'create_rule', title: 'Create an intercept rule', tier: 'modify' },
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
  tool: 'create_rule',
  args: '{"name":"mock"}',
  result: 'ok',
  objects: ['rule-1'],
  ...patch,
})

let status: MCPStatus
let config: Record<string, unknown>
let configs: MCPClientConfig[]
let activity: MCPActivityEntry[]
const nav = { onBreakpoints: vi.fn(), onSession: vi.fn() }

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
  nav.onBreakpoints.mockReset()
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

test('头部显示运行状态与各标签的计数，总开关与档位即时写入配置', async () => {
  const user = userEvent.setup()
  config = { ...config, mcpAllowModify: true }
  activity = [entry({}), entry({ tool: 'delete_rule', result: 'error', error: 'read-only' })]
  status = mcpStatus({
    clients: [{ id: 1, name: 'Cursor', version: '0.49.6', pid: 51092, connectedAt: new Date().toISOString(), lastActive: new Date().toISOString() }],
  })
  renderPage()
  expect(await screen.findByText(/运行中 · 1 在线/)).toBeVisible()
  expect(await screen.findByRole('tab', { name: tabName('活动记录（2 · 1 失败）') })).toBeVisible()
  expect(screen.getByRole('tab', { name: tabName('工具与对象（4/5）') })).toBeVisible()
  expect(screen.getByText('建改删规则、插件与断点，开关录制、清空与导出会话（2 项工具）')).toBeVisible()

  const master = screen.getByRole('switch', { name: '开启 MCP' })
  await waitFor(() => expect(master).toBeChecked())
  await user.click(screen.getByRole('switch', { name: '允许发请求' }))
  await user.click(screen.getByRole('switch', { name: '管理全部规则与插件' }))
  await user.click(master)
  expect(calls('UpdateConfig').map(([, patch]) => patch)).toEqual([{ mcpAllowNetwork: true }, { mcpManageAll: true }, { mcpEnabled: false }])
  expect(master).not.toBeChecked()
  expect(screen.getByRole('tab', { name: tabName('工具与对象（0/5）') })).toBeVisible()
})

test('MCP 关着时给出提示；socket 被另一个实例占用时说明原因', async () => {
  status = mcpStatus({ enabled: false })
  const { unmount } = renderPage()
  expect(await screen.findByText('MCP 未开启。开启后，配置好的客户端即可经中继连接 Sniffy。')).toBeVisible()
  expect(screen.getByText('未开启')).toBeVisible()
  unmount()

  useMcp.setState({ status: null })
  status = mcpStatus({ socket: { state: 'in_use' } })
  renderPage()
  expect(await screen.findByRole('alert')).toHaveTextContent('MCP 已由另一个 Sniffy 实例提供')
  expect(screen.getByText('由另一个 Sniffy 提供')).toBeVisible()
})

test('默认打开第一个装了但还没写入的客户端，一键写入后显示已写入', async () => {
  const user = userEvent.setup()
  configs[0] = clientConfig('claudeCode', { state: 'current', cli: '/usr/local/bin/claude', writable: true })
  configs[1] = clientConfig('cursor', { state: 'missing', writable: true })
  wails.handlers.set('WriteMCPClientConfig', (id) => {
    configs = configs.map((c) => (c.id === id ? { ...c, state: 'current' } : c))
    return configs
  })
  renderPage()
  expect(await screen.findByRole('tab', { name: 'Cursor', selected: true })).toBeVisible()
  expect(screen.getByText('检测到本机配置 ~/.cursor/mcp.json（未写入）')).toBeVisible()
  expect(screen.getByText('点击上方「一键写入配置」，或手动将下方配置粘贴到 ~/.cursor/mcp.json：')).toBeVisible()
  expect(screen.getByText(/"command": "\/home\/kia\/.sniffy\/bin\/sniffy-mcp"/)).toBeVisible()

  await user.click(screen.getByRole('button', { name: '协议链接打开' }))
  const link = new URL(wails.openURL.mock.calls[0][0] as string)
  expect(link.protocol).toBe('cursor:')
  expect(JSON.parse(atob(link.searchParams.get('config')!))).toEqual({ command: RELAY })

  await user.click(screen.getByRole('button', { name: '一键写入配置' }))
  expect(calls('WriteMCPClientConfig').map(([, id]) => id)).toEqual(['cursor'])
  expect(await screen.findByText('已写入 ~/.cursor/mcp.json')).toBeVisible()
  expect(screen.queryByRole('button', { name: '一键写入配置' })).not.toBeInTheDocument()
})

test('让 AI 配置：按客户端给出提示词，配置方式在页签间保留', async () => {
  const user = userEvent.setup()
  configs[1] = clientConfig('cursor', { state: 'missing', writable: true })
  renderPage()
  expect(await screen.findByRole('tab', { name: 'Cursor', selected: true })).toBeVisible()
  await user.click(screen.getByRole('button', { name: '让 AI 配置' }))
  const cursor = screen.getByText(/请帮我把 Sniffy 的 MCP 服务配置到 Cursor/)
  expect(cursor).toHaveTextContent(`中继的绝对路径是 ${RELAY}`)
  expect(cursor).toHaveTextContent('请把下面的配置合并进 ~/.cursor/mcp.json')
  expect(cursor).toHaveTextContent(`"command": "${RELAY}"`)
  expect(cursor).toHaveTextContent('回到 Cursor 刷新 MCP 列表')
  expect(cursor).toHaveTextContent('调用 sniffy 的 get_status 工具')
  await user.click(screen.getByRole('button', { name: '复制给 AI 的 Cursor 配置提示词' }))
  expect(await navigator.clipboard.readText()).toBe(cursor.textContent)

  await user.click(screen.getByRole('tab', { name: 'Claude Code' }))
  expect(screen.getByRole('button', { name: '让 AI 配置' })).toHaveAttribute('aria-pressed', 'true')
  const claude = screen.getByText(/请帮我把 Sniffy 的 MCP 服务配置到 Claude Code/)
  expect(claude).toHaveTextContent('先运行 claude mcp remove -s user sniffy 删掉再添加')
  expect(claude).toHaveTextContent(`claude mcp add -s user sniffy -- "${RELAY}"`)

  status = mcpStatus({
    revision: 2,
    relay: { ...status.relay, wslPath: '/mnt/c/Users/kia/.sniffy/bin/sniffy-mcp.exe' },
    http: { enabled: true, port: 8899, state: 'listening', url: 'http://127.0.0.1:8899/mcp' },
  })
  emitMcpState(2)
  await user.click(screen.getByRole('tab', { name: 'WSL / HTTP' }))
  expect(await screen.findByText(/请帮我在 WSL 里把 Sniffy 的 MCP 服务配置到 Claude Code/)).toHaveTextContent(
    'claude mcp add -s user sniffy -- "/mnt/c/Users/kia/.sniffy/bin/sniffy-mcp.exe"',
  )
  const http = screen.getByText(/以 HTTP 方式配置到当前项目的 .mcp.json/)
  expect(http).toHaveTextContent('"Authorization": "Bearer ${SNIFFY_API_TOKEN}"')
  expect(http).toHaveTextContent('不要把 token 原文写进任何文件')

  await user.click(screen.getByRole('button', { name: '手动配置' }))
  expect(screen.queryByText(/请帮我/)).not.toBeInTheDocument()
  expect(screen.getByText(/"url": "http:\/\/127.0.0.1:8899\/mcp"/)).toBeVisible()
})

test('宽度跨过两栏的阈值时，选中的客户端与配置方式都留着', async () => {
  const user = userEvent.setup()
  let width = 1000
  const resized: (() => void)[] = []
  const spy = vi.spyOn(HTMLElement.prototype, 'clientWidth', 'get').mockImplementation(() => width)
  onTestFinished(() => spy.mockRestore())
  vi.stubGlobal(
    'ResizeObserver',
    class {
      constructor(cb: () => void) {
        resized.push(cb)
      }
      observe() {}
      disconnect() {}
    },
  )
  configs[1] = clientConfig('cursor', { state: 'missing', writable: true })
  renderPage()
  await screen.findByRole('tab', { name: 'Cursor', selected: true })
  await user.click(screen.getByRole('tab', { name: 'Codex' }))
  await user.click(screen.getByRole('button', { name: '让 AI 配置' }))

  width = 1600
  act(() => resized.forEach((cb) => cb()))
  expect(screen.getByRole('tab', { name: 'Codex', selected: true })).toBeVisible()
  expect(screen.getByRole('button', { name: '让 AI 配置' })).toHaveAttribute('aria-pressed', 'true')
})

test('写入失败时显示原因并重新检测；找不到命令行时只给命令', async () => {
  const user = userEvent.setup()
  configs[0] = clientConfig('claudeCode', { state: 'missing', cli: '/usr/local/bin/claude', writable: true })
  configs[4] = clientConfig('codex', { state: 'missing' })
  wails.handlers.set('WriteMCPClientConfig', () => Promise.reject(new Error('claude mcp add 失败: exit status 1')))
  renderPage()
  expect(await screen.findByText('将运行 /usr/local/bin/claude')).toBeVisible()
  const before = calls('GetMCPClientConfigs').length
  await user.click(screen.getByRole('button', { name: '一键写入配置' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('claude mcp add 失败')
  expect(calls('GetMCPClientConfigs').length).toBe(before + 1)

  await user.click(screen.getByRole('tab', { name: 'Codex' }))
  expect(screen.getByText('没找到 codex 命令行，请在终端运行下方命令。')).toBeVisible()
  expect(screen.getByText('在终端运行下方命令：')).toBeVisible()
  expect(screen.getByText(`codex mcp add sniffy -- "${RELAY}"`)).toBeVisible()
  expect(screen.queryByRole('button', { name: '一键写入配置' })).not.toBeInTheDocument()
  expect(screen.queryByRole('button', { name: '协议链接打开' })).not.toBeInTheDocument()
})

test('Claude Code 里已有指向别处的 sniffy 时不一键写入，给出先删再加的命令', async () => {
  configs[0] = clientConfig('claudeCode', { state: 'differs', cli: '/usr/local/bin/claude', writable: false })
  renderPage()
  expect(await screen.findByText('~/.claude.json 里的 sniffy 不是当前的中继')).toBeVisible()
  expect(screen.getByText('在终端依次运行下方命令，先删掉原来的 sniffy 再添加：')).toBeVisible()
  expect(screen.getByText(/claude mcp remove -s user sniffy\s+claude mcp add -s user sniffy/)).toBeVisible()
  expect(screen.queryByRole('button', { name: '改为当前中继' })).not.toBeInTheDocument()
})

test('中继没装时先安装，装好后给出配置；没附带中继的构建不给安装按钮', async () => {
  const user = userEvent.setup()
  status = mcpStatus({ relay: { bundled: true, path: RELAY, state: 'missing' } })
  wails.handlers.set('InstallMCPRelay', () => (status = mcpStatus({ revision: 2 })))
  const { unmount } = renderPage()
  expect(await screen.findAllByText('安装中继后这里给出配置。')).not.toHaveLength(0)
  await user.click(screen.getAllByRole('button', { name: '安装中继' })[0])
  expect(await screen.findByText(`claude mcp add -s user sniffy -- "${RELAY}"`)).toBeVisible()
  expect(screen.getByRole('button', { name: '重装' })).toBeVisible()
  await user.click(screen.getByRole('button', { name: '复制 Claude Code 的配置' }))
  expect(await navigator.clipboard.readText()).toBe(`claude mcp add -s user sniffy -- "${RELAY}"`)
  unmount()

  useMcp.setState({ status: null })
  status = mcpStatus({ relay: { bundled: false, path: RELAY, state: 'missing' } })
  renderPage()
  expect(await screen.findAllByText('这个构建没有附带中继，请使用正式发行的安装包或压缩包')).not.toHaveLength(0)
  expect(screen.queryByRole('button', { name: '安装中继' })).not.toBeInTheDocument()
})

test('收到修订号更新的 mcp_state 才重新查询，在线的客户端可以全部断开', async () => {
  const user = userEvent.setup()
  const now = new Date().toISOString()
  status = mcpStatus({ revision: 5, clients: [{ id: 1, name: 'claude-code', version: '2.1.0', program: 'claude', pid: 4242, connectedAt: now, lastActive: now }] })
  renderPage()
  expect(await screen.findByText('claude-code 2.1.0')).toBeVisible()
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
  expect(await screen.findByText('没有在线的客户端')).toBeVisible()
  expect(screen.getByRole('button', { name: '全部断开' })).toBeDisabled()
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

test('本机 HTTP 端点：端口失焦时保存，无效时提示；监听时复制地址与 token', async () => {
  const user = userEvent.setup()
  config = { ...config, mcpHttpEnabled: true }
  renderPage()
  const port = await screen.findByRole('spinbutton', { name: '端口' })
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

  await user.click(screen.getByRole('tab', { name: 'WSL / HTTP' }))
  expect(screen.getByText(/"url": "http:\/\/127.0.0.1:9000\/mcp"/)).toBeVisible()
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

test('活动记录按结果筛选与搜索，详情给出错误、脱敏参数与对象的去处', async () => {
  const user = userEvent.setup()
  activity = [
    entry({ tool: 'delete_rule', result: 'error', error: '规则 rule_user_1 为用户自建', objects: ['rule_user_1'], args: '{"id":"rule_user_1"}', client: 'Cursor', clientVersion: '0.49.6', pid: 51092 }),
    entry({ tool: 'clear_sessions', result: 'declined', objects: undefined, args: '{}' }),
    entry({ tool: 'add_breakpoint', objects: ['bp_104'] }),
    entry({ tool: 'delete_rule', objects: ['rule-2'], args: '{"id":"rule-2"}' }),
  ]
  renderPage()
  await user.click(await screen.findByRole('tab', { name: tabName('活动记录（4 · 1 失败）') }))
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
  await user.type(screen.getByRole('searchbox', { name: '搜索工具、客户端或对象…' }), 'bp_104')
  expect(screen.getAllByRole('row')).toHaveLength(2)
  await user.click(screen.getByText('add_breakpoint'))
  await user.click(screen.getByRole('button', { name: '查看断点 bp_104' }))
  expect(nav.onBreakpoints).toHaveBeenCalledWith('bp_104')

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

test('工具按档位列出，未开启的档位标明；AI 创建的对象按来源筛出', async () => {
  const user = userEvent.setup()
  wails.handlers.set('GetRules', () => [
    { id: 'rule-ai', name: 'Mock orders', enabled: true, createdBy: 'mcp:Claude Code', conditions: [], actions: [], priority: 0, logicOperator: 'AND', createdAt: '', updatedAt: '' },
    { id: 'rule-user', name: 'Mine', enabled: true, conditions: [], actions: [], priority: 0, logicOperator: 'AND', createdAt: '', updatedAt: '' },
  ])
  wails.handlers.set('GetPlugins', () => [{ id: 'auth-debug', name: 'auth-debug', enabled: false, createdBy: 'mcp:Cursor' }, { id: 'mine', name: 'mine', enabled: true }])
  wails.handlers.set('GetBreakRules', () => [{ id: 'bp-1', url: 'https://api.example.com/*', onRequest: true, onResponse: false, enabled: true, createdBy: 'mcp:Claude Code' }])
  renderPage()
  await user.click(await screen.findByRole('tab', { name: tabName('工具与对象（2/5）') }))
  expect(screen.getByText('工具（2/5）')).toBeVisible()
  expect(screen.getByText('按条件搜索抓到的会话')).toBeVisible()
  expect(screen.getAllByText('未开启，在「权限档位」里开启')).toHaveLength(2)

  expect(await screen.findByText('AI 创建的对象（3）')).toBeVisible()
  expect(screen.getByText('Mock orders')).toBeVisible()
  expect(screen.queryByText('Mine')).not.toBeInTheDocument()
  expect(screen.getByText('来自 Cursor · 未启用')).toBeVisible()
  await user.click(screen.getByText('https://api.example.com/*'))
  expect(nav.onBreakpoints).toHaveBeenCalledWith('bp-1')
  await user.click(screen.getByText('Mock orders'))
  expect(calls('OpenWindow').at(-1)?.slice(1)).toEqual(['rules', 'rule=rule-ai'])
  await user.click(screen.getByText('auth-debug'))
  expect(calls('OpenWindow').at(-1)?.slice(1)).toEqual(['plugins', 'plugin=auth-debug'])

  await user.click(screen.getByRole('switch', { name: '开启 MCP' }))
  expect(screen.getByText('工具（0/5）')).toBeVisible()
  expect(screen.getAllByText('MCP 未开启')).toHaveLength(3)
})

test('环境自检经中继握手；前置项没通过时不握手', async () => {
  const user = userEvent.setup()
  configs[1] = clientConfig('cursor', { state: 'current', writable: true })
  wails.handlers.set('CheckMCPRelay', () => ({ server: 'sniffy', version: '1.4.2', protocol: '2026-07-28', millis: 12 }))
  const { unmount } = renderPage()
  await user.click(await screen.findByRole('button', { name: '环境自检' }))
  const dialog = screen.getByRole('dialog', { name: '环境自检' })
  expect(await within(dialog).findByText('经中继连上了 Sniffy')).toBeVisible()
  expect(within(dialog).getByText('sniffy 1.4.2 · 2026-07-28 · 12 ms')).toBeVisible()
  expect(within(dialog).getByText('已写入配置的客户端')).toBeVisible()
  expect(within(dialog).getByText('Cursor')).toBeVisible()
  expect(within(dialog).getByRole('status')).toHaveTextContent('全部通过')
  await user.click(within(dialog).getByRole('button', { name: '重新检查' }))
  await waitFor(() => expect(calls('CheckMCPRelay')).toHaveLength(2))
  unmount()

  useMcp.setState({ status: null })
  status = mcpStatus({ relay: { bundled: true, path: RELAY, state: 'missing' } })
  renderPage()
  await user.click(await screen.findByRole('button', { name: '环境自检' }))
  const again = screen.getByRole('dialog', { name: '环境自检' })
  expect(await within(again).findByText('经中继握手：前面几项通过后才检查')).toBeVisible()
  expect(within(again).getByText('中继还没安装')).toBeVisible()
  expect(within(again).getByRole('status')).toHaveTextContent('1 项未通过')
  expect(calls('CheckMCPRelay')).toHaveLength(2)
})

test('设置页的 AI 助手分类跳到主窗口的 AI 助手页', async () => {
  const user = userEvent.setup()
  render(<SettingsView />)
  await user.click(screen.getByRole('button', { name: 'AI 助手（MCP）' }))
  await user.click(screen.getByRole('button', { name: '打开 AI 助手页' }))
  expect(wails.emit).toHaveBeenCalledWith('main_nav', 'mcp')
})
