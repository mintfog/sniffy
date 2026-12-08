import { useEffect } from 'react'
import { Events } from '@wailsio/runtime'
import { useAppStore } from '@/store'
import { Bridge, type HttpSessionEvent, type SessionFloors } from '@/lib/bridge'
import type { HttpSession, WebSocketSession, StreamSession, WsDelta, StreamDelta } from '@/types'
import { acceptsRefetch, createRefetcher, mergeStreamDelta, mergeWsDelta } from './delta'
import { acceptPage, peekSession, queueUpsert, raiseFloor, resetSessionSync } from './sessionBatch'

/**
 * 后端实时同步（Wails v3）。
 *
 * 挂载时：
 *   1. 按后端容量取回已有会话回填 store（GetSessionCounts + GetSessions），成功即标记 isConnected=true；
 *      失败（非 Wails 环境，如浏览器预览）则保持未连接 → 工作台展示空表。
 *   2. 读取录制开关状态。
 *   3. 订阅引擎事件总线转发来的 Wails 事件，按 id upsert 会话：
 *        - flow_started / flow_updated / flow_completed → 会话摘要，不带正文（正文见 ./sessionBodies）
 *        - ws_message / stream_message                  → 增量（见 ./delta），只带新增的那条消息
 *        - session_floors                               → 推送之外变化的存储下限（调小容量、清空）
 *      推送与回填都带着存储的序号下限，序号低于下限的会话已被后端淘汰，从列表删掉；
 *      变更经 ./sessionBatch 合批写进 store。
 *
 * store 约定 newest-first；新会话 prepend，已存在的 patch。useTraffic 再按时间正序展示。
 */
