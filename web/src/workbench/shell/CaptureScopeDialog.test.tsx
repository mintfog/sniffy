import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, expect, test, vi } from 'vitest'
import { bridgeName, resetWails, wails } from '@/test/wails'
import { useCaptureScope } from '../lib/captureScope'
import { CaptureScopeDialog } from './CaptureScopeDialog'

beforeEach(() => {
  resetWails()
  useCaptureScope.setState({ data: null })
})

interface TestProfile {
  id: string
  name: string
  appMode: 'all' | 'include' | 'exclude'
  apps?: string[]
  hosts?: string[]
}

/** 模拟后端的方案接口：保存时合并、按 id 替换并原样回填，hostsOf 可以模拟主机的规范化。 */
function profileBackend(profiles: TestProfile[], active = profiles[0]?.id ?? 'all', hostsOf = (h: string[]) => h) {
  const state = { active, profiles: [{ id: 'all', name: '', appMode: 'all' } as TestProfile, ...profiles] }
  let next = 1
  wails.handlers.set('GetAppIcons', () => [])
  wails.handlers.set('GetCaptureProfiles', () => structuredClone(state))
  wails.handlers.set('SaveCaptureProfile', (raw) => {
    const p = { ...(raw as TestProfile) }
    if (p.hosts) p.hosts = hostsOf(p.hosts)
    if (!p.id) {
      p.id = `new${next++}`
      state.profiles.push(p)
    } else state.profiles = state.profiles.map((q) => (q.id === p.id ? p : q))
    return p
  })
  wails.handlers.set('SetActiveCaptureProfile', (id) => {
    state.active = id as string
    return state.profiles.find((p) => p.id === id)
  })
  wails.handlers.set('DeleteCaptureProfile', (id) => {
    state.profiles = state.profiles.filter((p) => p.id !== id)
    if (state.active === id) state.active = 'all'
  })
  return state
}

const saved = (patch: Partial<TestProfile>) => expect.objectContaining(patch)

test('应用名单逐项显示运行状态，可以移出；切换应用条件', async () => {
  profileBackend([{ id: 'p1', name: '工作', appMode: 'include', apps: ['chrome', 'curl'] }])
  wails.handlers.set('GetAppsRunning', (apps) => (apps as string[]).map((a) => a !== 'curl'))
  const user = userEvent.setup()
  render(<CaptureScopeDialog onClose={() => {}} />)
  const list = await screen.findByRole('list', { name: '应用名单' })
  await waitFor(() => expect(within(list).getAllByRole('listitem')[0]).toHaveTextContent('chrome运行中'))
  expect(within(list).getAllByRole('listitem')[1]).toHaveTextContent('curl未运行')

  await user.click(screen.getByRole('button', { name: '移出「curl」' }))
  expect(wails.call).toHaveBeenCalledWith(bridgeName('SaveCaptureProfile'), saved({ id: 'p1', apps: ['chrome'] }))
  await waitFor(() => expect(within(screen.getByRole('list', { name: '应用名单' })).getAllByRole('listitem')).toHaveLength(1))

  await user.click(screen.getByRole('button', { name: '名单里的应用除外' }))
  expect(wails.call).toHaveBeenCalledWith(bridgeName('SaveCaptureProfile'), saved({ id: 'p1', appMode: 'exclude' }))
  expect(await screen.findByRole('list', { name: '应用名单' })).toBeInTheDocument()

  await user.click(screen.getByRole('button', { name: '全部应用' }))
  await waitFor(() => expect(screen.queryByRole('button', { name: '添加应用…' })).not.toBeInTheDocument())
})

test('从正在联网的程序里勾选加入，已在名单里的不可再选', async () => {
  profileBackend([{ id: 'p1', name: '工作', appMode: 'include', apps: ['chrome'] }])
  wails.handlers.set('GetAppsRunning', (apps) => (apps as string[]).map(() => true))
  wails.handlers.set('GetNetworkApps', () => [
    { entry: 'chrome', path: '/opt/google/chrome/chrome' },
    { entry: 'curl', path: '/usr/bin/curl' },
    { entry: 'Telegram', path: '/opt/telegram/Telegram', iconData: 'aWNvbg==', iconType: 'png' },
  ])
  const user = userEvent.setup()
  render(<CaptureScopeDialog onClose={() => {}} />)
  expect(await screen.findByText('识别不出应用的连接（如其他用户运行的程序）按不在名单里处理')).toBeInTheDocument()
  await user.click(await screen.findByRole('button', { name: '添加应用…' }))
  const dialog = await screen.findByRole('dialog', { name: '添加应用' })
  const chrome = await within(dialog).findByRole('checkbox', { name: 'chrome' })
  expect(chrome).toBeChecked()
  expect(chrome).toBeDisabled()
  expect(within(dialog).getByRole('button', { name: '加入名单（0）' })).toBeDisabled()

  await user.type(within(dialog).getByRole('textbox', { name: '搜索程序' }), 'tele')
  expect(within(dialog).queryByRole('checkbox', { name: 'curl' })).not.toBeInTheDocument()
  await user.click(within(dialog).getByRole('checkbox', { name: 'Telegram' }))
  await user.click(within(dialog).getByRole('button', { name: '加入名单（1）' }))

  expect(wails.call).toHaveBeenCalledWith(bridgeName('SaveCaptureProfile'), saved({ apps: ['chrome', 'Telegram'] }))
  expect(screen.queryByRole('dialog', { name: '添加应用' })).not.toBeInTheDocument()
  await waitFor(() => expect(within(screen.getByRole('list', { name: '应用名单' })).getAllByRole('listitem')).toHaveLength(2))
  expect(within(screen.getByRole('list', { name: '应用名单' })).getAllByRole('img')[0]).toHaveAttribute('src', 'data:image/png;base64,aWNvbg==')
})

