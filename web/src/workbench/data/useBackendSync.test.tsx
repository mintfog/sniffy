import { act, renderHook, waitFor } from '@testing-library/react'
import { beforeEach, expect, test, vi } from 'vitest'
import { bridgeName, deferred, resetWails, wails } from '@/test/wails'
import { useAppStore } from '@/store'
import type { HttpSession, WebSocketMessage, WebSocketSession } from '@/types'
import { discardPendingSessions, flushSessions, forgetSession, resetSessionSync } from './sessionBatch'
import { useBackendSync } from './useBackendSync'

function http(id: string, status: HttpSession['status'] = 'pending', seq = 1): HttpSession {
  return {
    id,
    seq,
    status,
    request: {
      id,
      method: 'GET',
      url: `https://example.com/${id}`,
      headers: {},
      size: 0,
      timestamp: '2026-10-08T10:00:00Z',
      clientIP: '',
      host: 'example.com',
      path: `/${id}`,
      protocol: 'https',
    },
  }
}

function wsMessage(id: string): WebSocketMessage {
  return { id, sessionId: 'w', type: 'text', direction: 'inbound', data: id, timestamp: '2026-10-08T10:00:00Z', size: 1 }
}

function wsSession(messageCount: number, seq = 1): WebSocketSession {
  return { id: 'w', seq, url: 'wss://example.com/', status: 'open', startTime: '2026-10-08T10:00:00Z', messageCount, totalSize: 0, messages: [] }
}

const emit = (name: string, data: unknown) => wails.listeners.get(name)?.forEach((listener) => listener({ data }))
const httpIds = () => useAppStore.getState().sessions.map((s) => s.id)

beforeEach(() => {
  resetWails()
  resetSessionSync()
  useAppStore.getState().clearAllData()
  for (const name of ['GetSessions', 'GetWSSessions', 'GetStreamSessions']) {
    wails.handlers.set(name, () => ({ data: [], total: 0 }))
  }
})

test('启动回填按后端容量取全量', async () => {
  wails.handlers.set('GetSessionCounts', () => ({ httpCapacity: 3, webSocketCapacity: 4, streamCapacity: 5 }))
  renderHook(() => useBackendSync())
  await waitFor(() => expect(useAppStore.getState().isConnected).toBe(true))
  expect(wails.call).toHaveBeenCalledWith(bridgeName('GetSessions'), 1, 3)
  expect(wails.call).toHaveBeenCalledWith(bridgeName('GetWSSessions'), 1, 4)
  expect(wails.call).toHaveBeenCalledWith(bridgeName('GetStreamSessions'), 1, 5)
})

test('一批推送合并成一次写入，新会话按到达顺序排在前面', () => {
  renderHook(() => useBackendSync())
  const writes = vi.fn()
  const unsubscribe = useAppStore.subscribe(writes)
  emit('flow_started', { ...http('a'), floor: 1 })
  emit('flow_started', { ...http('b'), floor: 1 })
  emit('flow_completed', { ...http('a', 'completed'), floor: 1 })
  expect(httpIds()).toEqual([])

  act(() => flushSessions())
  unsubscribe()
  expect(writes).toHaveBeenCalledTimes(1)
  expect(httpIds()).toEqual(['b', 'a'])
  expect(useAppStore.getState().sessions[1].status).toBe('completed')
})

test('推送带来的下限删掉已淘汰的会话，迟到的旧推送不再写入，重新入库的照常出现', () => {
  renderHook(() => useBackendSync())
  emit('flow_started', { ...http('a', 'pending', 1), floor: 1 })
  emit('flow_started', { ...http('b', 'pending', 2), floor: 1 })
  act(() => flushSessions())
  expect(httpIds()).toEqual(['b', 'a'])

  emit('flow_started', { ...http('c', 'pending', 3), floor: 2 })
  emit('flow_updated', { ...http('a', 'pending', 1), floor: 1 })
  act(() => flushSessions())
  expect(httpIds()).toEqual(['c', 'b'])
  expect(useAppStore.getState().sessions[0]).not.toHaveProperty('floor')

  emit('flow_completed', { ...http('a', 'completed', 4), floor: 3 })
  act(() => flushSessions())
  expect(httpIds()).toEqual(['a', 'c'])
  expect(useAppStore.getState().sessions[0].status).toBe('completed')
})

