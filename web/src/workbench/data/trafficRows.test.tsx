import { expect, test } from 'vitest'
import type { HttpSession } from '@/types'
import type { PausedFlow } from '@/workbench/views/breakpoints/model'
import { TrafficRows } from './trafficRows'

function http(id: string, second: number, status: HttpSession['status'] = 'pending'): HttpSession {
  return {
    id,
    seq: second + 1,
    status,
    request: {
      id,
      method: 'GET',
      url: `https://example.com/${id}`,
      headers: {},
      size: 0,
      timestamp: `2026-10-08T10:00:${String(second).padStart(2, '0')}Z`,
      clientIP: '',
      host: 'example.com',
      path: `/${id}`,
      protocol: 'https',
    },
  }
}

test('没变的会话复用上次转好的行', () => {
  const rows = new TrafficRows()
  const a = http('a', 1)
  const b = http('b', 2)
  const first = rows.build([b, a], [], [])
  const second = rows.build([b, { ...a, status: 'completed' }], [], [])
  expect(second[1]).toBe(first[1])
  expect(second[0]).not.toBe(first[0])
  expect(second[0].state).toBe('completed')
})

test('行号取会话的入库序号，淘汰最旧的会话后其余行原样复用', () => {
  const rows = new TrafficRows()
  const [a, b, c, d] = ['a', 'b', 'c', 'd'].map((id, i) => http(id, i))
  const first = rows.build([c, b, a], [], [])
  expect(first.map((r) => [r.id, r.seq])).toEqual([['a', 1], ['b', 2], ['c', 3]])

  const second = rows.build([d, c, b], [], [])
  expect(second.map((r) => [r.id, r.seq])).toEqual([['b', 2], ['c', 3], ['d', 4]])
  expect(second[0]).toBe(first[1])
})

test('暂停的行叠加断点状态，缓存里的行保持原样', () => {
  const rows = new TrafficRows()
  const a = http('a', 1)
  const paused = [{ id: 'a', executions: [] }] as unknown as PausedFlow[]
  const withBreakpoint = rows.build([a], [], paused)
  expect(withBreakpoint[0].paused).toBe(true)
  expect(rows.build([a], [], [])[0].paused).toBeUndefined()
})