test('列不出联网的程序时说明原因', async () => {
  profileBackend([{ id: 'p1', name: '工作', appMode: 'exclude' }])
  wails.handlers.set('GetNetworkApps', () => {
    throw new Error('当前平台不能识别连接所属的进程')
  })
  const user = userEvent.setup()
  render(<CaptureScopeDialog onClose={() => {}} />)
  expect(await screen.findByText('名单是空的，所有应用照常抓取')).toBeInTheDocument()
  await user.click(await screen.findByRole('button', { name: '添加应用…' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('列不出联网的程序：当前平台不能识别连接所属的进程')
})

test('选择程序文件加入名单，取消时不改', async () => {
  profileBackend([{ id: 'p1', name: '工作', appMode: 'include', apps: ['chrome'] }])
  wails.handlers.set('GetAppsRunning', (apps) => (apps as string[]).map(() => false))
  let picked = ''
  wails.handlers.set('PickProgram', () => picked)
  const user = userEvent.setup()
  render(<CaptureScopeDialog onClose={() => {}} />)
  const pick = await screen.findByRole('button', { name: '选择程序文件…' })
  await user.click(pick)
  expect(wails.call).toHaveBeenCalledWith(bridgeName('PickProgram'), '选择要加入名单的程序')
  expect(wails.call).not.toHaveBeenCalledWith(bridgeName('SaveCaptureProfile'), expect.anything())

  picked = '/opt/postman/Postman'
  await user.click(pick)
  await waitFor(() =>
    expect(wails.call).toHaveBeenCalledWith(bridgeName('SaveCaptureProfile'), saved({ apps: ['chrome', '/opt/postman/Postman'] })),
  )
})

test('手动编辑按本机平台的规则校验，有效时才能完成', async () => {
  profileBackend([{ id: 'p1', name: '工作', appMode: 'include', apps: ['chrome'] }])
  wails.handlers.set('GetAppsRunning', (apps) => (apps as string[]).map(() => true))
  const user = userEvent.setup()
  render(<CaptureScopeDialog onClose={() => {}} />)
  await user.click(await screen.findByRole('button', { name: '手动编辑' }))
  const box = screen.getByRole('textbox', { name: '应用名单' })
  expect(box).toHaveValue('chrome')
  // 测试环境按 Linux 处理，占位符与校验都用本机平台的写法。
  expect(box).toHaveAttribute('placeholder', 'chrome\ncurl\n/opt/postman')

  await user.type(box, '\nC:\\Tools\\app.exe')
  await user.click(screen.getByRole('button', { name: '完成' }))
  expect(screen.getByRole('alert')).toHaveTextContent('「C:\\Tools\\app.exe」是 Windows 的路径写法，本机用不了，未保存')
  expect(screen.getByRole('textbox', { name: '应用名单' })).toBeInTheDocument()

  await user.clear(box)
  await user.type(box, 'chrome\n/opt/x/../app\nchrome')
  await user.click(screen.getByRole('button', { name: '完成' }))
  expect(wails.call).toHaveBeenCalledWith(bridgeName('SaveCaptureProfile'), saved({ apps: ['chrome', '/opt/x/../app'] }))
  expect(await screen.findByRole('list', { name: '应用名单' })).toBeInTheDocument()
})

test('主机白名单失焦保存并显示规范化的结果，后端拒绝时保留输入并说明原因', async () => {
  profileBackend([{ id: 'p1', name: '工作', appMode: 'all', hosts: ['example.com'] }], 'p1', (h) => h.map((x) => x.toLowerCase()))
  const user = userEvent.setup()
  render(<CaptureScopeDialog onClose={() => {}} />)
  const box = await screen.findByRole('textbox', { name: '主机白名单' })
  expect(box).toHaveValue('example.com')

  await user.type(box, '\n*.Example.ORG')
  await user.tab()
  expect(wails.call).toHaveBeenCalledWith(bridgeName('SaveCaptureProfile'), saved({ id: 'p1', hosts: ['example.com', '*.Example.ORG'] }))
  await waitFor(() => expect(box).toHaveValue('example.com\n*.example.org'))

  wails.handlers.set('SaveCaptureProfile', () => {
    throw new Error('主机 "a b" 含有不允许的字符')
  })
  await user.type(box, '\na b')
  await user.tab()
  expect(await screen.findByRole('alert')).toHaveTextContent('未保存：主机 "a b" 含有不允许的字符')
  expect(box).toHaveValue('example.com\n*.example.org\na b')
})

test('上一次保存还没完成时又改了别的项，两处改动都保留', async () => {
  const state = profileBackend([{ id: 'p1', name: '工作', appMode: 'all', hosts: ['example.com'] }], 'p1')
  const save = wails.handlers.get('SaveCaptureProfile')!
  let release!: () => void
  const gate = new Promise<void>((resolve) => (release = resolve))
  wails.handlers.set('SaveCaptureProfile', async (raw) => {
    await gate
    return save(raw)
  })
  const user = userEvent.setup()
  render(<CaptureScopeDialog onClose={() => {}} />)
  const box = await screen.findByRole('textbox', { name: '主机白名单' })

  await user.type(box, '\nexample.org')
  // 点应用条件让主机白名单失焦保存，保存还卡着时就改了应用条件。
  await user.click(screen.getByRole('button', { name: '名单里的应用除外' }))
  release()

  await waitFor(() =>
    expect(state.profiles.find((p) => p.id === 'p1')).toMatchObject({ appMode: 'exclude', hosts: ['example.com', 'example.org'] }),
  )
})

test('规范化后主机白名单没变时，输入框也换成规范化的写法', async () => {
  profileBackend([{ id: 'p1', name: '工作', appMode: 'all', hosts: ['example.com'] }], 'p1', (h) => [...new Set(h.map((x) => x.toLowerCase()))])
  const user = userEvent.setup()
  render(<CaptureScopeDialog onClose={() => {}} />)
  const box = await screen.findByRole('textbox', { name: '主机白名单' })

  await user.type(box, '\nExample.COM')
  await user.tab()
  expect(wails.call).toHaveBeenCalledWith(bridgeName('SaveCaptureProfile'), saved({ id: 'p1', hosts: ['example.com', 'Example.COM'] }))
  await waitFor(() => expect(box).toHaveValue('example.com'))
})

test('左侧列出方案与摘要；新建、设为当前、删除方案；内置的「全部」不能编辑', async () => {
  const state = profileBackend([{ id: 'p1', name: '工作', appMode: 'include', apps: ['chrome'], hosts: ['a.test'] }], 'all')
  const user = userEvent.setup()
  render(<CaptureScopeDialog onClose={() => {}} />)
  const list = await screen.findByRole('list', { name: '方案' })
  const item = (name: RegExp) => within(list).getByRole('button', { name })
  expect(item(/^全部/)).toHaveTextContent('全部当前方案不限应用和主机')
  expect(item(/^全部/)).toHaveAttribute('aria-current', 'true')
  expect(item(/^工作/)).toHaveTextContent('工作只抓 chrome · 1 个主机')
  expect(screen.getByText('内置方案，不能修改或删除')).toBeInTheDocument()
  expect(screen.queryByRole('button', { name: '删除方案' })).not.toBeInTheDocument()

  await user.click(screen.getByRole('button', { name: '新建方案' }))
  expect(wails.call).toHaveBeenCalledWith(bridgeName('SaveCaptureProfile'), { id: '', name: '新方案', appMode: 'all' })
  await waitFor(() => expect(item(/^新方案/)).toHaveAttribute('aria-current', 'true'))
  expect(screen.getByRole('textbox', { name: '方案名称' })).toHaveValue('新方案')

  await user.click(screen.getByRole('button', { name: '设为当前方案' }))
  expect(wails.call).toHaveBeenCalledWith(bridgeName('SetActiveCaptureProfile'), 'new1')
  await waitFor(() => expect(item(/^新方案/)).toHaveTextContent('新方案当前方案'))
  expect(screen.queryByRole('button', { name: '设为当前方案' })).not.toBeInTheDocument()

  await user.click(screen.getByRole('button', { name: '删除方案' }))
  const dialog = await screen.findByRole('alertdialog')
  expect(dialog).toHaveTextContent('删除方案「新方案」？它是当前方案，删除后回到「全部」。')
  await user.click(within(dialog).getByRole('button', { name: '删除方案' }))
  expect(wails.call).toHaveBeenCalledWith(bridgeName('DeleteCaptureProfile'), 'new1')
  await waitFor(() => expect(item(/^全部/)).toHaveAttribute('aria-current', 'true'))
  expect(within(list).getAllByRole('listitem')).toHaveLength(2)
  expect(state.profiles).toHaveLength(2)

  await user.click(item(/^工作/))
  expect(screen.getByRole('textbox', { name: '方案名称' })).toHaveValue('工作')
})

test('叠着确认删除时，Esc 只关最上面一层', async () => {
  profileBackend([{ id: 'p1', name: '工作', appMode: 'all' }], 'p1')
  const onClose = vi.fn()
  const user = userEvent.setup()
  render(<CaptureScopeDialog onClose={onClose} />)
  await user.click(await screen.findByRole('button', { name: '删除方案' }))
  expect(screen.getByRole('alertdialog')).toBeInTheDocument()

  await user.keyboard('{Escape}')
  expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
  expect(onClose).not.toHaveBeenCalled()

  await user.keyboard('{Escape}')
  expect(onClose).toHaveBeenCalledTimes(1)
})
