import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, expect, test, vi } from 'vitest'
import { resetWails, wails } from '@/test/wails'
import i18n from '@/i18n'
import type { InterceptRule } from '@/types'
import type { RuleExportScan, RuleImportPreview } from '@/lib/bridge'
import { RulesView } from '../RulesView'
import { addTags, ruleBundleFileName, shareError } from './share'

const base = {
  enabled: true,
  actions: [],
  logicOperator: 'AND' as const,
  createdAt: '',
  updatedAt: '',
}
const hostIs = (value: string) => [
  { type: 'url_host' as const, operator: 'equals' as const, value },
]

const rules: InterceptRule[] = [
  { ...base, id: 'a', name: '联调 A', priority: 10, conditions: hostIs('a.test'), tags: ['联调'] },
  { ...base, id: 'b', name: '联调 B', priority: 20, conditions: hostIs('b.test'), tags: ['联调', '其它'] },
  { ...base, id: 'c', name: '单独', priority: 30, conditions: hostIs('c.test') },
]

beforeEach(() => {
  resetWails()
  localStorage.removeItem('sniffy-rule-selection')
  wails.handlers.set('GetRules', () => rules)
})

function recordUpdates() {
  const updates: [string, InterceptRule][] = []
  wails.handlers.set('UpdateRule', (id, value) => {
    updates.push([id as string, value as InterceptRule])
    return { ...(value as InterceptRule), updatedAt: String(updates.length) }
  })
  return updates
}

async function openListMenu(user: ReturnType<typeof userEvent.setup>) {
  await user.click(screen.getByRole('button', { name: '导入与导出' }))
  return screen.getByRole('menu')
}

test('编辑名称时保留标签，标签可增删', async () => {
  const user = userEvent.setup()
  const updates = recordUpdates()
  render(<RulesView />)
  const name = await screen.findByDisplayValue('联调 A')

  await user.type(name, '1')
  await waitFor(() => expect(updates.length).toBeGreaterThan(0))
  expect(updates.at(-1)![1].tags).toEqual(['联调'])

  const input = screen.getByLabelText('标签')
  await user.type(input, '新组{Enter}')
  await waitFor(() => expect(updates.at(-1)![1].tags).toEqual(['联调', '新组']))

  await user.click(screen.getByRole('button', { name: '去掉标签 联调' }))
  await waitFor(() => expect(updates.at(-1)![1].tags).toEqual(['新组']))
})

test('按标签筛选后整组停用，搜索词不缩小范围', async () => {
  const user = userEvent.setup()
  const updates = recordUpdates()
  render(<RulesView />)
  await screen.findByDisplayValue('联调 A')

  await user.click(screen.getByRole('combobox', { name: '按标签筛选' }))
  await user.click(screen.getByRole('option', { name: '联调' }))
  expect(screen.queryByText('单独')).not.toBeInTheDocument()
  await user.type(screen.getByRole('textbox', { name: '搜索规则…' }), '联调 A')
  await waitFor(() => expect(screen.queryByText('联调 B')).not.toBeInTheDocument())

  const menu = await openListMenu(user)
  await user.click(within(menu).getByRole('menuitem', { name: '停用这一组' }))
  await waitFor(() => expect(updates.map(([id]) => id).sort()).toEqual(['a', 'b']))
  expect(updates.every(([, r]) => !r.enabled)).toBe(true)
})

test('导入：预览按影响排列，默认不勾选重复与无法导入的规则，导入后选中新规则', async () => {
  const user = userEvent.setup()
  const preview: RuleImportPreview = {
    name: '分享包',
    rules: [
      {
        index: 1,
        rule: { name: '转走', priority: 0, conditions: [], actions: [{ type: 'redirect', parameters: { url: 'https://x.test' } }] },
        level: 'high',
        impacts: [{ action: 'redirect', level: 'high', target: 'x.test' }],
        anyHost: true,
      },
      {
        index: 0,
        rule: { name: '已有', priority: 0, conditions: hostIs('a.test'), actions: [{ type: 'block', parameters: {} }] },
        level: 'low',
        impacts: [{ action: 'block', level: 'low' }],
        duplicate: true,
      },
      {
        index: 2,
        rule: { name: '坏的', priority: 0, conditions: [], actions: [] },
        error: 'at least one condition is required',
      },
    ],
  }
  const imported: InterceptRule = {
    ...base,
    id: 'new',
    name: '转走',
    enabled: false,
    priority: 40,
    conditions: [],
    createdBy: 'import:分享包',
    tags: ['分享包'],
  }
  const calls: unknown[][] = []
  wails.handlers.set('PreviewRuleImport', () => preview)
  wails.handlers.set('ImportRules', (...args) => {
    calls.push(args)
    return { rules: [imported] }
  })
  render(<RulesView />)
  await screen.findByDisplayValue('联调 A')

  const menu = await openListMenu(user)
  await user.click(within(menu).getByRole('menuitem', { name: '导入规则…' }))
  const dialog = screen.getByRole('dialog', { name: '导入规则' })
  await user.type(within(dialog).getByLabelText('分享码或规则文件内容'), 'sniffy-rules:v1:abc')
  await user.click(within(dialog).getByRole('button', { name: '预览' }))

  const boxes = await within(dialog).findAllByRole('checkbox')
  expect(boxes.map(b => (b as HTMLInputElement).checked)).toEqual([true, false, false])
  expect(boxes[2]).toBeDisabled()
  expect(within(dialog).getByText('把请求转到 x.test，Cookie 与认证头会一起带过去')).toBeInTheDocument()
  expect(within(dialog).getByText(/可能命中所有网站/)).toBeInTheDocument()
  expect(within(dialog).getByText('已存在')).toBeInTheDocument()
  expect(within(dialog).getByText(/无法导入：at least one condition/)).toBeInTheDocument()

  await user.click(boxes[1])
  await user.click(within(dialog).getByRole('button', { name: '导入 2 条' }))
  await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
  expect(calls).toEqual([['sniffy-rules:v1:abc', [1, 0]]])
  expect(await screen.findByDisplayValue('转走')).toBeInTheDocument()
  expect(screen.getByText('从「分享包」导入')).toBeInTheDocument()
})

