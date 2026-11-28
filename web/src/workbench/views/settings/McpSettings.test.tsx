import { act, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, expect, test } from 'vitest'
import { bridgeName, resetWails, wails } from '@/test/wails'
import type { MCPActivityEntry, MCPStatus } from '@/lib/bridge'
import { useMcp } from '../../lib/mcp'
import { SettingsView } from '../SettingsView'
import { McpAccess, McpActivity, McpClientConfigs, McpHttp, McpOnlineClients, McpRelay } from './McpSettings'

const RELAY = '/home/kia/.sniffy/bin/sniffy-mcp'

function mcpStatus(patch: Partial<MCPStatus> = {}): MCPStatus {
  return {
    revision: 1,
    enabled: true,
    socket: { path: '/run/user/1000/sniffy/mcp.sock', state: 'listening' },
    http: { enabled: false, port: 8899, state: 'off' },
    clients: [],
    relay: { bundled: true, path: RELAY, state: 'missing' },
    ...patch,
  }
}

let status: MCPStatus
let config: Record<string, unknown>

beforeEach(() => {
  resetWails()
  useMcp.setState({ status: null, config: null })
  status = mcpStatus()
  config = { mcpEnabled: true, mcpHttpEnabled: false, mcpHttpPort: 8899 }
  wails.handlers.set('GetMCPStatus', () => status)
  wails.handlers.set('GetConfig', () => config)
  wails.handlers.set('UpdateConfig', (patch) => ({ ...config, ...(patch as object) }))
})

const calls = (method: string) => wails.call.mock.calls.filter(([name]) => name === bridgeName(method))

function emitMcpState(revision: number) {
  act(() => wails.listeners.get('mcp_state')?.forEach((l) => l({ data: { revision } })))
}

test('设置页有「AI 助手（MCP）」分类，开关即时写入配置', async () => {
  const user = userEvent.setup()
  render(<SettingsView />)
  await user.click(screen.getByRole('button', { name: 'AI 助手（MCP）' }))
  const master = screen.getByRole('switch', { name: '开启 MCP' })
  await waitFor(() => expect(master).toBeChecked())
  await user.click(screen.getByRole('switch', { name: '允许修改' }))
  await user.click(master)
  expect(calls('UpdateConfig').map(([, patch]) => patch)).toEqual([{ mcpAllowModify: true }, { mcpEnabled: false }])
  expect(master).not.toBeChecked()
})

test('安装中继后给出各客户端的配置', async () => {
  const user = userEvent.setup()
  render(
    <>
      <McpRelay />
      <McpClientConfigs />
    </>,
  )
  expect(await screen.findByText('安装中继后这里给出各客户端的配置。')).toBeVisible()
  expect(screen.getByText(RELAY)).toBeVisible()
  wails.handlers.set('InstallMCPRelay', () => (status = mcpStatus({ revision: 2, relay: { ...status.relay, state: 'current' } })))
  await user.click(screen.getByRole('button', { name: '安装中继' }))
  expect(await screen.findByRole('button', { name: '重新安装' })).toBeVisible()
  expect(screen.getByText(`claude mcp add -s user sniffy -- "${RELAY}"`)).toBeVisible()
  await user.click(screen.getByRole('button', { name: '复制 Claude Code 的配置' }))
  expect(await navigator.clipboard.readText()).toBe(`claude mcp add -s user sniffy -- "${RELAY}"`)
  expect(screen.queryByText(/WSL/)).not.toBeInTheDocument()
})

