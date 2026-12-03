import { act, renderHook, waitFor } from '@testing-library/react'
import { beforeEach, expect, test } from 'vitest'
import { bridgeName, resetWails, wails } from '@/test/wails'
import type { TrafficRow } from '../lib/types'
import type { MenuNode } from '../ui/Menu'
import { useCaptureAppMenu } from './captureAppMenu'

beforeEach(() => {
  resetWails()
  wails.handlers.set('GetCaptureProfiles', () => ({ active: 'all', profiles: [{ id: 'all', name: '', appMode: 'all' }] }))
})

const row = { id: '1', kind: 'http', process: 'Google Chrome Helper', processPath: '/Applications/Google Chrome.app/x' } as TrafficRow

/** 取「抓取范围」子菜单里的某一项并点击。 */
function select(items: MenuNode[], label: string) {
  const submenu = items.find((n) => 'submenu' in n && n.submenu)
  const item = submenu && 'submenu' in submenu ? submenu.submenu?.find((n) => 'label' in n && n.label === label) : undefined
  if (!item || !('onSelect' in item) || !item.onSelect) throw new Error(`没有「${label}」`)
  act(() => item.onSelect?.())
}

test('没有进程信息的会话不出这组菜单', () => {
  const { result } = renderHook(useCaptureAppMenu)
  expect(result.current.menuFor({ id: '2', kind: 'http' } as TrafficRow)).toEqual([])
})

test('只抓这个应用：按会话的进程改当前方案，追加进已有的只抓名单时照实说明', async () => {
  wails.handlers.set('SetAppCaptured', () => ({
    app: 'Google Chrome',
    profile: { id: 'p1', name: '工作', appMode: 'include', apps: ['curl', 'Google Chrome'] },
    created: false,
  }))
  const { result } = renderHook(useCaptureAppMenu)
  select(result.current.menuFor(row), '只抓这个应用')
  expect(wails.call).toHaveBeenCalledWith(bridgeName('SetAppCaptured'), '/Applications/Google Chrome.app/x', 'Google Chrome Helper', true)
  await waitFor(() => expect(result.current.notice?.title).toBe('已把「Google Chrome」加入只抓的名单'))
  expect(result.current.notice?.message).toBe(
    '方案「工作」现在只抓：curl、Google Chrome。其余应用照常联网，但不解密、不记录。\n可以在工具栏的「抓取范围」里调整。',
  )
})

test('只抓这个应用：名单除外的方案把它移出排除名单，标题与说明都按改后的方案', async () => {
  const { result } = renderHook(useCaptureAppMenu)
  for (const [apps, message] of [
    [['curl'], '方案「工作」现在不抓：curl，其余照常抓取。'],
    [[], '方案「工作」现在不排除任何应用，全部照常抓取。'],
  ] as const) {
    wails.handlers.set('SetAppCaptured', () => ({ app: 'Google Chrome', profile: { id: 'p1', name: '工作', appMode: 'exclude', apps }, created: false }))
    select(result.current.menuFor(row), '只抓这个应用')
    await waitFor(() => expect(result.current.notice?.message).toBe(`${message}\n可以在工具栏的「抓取范围」里调整。`))
    expect(result.current.notice?.title).toBe('已恢复抓取「Google Chrome」')
  }
})

test('当前方案是「全部」时新建方案；名单很长时只列前几个', async () => {
  const apps = ['a', 'b', 'c', 'd', 'e', 'f', 'Google Chrome']
  wails.handlers.set('SetAppCaptured', () => ({
    app: 'Google Chrome',
    profile: { id: 'p2', name: 'Google Chrome', appMode: 'exclude', apps },
    created: true,
  }))
  const { result } = renderHook(useCaptureAppMenu)
  select(result.current.menuFor(row), '不抓这个应用')
  expect(wails.call).toHaveBeenCalledWith(bridgeName('SetAppCaptured'), '/Applications/Google Chrome.app/x', 'Google Chrome Helper', false)
  await waitFor(() => expect(result.current.notice?.title).toBe('已设为不抓「Google Chrome」'))
  expect(result.current.notice?.message).toBe(
    '已新建方案「Google Chrome」并切换过去\n方案「Google Chrome」现在不抓：a、b、c、d、e 等 7 个应用，其余照常抓取。\n可以在工具栏的「抓取范围」里调整。',
  )
})

test('只抓名单里移出最后一个应用时说明都不抓了；失败时给出原因', async () => {
  wails.handlers.set('SetAppCaptured', () => ({ app: 'Google Chrome', profile: { id: 'p1', name: '工作', appMode: 'include', apps: [] }, created: false }))
  const { result } = renderHook(useCaptureAppMenu)
  select(result.current.menuFor(row), '不抓这个应用')
  await waitFor(() => expect(result.current.notice?.title).toBe('已不再抓「Google Chrome」'))
  expect(result.current.notice?.message).toContain('方案「工作」的名单空了：所有应用现在都不抓，照常联网。')

  wails.handlers.set('SetAppCaptured', () => {
    throw new Error('应用名单有 257 项，超过上限 256')
  })
  select(result.current.menuFor(row), '只抓这个应用')
  await waitFor(() => expect(result.current.notice).toEqual({ tone: 'error', title: '没能修改抓取范围', message: '应用名单有 257 项，超过上限 256' }))
})