test('导入：错误代码显示为说明', async () => {
  const user = userEvent.setup()
  wails.handlers.set('PreviewRuleImport', () => {
    throw new Error('rule_bundle_too_new')
  })
  render(<RulesView />)
  await screen.findByDisplayValue('联调 A')
  const menu = await openListMenu(user)
  await user.click(within(menu).getByRole('menuitem', { name: '导入规则…' }))
  const dialog = screen.getByRole('dialog', { name: '导入规则' })
  await user.type(within(dialog).getByLabelText('分享码或规则文件内容'), 'x')
  await user.click(within(dialog).getByRole('button', { name: '预览' }))
  expect(await within(dialog).findByRole('alert')).toHaveTextContent('更新版本的 Sniffy')
})

test('导出：机密默认清空，取消勾选的保留；可复制分享码与保存文件', async () => {
  const user = userEvent.setup()
  const scan: RuleExportScan = {
    rules: [
      { id: 'a', name: '联调 A' },
      { id: 'b', name: '联调 B', error: 'at least one action is required' },
    ],
    secrets: [
      { id: 'a|actions[0].value', ruleId: 'a', section: 'actions', index: 0, type: 'modify_headers', kind: 'header', header: 'Authorization' },
      { id: 'b|conditions[0].value', ruleId: 'b', section: 'conditions', index: 0, type: 'request_header', kind: 'header', header: 'X-Api-Key', breaksImport: true },
    ],
  }
  const exports: unknown[] = []
  const saved: unknown[][] = []
  wails.handlers.set('ScanRuleExport', ids => {
    expect(ids).toEqual(['a', 'b'])
    return scan
  })
  wails.handlers.set('ExportRules', req => {
    exports.push(req)
    return { bundle: '{"format":"sniffy-rules"}', code: 'sniffy-rules:v1:xyz', rules: 2, cleared: 1 }
  })
  wails.handlers.set('SaveTextFile', (...args) => {
    saved.push(args)
    return true
  })
  const writeText = vi.fn().mockResolvedValue(undefined)
  Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true })

  render(<RulesView />)
  await screen.findByDisplayValue('联调 A')
  await user.click(screen.getByRole('combobox', { name: '按标签筛选' }))
  await user.click(screen.getByRole('option', { name: '联调' }))
  const menu = await openListMenu(user)
  await user.click(within(menu).getByRole('menuitem', { name: '导出列表中的 2 条规则…' }))

  const dialog = screen.getByRole('dialog', { name: '导出 2 条规则' })
  expect(within(dialog).getByDisplayValue('联调')).toBeInTheDocument()
  const boxes = await within(dialog).findAllByRole('checkbox', { name: '清空' })
  expect(boxes.every(b => (b as HTMLInputElement).checked)).toBe(true)
  expect(within(dialog).getByText('动作 1 · Authorization 头')).toBeInTheDocument()
  expect(within(dialog).getByText(/对方导入时会拒绝这条规则/)).toBeInTheDocument()
  expect(within(dialog).getByText('联调 B：at least one action is required')).toBeInTheDocument()
  expect(within(dialog).getByText('将清空 2 处')).toBeInTheDocument()

  await user.click(boxes[1])
  expect(within(dialog).queryByText(/对方导入时会拒绝这条规则/)).not.toBeInTheDocument()
  await user.click(within(dialog).getByRole('button', { name: '复制分享码' }))
  await waitFor(() => expect(writeText).toHaveBeenCalledWith('sniffy-rules:v1:xyz'))
  expect(within(dialog).getByText('分享码已复制')).toBeInTheDocument()
  expect(exports).toEqual([{ ids: ['a', 'b'], name: '联调', keep: ['b|conditions[0].value'] }])

  await user.click(within(dialog).getByRole('button', { name: '保存为文件…' }))
  await waitFor(() => expect(saved).toEqual([['联调.sniffy-rules.json', '{"format":"sniffy-rules"}']]))
})

test('share 辅助函数', () => {
  expect(ruleBundleFileName('a/b:c')).toBe('a-b-c.sniffy-rules.json')
  expect(ruleBundleFileName('  ..  ')).toBe('sniffy-rules.sniffy-rules.json')
  expect(addTags(['A'], 'a, b，c ,, b')).toEqual(['A', 'b', 'c'])
  const t = i18n.t.bind(i18n)
  expect(shareError(t, new Error('rule_import_rejected: rule 3: x'))).toContain('重新预览')
  expect(shareError(t, new Error('disk full'))).toContain('disk full')
})
