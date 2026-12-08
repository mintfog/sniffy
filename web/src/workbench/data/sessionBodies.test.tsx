import { renderHook, waitFor } from '@testing-library/react'
import { beforeEach, expect, test } from 'vitest'
import { bridgeName, deferred, resetWails, wails } from '@/test/wails'
import type { HttpSession } from '@/types'
import { toRowFromHttp } from '../lib/format'
import type { TrafficRow } from '../lib/types'
import { fetchSessionBodies, resetSessionBodies, useSessionBodies } from './sessionBodies'

function session(id: string, req: string, res?: string): HttpSession {
  return {
    id,
    seq: 1,
    status: res === undefined ? 'pending' : 'completed',
    request: {
      id,
      method: 'POST',
      url: `https://example.test/${id}`,
      headers: {},
      body: req,
      size: req.length,
      timestamp: '2026-12-06T08:00:00Z',
      clientIP: '',
      host: 'example.test',
      path: `/${id}`,
      protocol: 'https',
    },
    response:
      res === undefined
        ? undefined
        : {
            id: `${id}r`,
            requestId: id,
            status: 200,
            statusText: 'OK',
            headers: {},
            body: res,
            timestamp: '2026-12-06T08:00:01Z',
            size: res.length,
            responseTime: 1,
          },
  }
}

const getSessionCalls = () => wails.call.mock.calls.filter(([name]) => name === bridgeName('GetSession'))

beforeEach(() => {
  resetWails()
  resetSessionBodies()
})

test('同一会话同一状态只取一次，状态变了重新取', async () => {
  let stage: 'pending' | 'done' = 'pending'
  wails.handlers.set('GetSession', id =>
    stage === 'pending' ? session(id as string, 'q') : session(id as string, 'q', 'r')
  )
  const [a, b] = await Promise.all([
    fetchSessionBodies({ id: 'x', state: 'pending' }),
    fetchSessionBodies({ id: 'x', state: 'pending' }),
  ])
  expect(a).toEqual({ req: 'q', res: undefined })
  expect(b).toBe(a)
  expect(getSessionCalls()).toHaveLength(1)

  stage = 'done'
  expect(await fetchSessionBodies({ id: 'x', state: 'completed' })).toEqual({ req: 'q', res: 'r' })
  expect(getSessionCalls()).toHaveLength(2)
})

test('流式会话收到响应头后重新取，请求正文换成改写后的', async () => {
  let req = 'original'
  wails.handlers.set('GetSession', id => session(id as string, req))
  expect(await fetchSessionBodies({ id: 'x', state: 'pending' })).toEqual({ req: 'original', res: undefined })

  req = 'rewritten'
  expect(await fetchSessionBodies({ id: 'x', state: 'pending', status: 200 })).toEqual({ req: 'rewritten', res: undefined })
  expect(getSessionCalls()).toHaveLength(2)
})

test('取失败不留缓存，下次重新取', async () => {
  let fail = true
  wails.handlers.set('GetSession', id => (fail ? Promise.reject(new Error('gone')) : session(id as string, 'q', 'r')))
  await expect(fetchSessionBodies({ id: 'x', state: 'completed' })).rejects.toThrow('gone')
  fail = false
  expect(await fetchSessionBodies({ id: 'x', state: 'completed' })).toEqual({ req: 'q', res: 'r' })
  expect(getSessionCalls()).toHaveLength(2)
})

test('缓存只留最近用过的几条', async () => {
  wails.handlers.set('GetSession', id => session(id as string, String(id), ''))
  await fetchSessionBodies({ id: 'first', state: 'completed' })
  for (let i = 0; i < 8; i++) await fetchSessionBodies({ id: `n${i}`, state: 'completed' })
  expect(getSessionCalls()).toHaveLength(9)
  await fetchSessionBodies({ id: 'n7', state: 'completed' })
  expect(getSessionCalls()).toHaveLength(9)
  await fetchSessionBodies({ id: 'first', state: 'completed' })
  expect(getSessionCalls()).toHaveLength(10)
})

const row = (id: string): TrafficRow => toRowFromHttp(session(id, '', ''), 1)

test('取到之前显示加载中，换行后不沿用上一行的正文', async () => {
  const gate = deferred<HttpSession>()
  wails.handlers.set('GetSession', id => (id === 'x' ? session('x', 'qx', 'rx') : gate.promise))
  const { result, rerender } = renderHook(({ r }) => useSessionBodies(r), {
    initialProps: { r: row('x') },
  })
  expect(result.current).toEqual({ loading: true })
  await waitFor(() => expect(result.current).toEqual({ req: 'qx', res: 'rx', loading: false }))

  rerender({ r: row('y') })
  expect(result.current).toEqual({ loading: true })
  gate.resolve(session('y', 'qy', 'ry'))
  await waitFor(() => expect(result.current).toEqual({ req: 'qy', res: 'ry', loading: false }))
})

test('WebSocket 行不取正文，取失败按没有正文展示', async () => {
  wails.handlers.set('GetSession', () => Promise.reject(new Error('gone')))
  const ws = renderHook(() => useSessionBodies({ ...row('x'), kind: 'ws' }))
  expect(ws.result.current).toEqual({ loading: false })
  expect(getSessionCalls()).toHaveLength(0)

  const http = renderHook(() => useSessionBodies(row('x')))
  await waitFor(() => expect(http.result.current).toEqual({ loading: false }))
})