test('安装失败时显示原因；没附带中继的构建不给安装按钮', async () => {
  const user = userEvent.setup()
  wails.handlers.set('InstallMCPRelay', () => Promise.reject(new Error('磁盘已满')))
  const { unmount } = render(<McpRelay />)
  await user.click(await screen.findByRole('button', { name: '安装中继' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('磁盘已满')
  unmount()

  useMcp.setState({ status: null })
  status = mcpStatus({ relay: { bundled: false, path: RELAY, state: 'missing' } })
  render(<McpRelay />)
  expect(await screen.findByText('这个构建没有附带中继，请使用正式发行的安装包或压缩包')).toBeVisible()
  expect(screen.queryByRole('button', { name: '安装中继' })).not.toBeInTheDocument()
})

test('收到修订号更新的 mcp_state 才重新查询，在线的客户端可以全部断开', async () => {
  const user = userEvent.setup()
  status = mcpStatus({
    revision: 5,
    clients: [
      {
        id: 1,
        name: 'claude-code',
        version: '2.1.0',
        program: 'claude',
        pid: 4242,
        connectedAt: new Date().toISOString(),
        lastActive: new Date().toISOString(),
      },
    ],
  })
  render(<McpOnlineClients />)
  expect(await screen.findByText('claude-code 2.1.0')).toBeVisible()
  expect(screen.getByText(/claude · 进程 4242 · 最近活动/)).toBeVisible()
  const before = calls('GetMCPStatus').length
  emitMcpState(4)
  expect(calls('GetMCPStatus')).toHaveLength(before)
  status = mcpStatus({ revision: 6, clients: [{ ...status.clients[0], id: 2, name: undefined, program: undefined }] })
  emitMcpState(6)
  expect(await screen.findByText('未报名称的客户端')).toBeVisible()
  expect(screen.getByText(/未知程序/)).toBeVisible()

  wails.handlers.set('DisconnectMCPClients', () => (status = mcpStatus({ revision: 7 })))
  await user.click(screen.getByRole('button', { name: '全部断开' }))
  expect(await screen.findByText('没有在线的客户端')).toBeVisible()
  expect(screen.getByRole('button', { name: '全部断开' })).toBeDisabled()
})

test('迟到的旧快照不覆盖新的', async () => {
  status = mcpStatus({ revision: 3, clients: [] })
  render(<McpOnlineClients />)
  await waitFor(() => expect(useMcp.getState().status?.revision).toBe(3))
  act(() => useMcp.setState({ status: mcpStatus({ revision: 9 }) }))
  status = mcpStatus({ revision: 8 })
  emitMcpState(10)
  await waitFor(() => expect(calls('GetMCPStatus').length).toBeGreaterThan(1))
  expect(useMcp.getState().status?.revision).toBe(9)
})

test('本机 HTTP 端点：端口失焦时保存，无效时提示；监听时复制地址与 token', async () => {
  const user = userEvent.setup()
  render(<McpHttp />)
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
  await user.click(await screen.findByRole('button', { name: '复制 token' }))
  expect(await navigator.clipboard.readText()).toBe('tok-123')
  await user.click(screen.getByRole('button', { name: '复制地址' }))
  expect(await navigator.clipboard.readText()).toBe('http://127.0.0.1:9000/mcp')
})

test('MCP 关着时说明本机 HTTP 端点还没监听；socket 被另一个实例占用时提示', async () => {
  config = { mcpEnabled: true, mcpHttpEnabled: true, mcpHttpPort: 8899 }
  status = mcpStatus({ enabled: false })
  const { unmount } = render(<McpHttp />)
  expect(await screen.findByText('开启 MCP 后才会监听。')).toBeVisible()
  unmount()

  useMcp.setState({ status: null })
  status = mcpStatus({ socket: { state: 'in_use', error: 'MCP 已由另一个 Sniffy 实例提供' } })
  render(<McpAccess />)
  expect(await screen.findByRole('alert')).toHaveTextContent('MCP 已由另一个 Sniffy 实例提供，本实例不接受中继的连接；它关闭 MCP 或退出后由本实例接手，异常退出时要在这里重新开启 MCP。')
})

test('同时挂着的分节只订阅一份 mcp_state，全部卸载后取消', async () => {
  const { unmount } = render(
    <>
      <McpAccess />
      <McpOnlineClients />
    </>,
  )
  await waitFor(() => expect(useMcp.getState().status).not.toBeNull())
  expect(wails.listeners.get('mcp_state')?.size).toBe(1)
  unmount()
  expect(wails.listeners.get('mcp_state')?.size).toBe(0)
})

test('「允许管理全部规则与插件」即时写入配置', async () => {
  const user = userEvent.setup()
  config = { ...config, mcpManageAll: true }
  render(<McpAccess />)
  const toggle = await screen.findByRole('switch', { name: '允许管理全部规则与插件' })
  await waitFor(() => expect(toggle).toBeChecked())
  await user.click(toggle)
  expect(calls('UpdateConfig').map(([, patch]) => patch)).toEqual([{ mcpManageAll: false }])
})

test('MCP 活动列出最近的修改，修订号变了才重新查询', async () => {
  const entry = (patch: Partial<MCPActivityEntry>): MCPActivityEntry => ({
    time: new Date().toISOString(),
    client: 'claude-code',
    clientVersion: '2.1.0',
    transport: 'socket',
    pid: 4242,
    tool: 'create_rule',
    args: '{"name":"mock"}',
    result: 'ok',
    objects: ['rule-1'],
    ...patch,
  })
  let activity: MCPActivityEntry[] = []
  wails.handlers.set('GetMCPActivity', () => activity)
  status = mcpStatus({ revision: 2 })
  render(<McpActivity />)
  expect(await screen.findByText('还没有修改记录')).toBeVisible()
  activity = [entry({ tool: 'delete_rule', result: 'declined', objects: undefined, transport: 'http', pid: undefined }), entry({})]
  emitMcpState(2)
  expect(calls('GetMCPActivity')).toHaveLength(1)
  status = mcpStatus({ revision: 3 })
  emitMcpState(3)
  expect(await screen.findByText('delete_rule')).toBeVisible()
  expect(screen.getByText('已拒绝')).toBeVisible()
  expect(screen.getByText('claude-code 2.1.0 · http · 对象 —')).toBeVisible()
  expect(screen.getByText('claude-code 2.1.0 · socket · 进程 4242 · 对象 rule-1')).toBeVisible()
})
