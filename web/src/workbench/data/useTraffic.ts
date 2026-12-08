import { useCallback, useMemo, useState } from 'react'
import { useAppStore, usePausedFlows, useSessions, useWebSocketSessions } from '@/store'
import { Bridge } from '@/lib/bridge'
import type { TrafficRow } from '../lib/types'
import { TrafficRows } from './trafficRows'

/**
 * 流量数据源（工作台专用）：把 store 里的真实会话（WS 推送 / 轮询填充）
 * 统一成 TrafficRow（oldest-first，新请求追加到列表底部）。
 */
export function useTraffic() {
  const httpSessions = useSessions()
  const wsSessions = useWebSocketSessions()
  const paused = usePausedFlows()
  const [cache] = useState(() => new TrafficRows())

  const rows = useMemo<TrafficRow[]>(
    () => cache.build(httpSessions, wsSessions, paused),
    [cache, httpSessions, wsSessions, paused],
  )

  /** 按 id 删除若干行（按 kind 分发到 store） */
  const removeRows = useCallback(
    (ids: ReadonlySet<string>) => {
      if (ids.size === 0) return
      const { removeSession, removeWebSocketSession } = useAppStore.getState()
      for (const row of rows) {
        if (!ids.has(row.id)) continue
        if (row.kind === 'ws') {
          removeWebSocketSession(row.id)
        } else {
          removeSession(row.id)
          // 同步删除后端会话(否则下次回填会重新出现)；WS 暂无后端删除接口,仅本地移除。
          Bridge.deleteSession(row.id).catch(() => {})
        }
      }
    },
    [rows],
  )

  return { rows, removeRows }
}
