import { renderHook, waitFor } from '@testing-library/react'
import { beforeEach, expect, test } from 'vitest'
import { bridgeName, resetWails, wails } from '@/test/wails'
import type { BodySearch } from '@/lib/bridge'
import type { BodyQuery } from '../lib/searchFilter'
import type { RowState, TrafficRow } from '../lib/types'
import { useBodySearch } from './useBodySearch'

const query: BodyQuery = { key: 'response\ncontains\ntoken', side: 'response', op: 'contains', value: 'token' }

function row(id: string, state: RowState = 'completed', kind: TrafficRow['kind'] = 'http'): TrafficRow {
  return { id, state, kind } as TrafficRow
}

const searches = () =>
  wails.call.mock.calls
    .filter(([name]) => name === bridgeName('SearchSessionBodies'))
    .map(([, q]) => q as BodySearch)

beforeEach(() => {
  resetWails()
})

test('停顿后按条件查询 HTTP 行，结果到达前不判定', async () => {
  wails.handlers.set('SearchSessionBodies', q => (q as BodySearch).ids.filter(id => id === 'a'))
  const rows = [row('a'), row('b'), row('w', 'completed', 'ws')]
  const { result } = renderHook(() => useBodySearch([query], rows))

  expect(result.current?.(query.key, rows[0])).toBeUndefined()
  await waitFor(() => expect(result.current?.(query.key, rows[0])).toBe(true))
  expect(result.current?.(query.key, rows[1])).toBe(false)
  expect(searches()).toEqual([{ side: 'response', op: 'contains', value: 'token', ids: ['a', 'b'] }])
})

test('新到的行与状态变了的行才再查，失败按未命中记下', async () => {
  let fail = false
  wails.handlers.set('SearchSessionBodies', q =>
    fail ? Promise.reject(new Error('busy')) : (q as BodySearch).ids
  )
  let rows = [row('a'), row('b', 'pending')]
  const { result, rerender } = renderHook(() => useBodySearch([query], rows))
  await waitFor(() => expect(result.current?.(query.key, rows[1])).toBe(true))

  fail = true
  rows = [row('a'), row('b'), row('c')]
  rerender()
  // 状态变了的行在重新答复前不沿用旧结果。
  expect(result.current?.(query.key, rows[1])).toBeUndefined()
  await waitFor(() => expect(result.current?.(query.key, rows[2])).toBe(false))
  expect(result.current?.(query.key, rows[0])).toBe(true)
  expect(result.current?.(query.key, rows[1])).toBe(false)
  expect(searches().map(q => q.ids)).toEqual([['a', 'b'], ['b', 'c']])
})

test('进行中的行收到响应头后再查一次请求正文', async () => {
  const reqQuery: BodyQuery = { ...query, key: 'request\ncontains\ntoken', side: 'request' }
  let rewritten = false
  wails.handlers.set('SearchSessionBodies', q => (rewritten ? (q as BodySearch).ids : []))
  let rows = [row('a', 'pending')]
  const { result, rerender } = renderHook(() => useBodySearch([reqQuery], rows))
  await waitFor(() => expect(result.current?.(reqQuery.key, rows[0])).toBe(false))

  rewritten = true
  rows = [{ ...row('a', 'pending'), status: 200 }]
  rerender()
  await waitFor(() => expect(result.current?.(reqQuery.key, rows[0])).toBe(true))
  expect(searches().map(q => q.ids)).toEqual([['a'], ['a']])
})

test('没有正文条件时不查询', async () => {
  const { result } = renderHook(() => useBodySearch([], [row('a')]))
  expect(result.current).toBeUndefined()
  await new Promise(done => setTimeout(done, 300))
  expect(searches()).toEqual([])
})

test('条件在查询途中换走又换回，答复到达后照常判定', async () => {
  const other: BodyQuery = { ...query, key: 'response\ncontains\nother', value: 'other' }
  const pending: Array<() => void> = []
  wails.handlers.set(
    'SearchSessionBodies',
    q => new Promise<string[]>(done => pending.push(() => done((q as BodySearch).ids))),
  )
  const rows = [row('a')]
  let queries = [query]
  const { result, rerender } = renderHook(() => useBodySearch(queries, rows))
  await waitFor(() => expect(pending).toHaveLength(1))

  queries = [other]
  rerender()
  await waitFor(() => expect(pending).toHaveLength(2))
  queries = [query]
  rerender()
  await new Promise(done => setTimeout(done, 300))
  for (const resolve of pending.splice(0)) resolve()

  await waitFor(() => expect(result.current?.(query.key, rows[0])).toBe(true))
})
