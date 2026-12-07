/**
 * 与 Go 的 TestQuerySessionsSharedVectors 跑同一份搜索向量（internal/service/testdata）。
 * 会话摘要由 Go 侧经 SessionDTO 生成，正文条件的命中由 Go 侧经 SearchSessionBodies 生成，
 * 这里走界面同一条路径：toRowFromHttp → 快捷筛选 → 多条件搜索。
 */
import test from 'node:test'
import assert from 'node:assert/strict'
import * as nodeModule from 'node:module'
import { readFileSync } from 'node:fs'
import type { HttpSession } from '@/types'
import type { BodyHits, BodyQuery, SearchCondition, SearchField, SearchLogic, SearchOp } from './searchFilter.ts'
import type { FilterSelection } from './trafficFilter.ts'

interface ResolveResult {
  url: string
  shortCircuit?: boolean
}
type Resolve = (spec: string, ctx: unknown, next: (s: string, c: unknown) => ResolveResult) => ResolveResult

// registerHooks 在 @types/node 20 中尚未声明，这里补充运行时类型。
const { registerHooks } = nodeModule as unknown as { registerHooks(hooks: { resolve: Resolve }): void }

const SRC = new URL('../../', import.meta.url)
const TESTDATA = new URL('../../../../internal/service/testdata/', import.meta.url)

registerHooks({
  resolve(spec, ctx, next) {
    if (spec === '@/i18n') {
      return { url: 'data:text/javascript,export default { t: (k) => k }', shortCircuit: true }
    }
    if (spec.startsWith('@/')) return next(new URL(`${spec.slice(2)}.ts`, SRC).href, ctx)
    return next(spec.startsWith('.') && !spec.endsWith('.ts') ? `${spec}.ts` : spec, ctx)
  },
})

const { toRowFromHttp } = await import('./format.ts')
const { compileSearch } = await import('./searchFilter.ts')
const { matchFilter, BIZ_FAILED_CHIP } = await import('./trafficFilter.ts')

interface VectorFilters {
  protocol?: string
  httpVersion?: string
  content?: string
  status?: string
  bizFailed?: boolean
}

interface VectorCase {
  name: string
  logic?: SearchLogic
  conditions?: { field: SearchField; op: SearchOp; value: string }[]
  filters?: VectorFilters
  expect: string[]
}

const readJSON = <T>(name: string): T => JSON.parse(readFileSync(new URL(name, TESTDATA), 'utf8')) as T

const { cases } = readJSON<{ cases: VectorCase[] }>('search_vectors.json')
const rows = readJSON<HttpSession[]>('search_vectors_dto.json').map(toRowFromHttp)
const bodyAnswers = readJSON<{ side: string; op: string; value: string; ids: string[] }[]>('search_vectors_bodies.json')

/** 把 Go 侧对每个正文条件的答复当作后端结果。 */
function bodyHitsFor(queries: readonly BodyQuery[]): BodyHits {
  const hits = new Map<string, Set<string>>()
  for (const q of queries) {
    const answer = bodyAnswers.find((a) => a.side === q.side && a.op === q.op && a.value === q.value)
    assert.ok(answer, `缺少正文条件 ${q.side} ${q.op} ${q.value} 的答复`)
    hits.set(q.key, new Set(answer.ids))
  }
  return (key, row) => hits.get(key)!.has(row.id)
}

// Go 查询里的「错误」取值是 error，界面芯片是 err，其余取值相同。
function toSelection(f: VectorFilters = {}): FilterSelection {
  const sel: FilterSelection = {}
  if (f.protocol) sel.protocol = f.protocol
  if (f.httpVersion) sel.version = f.httpVersion
  if (f.content) sel.content = f.content
  if (f.status) sel.status = f.status === 'error' ? 'err' : f.status
  if (f.bizFailed) sel.biz = BIZ_FAILED_CHIP
  return sel
}

for (const c of cases) {
  test(c.name, () => {
    const conds: SearchCondition[] = (c.conditions ?? []).map((x, i) => ({ id: String(i), ...x }))
    const { filter, invalid, bodyQueries } = compileSearch(conds, c.logic ?? 'and')
    assert.equal(invalid.size, 0, '向量里的正则都应合法')
    const sel = toSelection(c.filters)
    let hits = rows.filter((r) => matchFilter(r, sel))
    if (filter) hits = filter(hits, {}, bodyHitsFor(bodyQueries))
    assert.deepEqual(hits.map((r) => r.id).sort(), [...c.expect].sort())
  })
}
