import type { TrafficRow } from './types'

/** 列排序状态：null 表示不排序（保持后端 seq 顺序）。 */
export type SortState = { key: string; dir: 'asc' | 'desc' } | null

/** 取某行在指定列上的排序值；缺字段返回 undefined，排序时恒沉底。 */
export function sortValue(row: TrafficRow, key: string): string | number | undefined {
  switch (key) {
    case 'status':
      return row.status
    case 'biz':
      return row.biz?.code
    case 'seq':
      return row.seq
    case 'kind':
      return row.contentKind
    case 'method':
      return row.method
    case 'url':
      return row.url
    case 'size':
      return row.sizeBytes
    case 'dur':
      return row.durationMs
    case 'clock':
      return row.startedAt
    case 'client':
      return row.clientIP
    case 'process':
      return row.process
    case 'proto':
      return row.resHttpVersion || row.reqHttpVersion
    case 'contentType':
      return row.contentType
    case 'statusText':
      return row.statusText
    case 'scheme':
      return row.scheme
    case 'blocked':
      return row.blocked ? 1 : 0
    case 'modified':
      return row.modified ? 1 : 0
    case 'executions':
      return row.executions?.length ?? 1
    default:
      return undefined
  }
}

/** 按 sort 生成新数组；未排序时原样返回。undefined 恒排最后，空值间按 seq 稳定。 */
export function applySort(rows: TrafficRow[], sort: SortState): TrafficRow[] {
  if (!sort) return rows
  const dir = sort.dir === 'asc' ? 1 : -1
  return [...rows].sort((a, b) => {
    const va = sortValue(a, sort.key)
    const vb = sortValue(b, sort.key)
    if (va === undefined && vb === undefined) return a.seq - b.seq
    if (va === undefined) return 1
    if (vb === undefined) return -1
    if (typeof va === 'number' && typeof vb === 'number') return (va - vb) * dir
    return String(va).localeCompare(String(vb)) * dir
  })
}
