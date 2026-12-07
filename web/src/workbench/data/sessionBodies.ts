/**
 * 会话正文按需取。列表与推送只带摘要，详情、复制与构造器的响应用到正文时再取一次单条会话。
 *
 * 同一会话在同一正文版本（见 bodyRevision）下正文不变。按「id + 版本」缓存最近几条，
 * 请求区、响应区与构造器的提示条要同一条时只取一次。
 */
import { useEffect, useState } from 'react'
import { Bridge } from '@/lib/bridge'
import type { TrafficRow } from '../lib/types'

export interface SessionBodies {
  req?: string
  res?: string
}

interface Entry {
  promise: Promise<SessionBodies>
  value?: SessionBodies
}

const CACHE_SIZE = 8
const cache = new Map<string, Entry>()

type RevisionOf = Pick<TrafficRow, 'state' | 'status'>

/**
 * 会话正文的版本：进行中只有请求正文，完成后两侧定稿。流式会话收到响应头时会重新发布经插件、
 * 规则改写后的请求，状态却仍是进行中，所以还要看是否已有响应。
 */
export const bodyRevision = (row: RevisionOf) => `${row.state}\n${row.status !== undefined}`

type BodyKey = Pick<TrafficRow, 'id'> & RevisionOf

const keyOf = (row: BodyKey) => `${row.id}\n${bodyRevision(row)}`

export function fetchSessionBodies(row: BodyKey): Promise<SessionBodies> {
  const key = keyOf(row)
  const hit = cache.get(key)
  if (hit) {
    cache.delete(key)
    cache.set(key, hit)
    return hit.promise
  }
  const entry: Entry = {
    promise: Bridge.getSession(row.id).then(
      (s) => {
        entry.value = { req: s?.request.body, res: s?.response?.body }
        return entry.value
      },
      (err: unknown) => {
        if (cache.get(key) === entry) cache.delete(key)
        throw err
      },
    ),
  }
  cache.set(key, entry)
  if (cache.size > CACHE_SIZE) cache.delete(cache.keys().next().value!)
  return entry.promise
}

/** 测试用：清空缓存，避免用例之间串用正文。 */
export function resetSessionBodies() {
  cache.clear()
}

export interface LoadedBodies extends SessionBodies {
  loading: boolean
}

/** 取 row 的正文。WebSocket 行没有正文；取失败时按没有正文展示。 */
export function useSessionBodies(row: TrafficRow | undefined): LoadedBodies {
  const id = row?.kind === 'http' ? row.id : undefined
  const state = row?.state
  const status = row?.status
  const key = id && state ? keyOf({ id, state, status }) : ''
  const [loaded, setLoaded] = useState<{ key: string; bodies: SessionBodies }>()

  useEffect(() => {
    if (!id || !state) return
    let alive = true
    const done = (bodies: SessionBodies) => {
      if (alive) setLoaded({ key: keyOf({ id, state, status }), bodies })
    }
    fetchSessionBodies({ id, state, status }).then(done, () => done({}))
    return () => {
      alive = false
    }
  }, [id, state, status])

  if (!key) return { loading: false }
  const bodies = loaded?.key === key ? loaded.bodies : cache.get(key)?.value
  return bodies ? { ...bodies, loading: false } : { loading: true }
}
