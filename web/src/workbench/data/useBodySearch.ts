/**
 * 请求体 / 响应体条件的命中由后端判定（行里没有正文）。按条件记住每条会话的结果，
 * 只为新到的会话和正文版本（见 bodyRevision）变了的会话再问一次。
 */
import { useEffect, useMemo, useRef, useState } from 'react'
import { Bridge } from '@/lib/bridge'
import type { BodyHits, BodyQuery } from '../lib/searchFilter'
import type { TrafficRow } from '../lib/types'
import { bodyRevision } from './sessionBodies'

/** 输入停顿多久才按新条件整表查询，免得每敲一个字都让后端扫一遍所有正文。 */
const DEBOUNCE_MS = 250
/** 每次最多问的会话数，结果分批到达，表格不必等整表扫完。 */
const BATCH = 500

interface Known {
  revision: string
  hit: boolean
}

export function useBodySearch(queries: readonly BodyQuery[], rows: readonly TrafficRow[]): BodyHits | undefined {
  const [active, setActive] = useState<readonly BodyQuery[]>([])
  const results = useRef(new Map<string, Map<string, Known>>())
  const inflight = useRef(new Set<string>())
  const [version, setVersion] = useState(0)

  useEffect(() => {
    const timer = setTimeout(() => setActive(queries), queries.length > 0 ? DEBOUNCE_MS : 0)
    return () => clearTimeout(timer)
  }, [queries])

  useEffect(() => {
    const live = new Set(active.map((q) => q.key))
    for (const key of results.current.keys()) if (!live.has(key)) results.current.delete(key)
    for (const q of active) {
      let known = results.current.get(q.key)
      if (!known) results.current.set(q.key, (known = new Map()))
      // 条件在查询途中被换走又换回时，在途的答复要落进这张表，否则没人再触发下一轮查询。
      if (inflight.current.has(q.key)) continue
      if (known.size > rows.length * 2) {
        const present = new Set(rows.map((r) => r.id))
        for (const id of known.keys()) if (!present.has(id)) known.delete(id)
      }
      const batch = rows.filter((r) => r.kind === 'http' && known.get(r.id)?.revision !== bodyRevision(r)).slice(0, BATCH)
      if (batch.length === 0) continue
      inflight.current.add(q.key)
      Bridge.searchSessionBodies({ side: q.side, op: q.op, value: q.value, ids: batch.map((r) => r.id) })
        // 失败按未命中记下，免得同一批反复重试。
        .catch(() => [] as string[])
        .then((ids) => {
          inflight.current.delete(q.key)
          const map = results.current.get(q.key)
          if (!map) return
          const hits = new Set(ids)
          for (const r of batch) map.set(r.id, { revision: bodyRevision(r), hit: hits.has(r.id) })
          setVersion((v) => v + 1)
        })
    }
  }, [active, rows, version])

  return useMemo<BodyHits | undefined>(() => {
    if (queries.length === 0) return undefined
    return (key, row) => {
      const known = results.current.get(key)?.get(row.id)
      return known && known.revision === bodyRevision(row) ? known.hit : undefined
    }
    // version 变了说明有新结果落地，返回新的函数让调用方重新过滤。
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [queries, version])
}
