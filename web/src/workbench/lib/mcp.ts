import { useEffect } from 'react'
import { create } from 'zustand'
import { Events } from '@wailsio/runtime'
import { Bridge, type AppConfig, type MCPStatus } from '@/lib/bridge'
import { pollSnapshot } from './snapshotSync'

/** 回查间隔：客户端的最近活动不发事件，靠回查刷新。 */
export const MCP_SYNC_MS = 5000

export type McpConfig = Pick<
  AppConfig,
  | 'mcpEnabled'
  | 'mcpAllowModify'
  | 'mcpAllowNetwork'
  | 'mcpRevealSecrets'
  | 'mcpManageAll'
  | 'mcpHttpEnabled'
  | 'mcpHttpPort'
>

interface McpState {
  status: MCPStatus | null
  config: McpConfig | null
}

/** 设置页 MCP 各分节共享的状态，由 useMcpSync 与后端保持同步。 */
export const useMcp = create<McpState>(() => ({ status: null, config: null }))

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

let subscribers = 0
let stopSync: (() => void) | null = null

function startSync(): () => void {
  Bridge.getConfig()
    .then((c) =>
      useMcp.setState({
        config: {
          mcpEnabled: c.mcpEnabled,
          mcpAllowModify: c.mcpAllowModify,
          mcpAllowNetwork: c.mcpAllowNetwork,
          mcpRevealSecrets: c.mcpRevealSecrets,
          mcpManageAll: c.mcpManageAll,
          mcpHttpEnabled: c.mcpHttpEnabled,
          mcpHttpPort: c.mcpHttpPort,
        },
      }),
    )
    .catch(() => {})
  void refreshMcpStatus()
  const off = Events.On('mcp_state', (e: { data?: { revision?: number } }) => {
    const current = useMcp.getState().status?.revision ?? -1
    if ((e.data?.revision ?? Infinity) > current) void refreshMcpStatus()
  })
  const stopPoll = pollSnapshot(MCP_SYNC_MS, Bridge.getMCPStatus, acceptMcpStatus)
  return () => {
    off()
    stopPoll()
  }
}

/** 设置页 MCP 的各分节都挂这个 hook；同时挂着的只订阅一份，全部卸载后停止。 */
export function useMcpSync() {
  useEffect(() => {
    if (subscribers++ === 0) stopSync = startSync()
    return () => {
      if (--subscribers === 0) {
        stopSync?.()
        stopSync = null
      }
    }
  }, [])
}