test('推送之外的下限变化也删掉会话', () => {
  renderHook(() => useBackendSync())
  emit('flow_started', { ...http('a', 'pending', 1), floor: 1 })
  emit('ws_message', { session: wsSession(0, 1), retained: 0, floor: 1 })
  act(() => flushSessions())

  emit('session_floors', { http: 2, webSocket: 2, stream: 1 })
  act(() => flushSessions())
  expect(httpIds()).toEqual([])
  expect(useAppStore.getState().webSocketSessions).toEqual([])
})

test('回填结果按取页期间已送达的下限过滤', async () => {
  const page = deferred<unknown>()
  wails.handlers.set('GetSessions', () => page.promise)
  renderHook(() => useBackendSync())
  await waitFor(() => expect(wails.call).toHaveBeenCalledWith(bridgeName('GetSessions'), 1, 5000))

  emit('flow_started', { ...http('c', 'pending', 3), floor: 2 })
  await act(async () => page.resolve({ data: [http('b', 'pending', 2), http('a', 'completed', 1)], total: 2, floor: 1 }))
  expect(httpIds()).not.toContain('a')
  act(() => flushSessions())
  expect(httpIds()).toEqual(['c', 'b'])
})

test('同一批内的 WS 增量逐条累加，不误判跳号', () => {
  renderHook(() => useBackendSync())
  emit('ws_message', { session: wsSession(1), message: wsMessage('m1'), retained: 10, floor: 1 })
  emit('ws_message', { session: wsSession(2), message: wsMessage('m2'), retained: 10, floor: 1 })
  act(() => flushSessions())
  expect(useAppStore.getState().webSocketSessions[0].messages.map((m) => m.id)).toEqual(['m1', 'm2'])
  expect(wails.call).not.toHaveBeenCalledWith(bridgeName('GetWSSession'), 'w')
})

test('淘汰后重新入库的 WS 会话接着原有的消息历史', () => {
  renderHook(() => useBackendSync())
  emit('ws_message', { session: wsSession(1, 1), message: wsMessage('m1'), retained: 10, floor: 1 })
  act(() => flushSessions())

  emit('ws_message', { session: wsSession(2, 3), message: wsMessage('m2'), retained: 10, floor: 2 })
  act(() => flushSessions())
  const [session] = useAppStore.getState().webSocketSessions
  expect(session.seq).toBe(3)
  expect(session.messages.map((m) => m.id)).toEqual(['m1', 'm2'])
})

test('本地删掉的会话，删除前发出的推送不写回，后端重新存入的照常出现', () => {
  renderHook(() => useBackendSync())
  emit('flow_started', { ...http('a', 'pending', 1), floor: 1 })
  emit('ws_message', { session: wsSession(1, 1), message: wsMessage('m1'), retained: 10, floor: 1 })
  act(() => flushSessions())

  emit('flow_completed', { ...http('a', 'completed', 1), floor: 1 })
  forgetSession('sessions', 'a')
  forgetSession('webSocketSessions', 'w')
  act(() => {
    useAppStore.getState().removeSession('a')
    useAppStore.getState().removeWebSocketSession('w')
  })
  emit('ws_message', { session: wsSession(2, 1), message: wsMessage('m2'), retained: 10, floor: 1 })
  act(() => flushSessions())
  expect(httpIds()).toEqual([])
  expect(useAppStore.getState().webSocketSessions).toEqual([])

  emit('flow_completed', { ...http('a', 'completed', 2), floor: 1 })
  act(() => flushSessions())
  expect(httpIds()).toEqual(['a'])
})

test('丢弃后，清空前到达的推送不再写入', () => {
  renderHook(() => useBackendSync())
  emit('flow_started', { ...http('a'), floor: 1 })
  discardPendingSessions()
  act(() => flushSessions())
  expect(httpIds()).toEqual([])
})
