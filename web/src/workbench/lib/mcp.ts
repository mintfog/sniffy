import { useEffect, useState } from 'react'
import { create } from 'zustand'
import { Events } from '@wailsio/runtime'
import {
  Bridge,
  type AppConfig,
  type MCPActivityEntry,
  type MCPCatalog,
  type MCPClientConfig,
  type MCPStatus,
} from '@/lib/bridge'
import { pollSnapshot } from './snapshotSync'

/** 回查间隔：客户端的最近活动不发事件，靠回查刷新。 */
export const MCP_SYNC_MS = 5000

export type McpConfig = Pick<
  AppConfig,
  | 'mcpEnabled'
  | 'mcpAllowModify'
  | 'mcpAllowNetwork'
  | 'mcpRevealSecrets'
  | 'mcpHttpEnabled'
  | 'mcpHttpPort'
>

interface McpState {
  status: MCPStatus | null
  config: McpConfig | null
  /** 最近的修改记录，最新的在前。 */
  activity: MCPActivityEntry[]
  catalog: MCPCatalog | null
  /** 本机各客户端的配置状态；取不到中继的安装位置时为空数组。 */
  clientConfigs: MCPClientConfig[] | null
}

/** MCP 页与状态栏共享的 MCP 状态。 */
export const useMcp = create<McpState>(() => ({
  status: null,
  config: null,
  activity: [],
  catalog: null,
  clientConfigs: null,
}))

export const errorText = (e: unknown) => (e instanceof Error ? e.message : String(e))

/** MCP 是否开着：按本地设置显示（开关的结果是确定的），设置还没读到时看服务端状态。 */
export function selectMcpOn(s: McpState): boolean {
  return s.config?.mcpEnabled ?? s.status?.enabled ?? false
}

/** 查询结果、调用返回值与 mcp_state 通知先后不定，不采纳修订号更旧的快照；同一修订号的更新最近活动。 */
export function acceptMcpStatus(next: MCPStatus) {
  useMcp.setState((s) => (s.status && next.revision < s.status.revision ? s : { status: next }))
}

function refreshMcpStatus(): Promise<void> {
  return Bridge.getMCPStatus()
    .then(acceptMcpStatus)
    .catch(() => {})
}

/** 开关的结果是确定的，按本地值显示：连续点击时返回值可能乱序，用返回值回填会让开关跳回旧值。 */
export function updateMcpConfig(patch: McpConfig) {
  useMcp.setState((s) => ({ config: s.config && { ...s.config, ...patch } }))
  return Bridge.updateConfig(patch)
}

export function refreshClientConfigs(): Promise<void> {
  return Bridge.getMCPClientConfigs()
    .then((list) => useMcp.setState({ clientConfigs: list ?? [] }))
    .catch(() => useMcp.setState({ clientConfigs: [] }))
}

/** 写入失败时调用会 reject，配置可能已部分改动，照样重新检测一次。 */
export function writeClientConfig(id: MCPClientConfig['id']): Promise<void> {
  return Bridge.writeMCPClientConfig(id).then(
    (list) => useMcp.setState({ clientConfigs: list ?? [] }),
    async (e: unknown) => {
      await refreshClientConfigs()
      throw e
    },
  )
}

/** 写入要求中继已在固定位置，所以先装中继；开启 MCP 放在最后，写入失败时 MCP 保持原样。 */
export async function connectClient(id: MCPClientConfig['id']): Promise<void> {
  if (useMcp.getState().status?.relay.state === 'missing') acceptMcpStatus(await Bridge.installMCPRelay())
  await writeClientConfig(id)
  if (!useMcp.getState().config?.mcpEnabled) await updateMcpConfig({ mcpEnabled: true })
}

export function useRelayInstall() {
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

/** 引用计数的订阅：同时挂着的只启动一份，全部卸载后停止。 */
function shared(start: () => () => void) {
  let count = 0
  let stop: (() => void) | null = null
  return () => {
    if (count++ === 0) stop = start()
    return () => {
      if (--count === 0) {
        stop?.()
        stop = null
      }
    }
  }
}

const watchStatus = shared(() => {
  void refreshMcpStatus()
  return Events.On('mcp_state', (e: { data?: { revision?: number } }) => {
    const current = useMcp.getState().status?.revision ?? -1
    if ((e.data?.revision ?? Infinity) > current) void refreshMcpStatus()
  })
})

/**
 * 只随 mcp_state 通知刷新的状态，供常驻的状态栏使用。不定时回查：状态里的中继比对要读两份可执行文件，
 * 常驻回查的代价不值得。
 */
export function useMcpStatus(): MCPStatus | null {
  useEffect(watchStatus, [])
  return useMcp((s) => s.status)
}

function refreshActivity() {
  Bridge.getMCPActivity()
    .then((list) => useMcp.setState({ activity: list ?? [] }))
    .catch(() => {})
}

const syncPage = shared(() => {
  Bridge.getConfig()
    .then((c) =>
      useMcp.setState({
        config: {
          mcpEnabled: c.mcpEnabled,
          mcpAllowModify: c.mcpAllowModify,
          mcpAllowNetwork: c.mcpAllowNetwork,
          mcpRevealSecrets: c.mcpRevealSecrets,
          mcpHttpEnabled: c.mcpHttpEnabled,
          mcpHttpPort: c.mcpHttpPort,
        },
      }),
    )
    .catch(() => {})
  if (!useMcp.getState().catalog) {
    Bridge.getMCPCatalog()
      .then((catalog) => useMcp.setState({ catalog }))
      .catch(() => {})
  }
  void refreshClientConfigs()
  refreshActivity()
  // 记录不单独推送，修订号变了才重新查询。
  const offActivity = useMcp.subscribe((s, prev) => {
    if (s.status && s.status.revision !== prev.status?.revision) refreshActivity()
  })
  const stopPoll = pollSnapshot(MCP_SYNC_MS, Bridge.getMCPStatus, acceptMcpStatus)
  return () => {
    offActivity()
    stopPoll()
  }
})

/** MCP 页挂这个 hook：在状态通知之外读设置、工具清单、修改记录与本机客户端配置，并定时回查最近活动。 */
export function useMcpSync() {
  useEffect(watchStatus, [])
  useEffect(syncPage, [])
}
