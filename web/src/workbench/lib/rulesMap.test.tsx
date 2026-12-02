import { expect, test } from 'vitest'
import type { InterceptRule } from '@/types'
import { agentSource, mergeRules, toInterceptRule, toLocalRule } from './rulesMap'

function fromFlowMock(): InterceptRule {
  return {
    id: 'rule-1',
    name: 'mock',
    enabled: true,
    priority: 10,
    logicOperator: 'AND',
    conditions: [],
    createdAt: '',
    updatedAt: '',
    actions: [
      {
        type: 'auto_respond',
        enabled: true,
        parameters: {
          response: {
            status: 200,
            body: '{"a":1}',
            contentType: '',
            headers: { 'Set-Cookie': ['a=1', 'b=2'] },
          },
          final: true,
        },
      },
    ],
  }
}

test('未改动的回放 mock 保留 final 与原参数', () => {
  const params = toInterceptRule(toLocalRule(fromFlowMock())).actions[0]
    .parameters
  expect(params.final).toBe(true)
  expect(params.response).toEqual(fromFlowMock().actions[0].parameters.response)
})

test.each([
  ['状态码', { param: '404' }],
  ['正文', { extra: '{"a":2}' }],
])('改过%s的回放 mock 去掉 final，其余参数保留', (_, patch) => {
  const local = toLocalRule(fromFlowMock())
  local.actions[0] = { ...local.actions[0], ...patch }
  const params = toInterceptRule(local).actions[0].parameters
  expect(params.final).toBeUndefined()
  expect(params.response?.contentType).toBe('')
  expect(params.response?.headers).toEqual({ 'Set-Cookie': ['a=1', 'b=2'] })
})

function remote(id: string, updatedAt: string, patch: Partial<InterceptRule> = {}): InterceptRule {
  return {
    id,
    name: id,
    enabled: true,
    priority: 0,
    logicOperator: 'AND',
    conditions: [],
    actions: [],
    createdAt: '',
    updatedAt,
    ...patch,
  }
}

test('合入后端的列表：版本更新的替换，消失的移除，新的追加；编辑中与草稿保持本地', () => {
  const cur = [
    toLocalRule(remote('same', 't1')),
    toLocalRule(remote('newer', 't1')),
    toLocalRule(remote('gone', 't1')),
    { ...toLocalRule(remote('busy', 't1')), name: '本地编辑' },
    { ...toLocalRule(remote('rtmp1', '')), name: '草稿' },
  ]
  const fresh = [
    remote('same', 't1'),
    remote('newer', 't2', { name: '改过', createdBy: 'mcp:claude', expiresAt: '2030-01-01T00:00:00Z' }),
    remote('busy', 't2', { name: '后端' }),
    remote('added', 't1'),
  ]
  const next = mergeRules(cur, fresh, (id) => id === 'busy', (id) => id.startsWith('rtmp'))
  expect(next.map((r) => r.id)).toEqual(['same', 'newer', 'busy', 'rtmp1', 'added'])
  expect(next[0]).toBe(cur[0])
  expect(next[1]).toMatchObject({ name: '改过', createdBy: 'mcp:claude', expiresAt: '2030-01-01T00:00:00Z' })
  expect(next[2].name).toBe('本地编辑')
  expect(agentSource(next[1])).toBe('claude')
  expect(agentSource(next[0])).toBeNull()
  const unchanged = [cur[0]]
  expect(mergeRules(unchanged, [remote('same', 't1')], () => false, () => false)).toBe(unchanged)
})

test('来源与到期时刻只读，保存时不回传', () => {
  const local = toLocalRule(remote('r', 't1', { createdBy: 'mcp:x', expiresAt: '2030-01-01T00:00:00Z' }))
  const out = toInterceptRule(local)
  expect(out.createdBy).toBeUndefined()
  expect(out.expiresAt).toBeUndefined()
})

test('编辑按 headers.modify 写的改请求头规则，改后的值生效，其余头保留', () => {
  const rule: InterceptRule = {
    ...fromFlowMock(),
    actions: [
      {
        type: 'modify_headers',
        enabled: true,
        parameters: { headers: { modify: { 'X-Env': 'a', 'X-Keep': 'k' }, remove: ['X-Old'] } },
      },
    ],
  }
  const local = toLocalRule(rule)
  local.actions[0] = { ...local.actions[0], extra: 'b' }
  const params = toInterceptRule(local).actions[0].parameters
  expect(params.name).toBe('X-Env')
  expect(params.value).toBe('b')
  expect(params.headers).toEqual({ modify: { 'X-Keep': 'k' }, remove: ['X-Old'] })
})