export function useBackendSync() {
  useEffect(() => {
    let alive = true
    const store = useAppStore.getState()

    const applyHttpEvent = (e: HttpSessionEvent) => {
      if (!e?.id) return
      const { floor, ...session } = e
      raiseFloor('sessions', floor)
      queueUpsert('sessions', session)
    }
    const upsertWs = (s: WebSocketSession) => {
      if (s?.id) queueUpsert('webSocketSessions', s)
    }
    const upsertStream = (s: StreamSession) => {
      if (s?.id) queueUpsert('streamSessions', s)
    }
    const applyFloors = (f: SessionFloors) => {
      if (!f) return
      raiseFloor('sessions', f.http)
      raiseFloor('webSocketSessions', f.webSocket)
      raiseFloor('streamSessions', f.stream)
    }

    // 丢帧后整条重拉（后端始终留着完整会话）。
    const refetchWs = createRefetcher(Bridge.getWSSession)
    const refetchStream = createRefetcher(Bridge.getStreamSession)

    // 重拉的结果落地之前可能已经有更新的增量合进去了，覆盖前先比一次（见 acceptsRefetch）：
    // 直接盖会把刚收到的帧丢掉，还会把 messageCount 拨回去，让下一条增量再判一次跳号。
    const applyRefetchedWs = (s: WebSocketSession) => {
      if (acceptsRefetch(peekSession('webSocketSessions', s.id), s)) upsertWs(s)
    }
    const applyRefetchedStream = (s: StreamSession) => {
      if (acceptsRefetch(peekSession('streamSessions', s.id), s)) upsertStream(s)
    }

    const applyWsDelta = (d: WsDelta) => {
      if (!d?.session?.id) return
      raiseFloor('webSocketSessions', d.floor)
      const prev = peekSession('webSocketSessions', d.session.id)
      const { session, gap } = mergeWsDelta(prev, d)
      upsertWs(session)
      if (gap) refetchWs(session.id, applyRefetchedWs)
    }
    const applyStreamDelta = (d: StreamDelta) => {
      if (!d?.session?.id) return
      raiseFloor('streamSessions', d.floor)
      const prev = peekSession('streamSessions', d.session.id)
      const { session, gap } = mergeStreamDelta(prev, d)
      upsertStream(session)
      if (gap) refetchStream(session.id, applyRefetchedStream)
    }

    // 1. 初次回填 + 标记连接。按容量取全量：列表之后只靠下限删减，回填少取的那部分会一直缺着。
    Bridge.getSessionCounts()
      .then((counts) => {
        // 1a. HTTP 会话
        Bridge.getSessions(1, counts.httpCapacity)
          .then((page) => {
            if (!alive) return
            if (page?.data) store.setSessions(acceptPage('sessions', page))
            store.setConnected(true)
          })
          .catch(() => {})
        // 1b. WebSocket 会话（实时帧另经 ws_message 增量推送）
        Bridge.getWSSessions(1, counts.webSocketCapacity)
          .then((page) => {
            if (alive && page?.data) store.setWebSocketSessions(acceptPage('webSocketSessions', page))
          })
          .catch(() => {})
        // 1c. 流式会话（SSE / gRPC / 分块流；实时消息另经 stream_message 增量推送）
        Bridge.getStreamSessions(1, counts.streamCapacity)
          .then((page) => {
            if (alive && page?.data) store.setStreamSessions(acceptPage('streamSessions', page))
          })
          .catch(() => {})
      })
      .catch(() => {
        // 非 Wails 环境：保持未连接，工作台展示空表。
      })

    // 2. 录制状态
    Bridge.isRecording()
      .then((r) => alive && store.setRecording(r))
      .catch(() => {})

    // 3. 订阅事件（非 Wails 环境下 Events.On 不会触发，无害）
    const offs: Array<() => void> = []
    try {
      offs.push(Events.On('flow_started', (e) => applyHttpEvent(e.data as HttpSessionEvent)))
      offs.push(Events.On('flow_updated', (e) => applyHttpEvent(e.data as HttpSessionEvent)))
      offs.push(Events.On('flow_completed', (e) => applyHttpEvent(e.data as HttpSessionEvent)))
      offs.push(Events.On('ws_message', (e) => applyWsDelta(e.data as WsDelta)))
      offs.push(Events.On('stream_message', (e) => applyStreamDelta(e.data as StreamDelta)))
      offs.push(Events.On('session_floors', (e) => applyFloors(e.data as SessionFloors)))
    } catch {
      // ignore: runtime 不可用
    }

    return () => {
      alive = false
      resetSessionSync()
      for (const off of offs) {
        try {
          off()
        } catch {
          /* ignore */
        }
      }
    }
  }, [])
}

/** 单条会话带着正文预览，列表只存摘要。 */
function withoutBodies(s: HttpSession): HttpSession {
  return {
    ...s,
    request: { ...s.request, body: undefined },
    response: s.response && { ...s.response, body: undefined },
  }
}

/**
 * 只查询导入的 ID，限制并发以控制正文快照的内存开销。
 * WS 导入事件只有元数据，已有记录也需要补齐消息；HTTP 保留已到达的事件。
 * isStale 防止清空后迟到的快照写回列表。
 */
export async function backfillImported(ids: string[], isStale: () => boolean): Promise<void> {
  let next = 0
  const fill = async () => {
    while (next < ids.length) {
      if (isStale()) return
      const id = ids[next++]
      if (peekSession('sessions', id)) continue
      try {
        const http = await Bridge.getSession(id)
        if (isStale()) return
        const ws = http ? null : await Bridge.getWSSession(id)
        if (isStale()) return
        if (http) {
          if (!peekSession('sessions', id)) queueUpsert('sessions', withoutBodies(http))
        } else if (ws && acceptsRefetch(peekSession('webSocketSessions', id), ws)) {
          queueUpsert('webSocketSessions', ws)
        }
      } catch {
        // 一条查询失败不阻断其它导入记录的回填。
      }
    }
  }
  await Promise.all(Array.from({ length: Math.min(8, ids.length) }, fill))
}
