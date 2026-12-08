import { act, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { bridgeName, deferred, resetWails, wails } from '@/test/wails'
import { useAppStore } from '@/store'
import Workbench from './Workbench'
import { backfillImported } from './data/useBackendSync'
import { flushSessions } from './data/sessionBatch'
import { usePrefs } from './prefs'
import { useTun } from './lib/tun'
import type { HttpSession, WebSocketMessage, WebSocketSession } from '@/types'

beforeEach(() => {
  resetWails()
  usePrefs.getState().set({
    skipCertificatePrompt: false,
    exportSanitize: { redact: false, fields: '', omitBodies: false, omitClientInfo: false },
  })
  useAppStore.getState().clearAllData()
  useAppStore.getState().setConnected(false)
  useTun.setState(useTun.getInitialState(), true)
  vi.stubGlobal(
    'ResizeObserver',
    class {
      observe() {}
      disconnect() {}
    }
  )
  for (const name of ['GetSessions', 'GetWSSessions', 'GetStreamSessions']) {
    wails.handlers.set(name, () => ({ data: [], total: 0 }))
  }
  for (const name of ['GetBreakpoints', 'GetBreakRules', 'GetLanIPs']) {
    wails.handlers.set(name, () => [])
  }
  wails.handlers.set('GetConfig', () => ({}))
  wails.handlers.set('GetSession', () => null)
  wails.handlers.set('GetWSSession', () => null)
})
afterEach(() => vi.unstubAllGlobals())

async function openFileMenu() {
  const user = userEvent.setup()
  render(<Workbench />)
  await waitFor(() => expect(useAppStore.getState().isConnected).toBe(true))
  await user.click(screen.getByRole('button', { name: '流量' }))
  return user
}

function httpSession(
  id: string,
  status: HttpSession['status'] = 'pending'
): HttpSession {
  return {
    id,
    seq: 1,
    status,
    request: {
      id,
      method: 'GET',
      url: `https://example.com/${id}`,
      headers: {},
      size: 0,
      timestamp: '2026-10-08T10:00:00Z',
      clientIP: '',
      host: 'example.com',
      path: `/${id}`,
      protocol: 'https',
    },
  }
}

function emitTraffic(name: string, data: unknown) {
  act(() => {
    wails.listeners.get(name)?.forEach(listener => listener({ data }))
  })
}

function wsSession(
  id: string,
  messages: WebSocketMessage[] = []
): WebSocketSession {
  return {
    id,
    seq: 1,
    url: `wss://example.com/${id}`,
    status: 'open',
    startTime: '2026-10-08T10:00:00Z',
    messageCount: messages.length,
    totalSize: messages.length,
    messages,
  }
}

test('macOS 工作台提供输入框所需的系统编辑角色', async () => {
  vi.spyOn(navigator, 'userAgent', 'get').mockReturnValue(
    'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7)'
  )
  render(<Workbench />)

  await waitFor(() =>
    expect(wails.call).toHaveBeenCalledWith(
      bridgeName('SetMenu'),
      expect.arrayContaining([
        expect.objectContaining({
          kind: 'submenu',
          label: '编辑',
          items: expect.arrayContaining(
            ['undo', 'redo', 'cut', 'copy', 'paste'].map(role =>
              expect.objectContaining({ kind: 'role', role })
            )
          ),
        }),
      ])
    )
  )
})

type NativeMenuNode = { kind: string; id?: string; label?: string; checked?: boolean; disabled?: boolean; items?: NativeMenuNode[] }

function setMenuCalls() {
  return wails.call.mock.calls.filter(([name]) => name === bridgeName('SetMenu'))
}

/** 最近一次推给原生菜单的树里 label 对应的菜单项。 */
function nativeMenuItem(label: string): NativeMenuNode | undefined {
  const find = (nodes: NativeMenuNode[]): NativeMenuNode | undefined =>
    nodes.map((n) => (n.kind === 'item' && n.label === label ? n : n.items && find(n.items))).find(Boolean)
  const spec = setMenuCalls().at(-1)?.[1] as NativeMenuNode[] | undefined
  return spec && find(spec)
}

test('macOS 顶部菜单点「TUN 模式」：征求是否仍然开启期间置灰，取消后恢复为未勾选、可点', async () => {
  vi.spyOn(navigator, 'userAgent', 'get').mockReturnValue(
    'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7)'
  )
  usePrefs.getState().set({ skipCertificatePrompt: true })
  wails.handlers.set('IsCATrusted', () => false)
  const user = userEvent.setup()
  render(<Workbench />)
  await waitFor(() => expect(nativeMenuItem('TUN 模式')?.id).toBeTruthy())

  const { id } = nativeMenuItem('TUN 模式')!
  act(() => {
    wails.listeners.get('menu:clicked')?.forEach(listener => listener({ data: id }))
  })
  const prompt = await screen.findByRole('alertdialog')
  await waitFor(() => expect(nativeMenuItem('TUN 模式')).toMatchObject({ disabled: true, checked: false }))

  const pushed = setMenuCalls().length
  await user.click(within(prompt).getByRole('button', { name: '取消' }))
  await waitFor(() => expect(setMenuCalls().length).toBeGreaterThan(pushed))
  expect(nativeMenuItem('TUN 模式')).toMatchObject({ checked: false })
  expect(nativeMenuItem('TUN 模式')?.disabled).toBeUndefined()
})

test('导入后只按返回的 ID 补齐列表，不恢复本地已删除的会话', async () => {
  const user = await openFileMenu()
  wails.handlers.set('ImportSessions', () => ({
    imported: 2,
    ids: ['http-new', 'ws-new'],
  }))
  wails.handlers.set('GetSession', id =>
    id === 'http-new' ? httpSession('http-new') : null
  )
  wails.handlers.set('GetWSSession', id =>
    id === 'ws-new' ? wsSession('ws-new') : null
  )
  await user.click(screen.getByText('导入 HAR…'))
  expect(await screen.findByText('导入完成')).toBeVisible()
  expect(screen.getByText(/已导入 2 条会话/)).toBeVisible()
  await waitFor(() =>
    expect(useAppStore.getState().sessions.map(s => s.id)).toEqual(['http-new'])
  )
  await waitFor(() =>
    expect(useAppStore.getState().webSocketSessions.map(s => s.id)).toEqual([
      'ws-new',
    ])
  )
  expect(wails.call).not.toHaveBeenCalledWith(
    bridgeName('GetSession'),
    'deleted-http'
  )
  expect(wails.call).not.toHaveBeenCalledWith(
    bridgeName('GetWSSession'),
    'deleted-ws'
  )
  expect(
    wails.call.mock.calls.filter(([name]) => name === bridgeName('GetSessions'))
  ).toHaveLength(1)
  expect(
    wails.call.mock.calls.filter(
      ([name]) => name === bridgeName('GetWSSessions')
    )
  ).toHaveLength(1)
})

test('档案超出会话容量时提示未导入的数量', async () => {
  const user = await openFileMenu()
  wails.handlers.set('ImportSessions', () => ({
    imported: 1,
    dropped: 3,
    ids: ['a'],
  }))
  wails.handlers.set('GetSession', () => httpSession('a'))
  await user.click(screen.getByText('导入 HAR…'))
  expect(await screen.findByText(/最早的 3 条会话超出会话容量/)).toBeVisible()
})

test('导入期间按已读字节显示进度，结束后收起', async () => {
  const pending = deferred<{ imported: number; ids: string[] }>()
  const user = await openFileMenu()
  wails.handlers.set('ImportSessions', () => pending.promise)
  await user.click(screen.getByText('导入 HAR…'))
  emitTraffic('session_import_progress', { read: 512 * 1024, total: 2 * 1024 * 1024 })
  expect(screen.getByRole('progressbar')).toHaveAttribute('aria-valuenow', '25')
  expect(screen.getByText('512.0K / 2.00M')).toBeVisible()
  await act(async () => {
    pending.resolve({ imported: 0, ids: [] })
  })
  expect(screen.queryByRole('progressbar')).toBeNull()
  emitTraffic('session_import_progress', { read: 1, total: 2 })
  expect(screen.queryByRole('progressbar')).toBeNull()
})

test('回填不覆盖已经通过事件到达的会话', async () => {
  const pending = deferred<HttpSession | null>()
  const user = await openFileMenu()
  wails.handlers.set('ImportSessions', () => ({ imported: 1, ids: ['a'] }))
  wails.handlers.set('GetSession', () => pending.promise)
  await user.click(screen.getByText('导入 HAR…'))
  await waitFor(() =>
    expect(wails.call).toHaveBeenCalledWith(bridgeName('GetSession'), 'a')
  )
  emitTraffic('flow_completed', { ...httpSession('a', 'completed'), floor: 1 })
  await act(async () => {
    pending.resolve(httpSession('a'))
  })
  act(() => flushSessions())
  const sessions = useAppStore.getState().sessions
  expect(sessions).toHaveLength(1)
  expect(sessions[0].status).toBe('completed')
})

test('导入的 WS 元数据已到达时，回填补齐消息列表', async () => {
  const user = await openFileMenu()
  const full = wsSession('ws-new', [
    {
      id: 'message',
      sessionId: 'ws-new',
      type: 'text',
      direction: 'inbound',
      data: 'hello',
      timestamp: '2026-10-08T10:00:00Z',
      size: 5,
    },
  ])
  wails.handlers.set('ImportSessions', () => {
    wails.listeners.get('ws_message')?.forEach(listener =>
      listener({
        data: { session: { ...full, messages: [] }, retained: 1, floor: 1 },
      })
    )
    return { imported: 1, ids: ['ws-new'] }
  })
  wails.handlers.set('GetWSSession', () => full)
  await user.click(screen.getByText('导入 HAR…'))
  await waitFor(() =>
    expect(useAppStore.getState().webSocketSessions[0]?.messages).toEqual(
      full.messages
    )
  )
  expect(wails.call).toHaveBeenCalledWith(bridgeName('GetWSSession'), 'ws-new')
})

test('WS 回填保留查询期间收到的更新消息', async () => {
  const pending = deferred<WebSocketSession | null>()
  const user = await openFileMenu()
  const full = wsSession('ws-new', [
    {
      id: 'first',
      sessionId: 'ws-new',
      type: 'text',
      direction: 'inbound',
      data: 'first',
      timestamp: '2026-10-08T10:00:00Z',
      size: 5,
    },
  ])
  act(() => useAppStore.getState().setWebSocketSessions([full]))
  wails.handlers.set('ImportSessions', () => ({ imported: 1, ids: ['ws-new'] }))
  wails.handlers.set('GetWSSession', () => pending.promise)
  await user.click(screen.getByText('导入 HAR…'))
  await waitFor(() =>
    expect(wails.call).toHaveBeenCalledWith(
      bridgeName('GetWSSession'),
      'ws-new'
    )
  )
  const latest = { ...full.messages[0], id: 'latest', data: 'latest' }
  emitTraffic('ws_message', {
    session: { ...full, messageCount: 2, messages: [] },
    message: latest,
    retained: 2,
    floor: 1,
  })
  await act(async () => {
    pending.resolve(full)
  })
  act(() => flushSessions())
  expect(
    useAppStore.getState().webSocketSessions[0].messages.map(m => m.id)
  ).toEqual(['first', 'latest'])
})

test('导入回填限制同时查询的数量', async () => {
  const gate = deferred<HttpSession | null>()
  const ids = Array.from({ length: 20 }, (_, i) => `imported-${i}`)
  wails.handlers.set('GetSession', () => gate.promise)
  const pending = backfillImported(ids, () => false)
  expect(
    wails.call.mock.calls.filter(([name]) => name === bridgeName('GetSession'))
  ).toHaveLength(8)
  gate.resolve(null)
  await pending
  expect(
    wails.call.mock.calls.filter(([name]) => name === bridgeName('GetSession'))
  ).toHaveLength(ids.length)
})

test('回填期间清空后，迟到的快照不写回记录', async () => {
  const pending = deferred<HttpSession | null>()
  const user = await openFileMenu()
  wails.handlers.set('ImportSessions', () => ({ imported: 1, ids: ['a'] }))
  wails.handlers.set('GetSession', () => pending.promise)
  await user.click(screen.getByText('导入 HAR…'))
  await waitFor(() =>
    expect(wails.call).toHaveBeenCalledWith(bridgeName('GetSession'), 'a')
  )
  emitTraffic('data_cleared', undefined)
  await act(async () => {
    pending.resolve(httpSession('a'))
  })
  expect(useAppStore.getState().sessions).toEqual([])
})

test('取消导入保持当前列表，解析失败显示原因', async () => {
  wails.handlers.set('ImportSessions', () => null)
  const user = await openFileMenu()
  await user.click(screen.getByText('导入 HAR…'))
  await waitFor(() =>
    expect(wails.call).toHaveBeenCalledWith(bridgeName('ImportSessions'))
  )
  expect(screen.queryByText('导入完成')).not.toBeInTheDocument()
  wails.handlers.set('ImportSessions', () => {
    throw new Error('第 2 条会话: 正文 base64 编码无效')
  })
  await user.click(screen.getByRole('button', { name: '流量' }))
  await user.click(screen.getByText('导入 HAR…'))
  expect(await screen.findByText('导入失败')).toBeVisible()
  expect(screen.getByText(/第 2 条会话/)).toBeVisible()
})

test('空筛选范围导出空 ID 列表，写盘失败可见', async () => {
  wails.handlers.set('ExportSessions', () => {
    throw new Error('磁盘空间不足')
  })
  const user = await openFileMenu()
  await user.click(screen.getByText('导出 HAR…'))
  await user.click(screen.getByRole('button', { name: '导出…' }))
  expect(wails.call).toHaveBeenCalledWith(bridgeName('ExportSessions'), [], {
    redact: false,
    fields: [],
    omitBodies: false,
    omitClientInfo: false,
  })
  expect(await screen.findByText('导出失败')).toBeVisible()
  expect(screen.getByText(/磁盘空间不足/)).toBeVisible()
})

test('导出对话框传递脱敏选项并记住，完成后报告替换数', async () => {
  wails.handlers.set('ExportSessions', () => ({ redacted: 3, unparsed: 1 }))
  const user = await openFileMenu()
  await user.click(screen.getByText('导出 HAR…'))
  const dialog = screen.getByRole('dialog', { name: '导出 HAR' })
  expect(within(dialog).getByPlaceholderText('phone, email, idCard')).toBeDisabled()
  await user.click(within(dialog).getByRole('switch', { name: '替换凭据与敏感字段' }))
  await user.type(within(dialog).getByPlaceholderText('phone, email, idCard'), 'phone，email ,')
  await user.click(within(dialog).getByRole('switch', { name: '省略客户端 IP 和进程' }))
  await user.click(within(dialog).getByRole('button', { name: '导出…' }))
  expect(wails.call).toHaveBeenCalledWith(bridgeName('ExportSessions'), [], {
    redact: true,
    fields: ['phone', 'email'],
    omitBodies: false,
    omitClientInfo: true,
  })
  expect(await screen.findByText('导出完成')).toBeVisible()
  expect(screen.getByText('已替换 3 处敏感值。 1 段正文无法按字段脱敏，已省略。')).toBeVisible()
  expect(usePrefs.getState().exportSanitize).toMatchObject({ redact: true, fields: 'phone，email ,', omitClientInfo: true })
})

test('取消文件选择时关闭对话框且不弹结果', async () => {
  wails.handlers.set('ExportSessions', () => null)
  const user = await openFileMenu()
  await user.click(screen.getByText('导出 HAR…'))
  await user.click(screen.getByRole('button', { name: '导出…' }))
  await waitFor(() => expect(wails.call).toHaveBeenCalledWith(bridgeName('ExportSessions'), [], expect.anything()))
  expect(screen.queryByText('导出完成')).not.toBeInTheDocument()
  expect(screen.queryByRole('dialog', { name: '导出 HAR' })).not.toBeInTheDocument()
})

test('连接指南请求本机安装时，先在客户端确认再调用系统安装', async () => {
  const user = userEvent.setup()
  wails.handlers.set('InstallCAToSystem', () => undefined)
  render(<Workbench />)
  await waitFor(() => expect(wails.listeners.has('certificate_install_requested')).toBe(true))

  emitTraffic('certificate_install_requested', undefined)

  expect(await screen.findByRole('alertdialog')).toHaveTextContent('安装根证书到本机')
  expect(wails.call).not.toHaveBeenCalledWith(bridgeName('InstallCAToSystem'))
  await user.click(screen.getByRole('button', { name: '安装到本机' }))
  await waitFor(() => expect(wails.call).toHaveBeenCalledWith(bridgeName('InstallCAToSystem')))
})

test('启动时未信任当前根证书则提示安装，取消后本次挂载不再提示', async () => {
  const user = userEvent.setup()
  wails.handlers.set('IsCATrusted', () => false)
  const { rerender } = render(<Workbench />)

  const dialog = await screen.findByRole('alertdialog')
  expect(dialog).toHaveTextContent('安装根证书到本机')
  expect(dialog).toHaveTextContent('本机尚未信任当前 Sniffy 根证书')
  expect(dialog).toHaveTextContent('HTTPS')
  expect(wails.call).toHaveBeenCalledWith(bridgeName('IsCATrusted'))
  expect(wails.call).not.toHaveBeenCalledWith(bridgeName('InstallCAToSystem'))

  await user.click(screen.getByRole('button', { name: '取消' }))
  rerender(<Workbench />)

  expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
  expect(
    wails.call.mock.calls.filter(([name]) => name === bridgeName('IsCATrusted'))
  ).toHaveLength(1)
  expect(wails.call).not.toHaveBeenCalledWith(bridgeName('InstallCAToSystem'))
})

test.each([
  ['当前根证书已受信任', (): boolean => true],
  [
    '无法检测系统信任状态',
    (): boolean => {
      throw new Error('无法读取系统信任库')
    },
  ],
] as const)('启动时%s不弹安装提示', async (_name, checkTrust) => {
  vi.spyOn(console, 'warn').mockImplementation(() => {})
  wails.handlers.set('IsCATrusted', checkTrust)
  await act(async () => {
    render(<Workbench />)
  })

  expect(wails.call).toHaveBeenCalledWith(bridgeName('IsCATrusted'))
  expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
  expect(wails.call).not.toHaveBeenCalledWith(bridgeName('InstallCAToSystem'))
})

test('确认启动证书提示后安装，完成时显示成功结果', async () => {
  const user = userEvent.setup()
  const installation = deferred<void>()
  wails.handlers.set('IsCATrusted', () => false)
  wails.handlers.set('InstallCAToSystem', () => installation.promise)
  render(<Workbench />)

  await user.click(await screen.findByRole('button', { name: '安装到本机' }))

  expect(wails.call).toHaveBeenCalledWith(bridgeName('InstallCAToSystem'))
  expect(screen.getByRole('button', { name: '安装到本机' })).toBeDisabled()
  expect(screen.getByRole('button', { name: '取消' })).toBeDisabled()
  expect(screen.getByRole('button', { name: '不再提示' })).toBeDisabled()
  await user.keyboard('{Escape}')
  expect(screen.getByRole('alertdialog')).toHaveTextContent('安装根证书到本机')
  await act(async () => {
    installation.resolve()
  })

  expect(screen.getByRole('alertdialog')).toHaveTextContent('安装成功')
  expect(screen.getByRole('alertdialog')).toHaveTextContent(
    '已成功安装到系统信任库。'
  )
})

test('启动提示中的证书安装失败时显示失败原因', async () => {
  const user = userEvent.setup()
  wails.handlers.set('IsCATrusted', () => false)
  wails.handlers.set('InstallCAToSystem', () => {
    throw new Error('无法写入系统信任库')
  })
  render(<Workbench />)

  await user.click(await screen.findByRole('button', { name: '安装到本机' }))

  expect(await screen.findByText('安装失败')).toBeVisible()
  expect(screen.getByRole('alertdialog')).toHaveTextContent('无法写入系统信任库')
  expect(screen.queryByRole('button', { name: '安装到本机' })).not.toBeInTheDocument()
})

test('启动检测延迟返回时不重开已手动取消的证书安装提示', async () => {
  const user = userEvent.setup()
  const trust = deferred<boolean>()
  wails.handlers.set('IsCATrusted', () => trust.promise)
  render(<Workbench />)
  await waitFor(() => {
    expect(wails.call).toHaveBeenCalledWith(bridgeName('IsCATrusted'))
    expect(wails.listeners.has('certificate_install_requested')).toBe(true)
  })

  emitTraffic('certificate_install_requested', undefined)
  await user.click(await screen.findByRole('button', { name: '取消' }))
  await act(async () => {
    trust.resolve(false)
  })

  expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
  expect(wails.call).not.toHaveBeenCalledWith(bridgeName('InstallCAToSystem'))
})

test('不再提示会保存偏好并跳过后续启动检测，仍可手动安装', async () => {
  const user = userEvent.setup()
  wails.handlers.set('IsCATrusted', () => false)
  const { unmount } = render(<Workbench />)

  await user.click(await screen.findByRole('button', { name: '不再提示' }))

  expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
  expect(usePrefs.getState().skipCertificatePrompt).toBe(true)
  const saved = JSON.parse(localStorage.getItem('sniffy-prefs')!)
  expect(saved.state.skipCertificatePrompt).toBe(true)
  expect(wails.call).not.toHaveBeenCalledWith(bridgeName('InstallCAToSystem'))

  unmount()
  wails.call.mockClear()
  await act(async () => {
    render(<Workbench />)
  })

  expect(wails.call).not.toHaveBeenCalledWith(bridgeName('IsCATrusted'))
  expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()

  emitTraffic('certificate_install_requested', undefined)

  expect(screen.getByRole('alertdialog')).toHaveTextContent('安装根证书到本机')
  expect(screen.queryByRole('button', { name: '不再提示' })).not.toBeInTheDocument()
  await user.click(screen.getByRole('button', { name: '安装到本机' }))
  expect(wails.call).toHaveBeenCalledWith(bridgeName('InstallCAToSystem'))
})

function imageSession(id: string, contentType: string): HttpSession {
  const s = httpSession(id, 'completed')
  return {
    ...s,
    response: {
      id: `${id}r`,
      requestId: id,
      status: 200,
      statusText: 'OK',
      headers: { 'Content-Type': contentType },
      timestamp: '2026-10-08T10:00:00Z',
      size: 64,
      responseTime: 10,
    },
  }
}

test('筛选图片时以缩略图网格展示，与列表共用选中行，可切回列表', async () => {
  usePrefs.getState().set({ imageGrid: true })
  wails.handlers.set('GetSessions', () => ({
    data: [imageSession('a.png', 'image/png'), imageSession('b.json', 'application/json'), imageSession('c.svg', 'image/svg+xml')],
    total: 3,
  }))
  const user = userEvent.setup()
  render(<Workbench />)
  await waitFor(() => expect(screen.getAllByText(/example\.com/).length).toBeGreaterThan(0))

  expect(screen.queryByRole('button', { name: '缩略图网格' })).toBeNull()
  await user.click(screen.getByRole('button', { name: '图片' }))

  const card = await screen.findByTitle('https://example.com/a.png')
  expect(card.querySelector('img')?.getAttribute('src')).toBe('/body/a.png?source=response')
  expect(screen.getByTitle('https://example.com/c.svg')).toBeVisible()
  expect(screen.queryByTitle('https://example.com/b.json')).toBeNull()

  await user.click(card)
  expect(await screen.findByText('响应体')).toBeVisible()

  await user.click(screen.getByRole('button', { name: '列表视图' }))
  expect(usePrefs.getState().imageGrid).toBe(false)
  expect(screen.queryByTitle('https://example.com/a.png')).toBeNull()
  expect(screen.getAllByText('/a.png').length).toBeGreaterThan(0)
})

test('TUN 模式：根证书未信任时可坚持开启，运行中常驻未解密标记，点击安装根证书', async () => {
  usePrefs.getState().set({ skipCertificatePrompt: true })
  wails.handlers.set('IsCATrusted', () => false)
  wails.handlers.set('StartTun', () => ({ revision: 1, state: 'starting' }))
  const user = userEvent.setup()
  render(<Workbench />)

  await user.click(screen.getByRole('button', { name: '开启 TUN 模式（不走系统代理的程序也能抓包）' }))
  const prompt = await screen.findByRole('alertdialog')
  expect(prompt).toHaveTextContent('根证书未被系统信任')
  await user.click(within(prompt).getByRole('button', { name: '仍然开启' }))
  expect(wails.call).toHaveBeenCalledWith(bridgeName('StartTun'))
  expect(await screen.findByText('TUN 开启中…')).toBeVisible()
  expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()

  emitTraffic('tun_state', { revision: 2, state: 'running', name: 'sniffy0', caUntrusted: true })
  expect(screen.getByText('TUN 已开启')).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'HTTPS 未解密' }))
  expect(screen.getByRole('alertdialog')).toHaveTextContent('安装根证书到本机')
  await user.click(screen.getByRole('button', { name: '取消' }))

  emitTraffic('tun_state', { revision: 3, state: 'running', name: 'sniffy0' })
  expect(screen.queryByRole('button', { name: 'HTTPS 未解密' })).not.toBeInTheDocument()
})

test('TUN 模式：未信任提示里选择安装根证书时转入安装确认，不开启', async () => {
  usePrefs.getState().set({ skipCertificatePrompt: true })
  wails.handlers.set('IsCATrusted', () => false)
  const user = userEvent.setup()
  render(<Workbench />)

  await user.click(screen.getByRole('button', { name: '开启 TUN 模式（不走系统代理的程序也能抓包）' }))
  await user.click(await screen.findByRole('button', { name: '安装根证书' }))
  expect(screen.getByRole('alertdialog')).toHaveTextContent('安装根证书到本机')
  expect(wails.call).not.toHaveBeenCalledWith(bridgeName('InstallCAToSystem'))
  expect(wails.call).not.toHaveBeenCalledWith(bridgeName('StartTun'))
})

test('TUN 模式：关闭中不能操作，关闭超时弹窗显示原因并附说明，网卡移除后回到关闭', async () => {
  wails.handlers.set('GetTunStatus', () => ({ revision: 1, state: 'running', name: 'sniffy0' }))
  const user = userEvent.setup()
  render(<Workbench />)
  expect(await screen.findByText('TUN 已开启')).toBeVisible()

  emitTraffic('tun_state', { revision: 2, state: 'stopping', name: 'sniffy0' })
  expect(screen.getByText('TUN 关闭中…')).toBeVisible()
  expect(screen.getByRole('button', { name: 'TUN 模式正在关闭' })).toBeDisabled()
  emitTraffic('tun_state', { revision: 3, state: 'stopping', name: 'sniffy0', error: 'helper 没有在 10s 内拆掉虚拟网卡 sniffy0' })
  expect(screen.getByRole('button', { name: '虚拟网卡移除后才能再次开启' })).toBeDisabled()
  const dialog = screen.getByRole('alertdialog')
  expect(dialog).toHaveTextContent('TUN 模式出错')
  expect(dialog).toHaveTextContent('helper 没有在 10s 内拆掉虚拟网卡 sniffy0')
  expect(dialog).toHaveTextContent('网卡移除后状态会自动更新')
  await user.click(within(dialog).getByRole('button', { name: '关闭' }))
  expect(wails.call).not.toHaveBeenCalledWith(bridgeName('StopTun'))
  expect(screen.getByText('TUN 等待网卡移除')).toBeVisible()

  emitTraffic('tun_state', { revision: 4, state: 'off' })
  expect(screen.queryByText('TUN 等待网卡移除')).not.toBeInTheDocument()
  expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
})

test('TUN 模式：开启失败而网卡可能还在时弹窗附说明，网卡移除后同一原因的失败只留在状态栏，关闭后回到关闭', async () => {
  const cause = '等待 helper 开启网卡: i/o timeout'
  wails.handlers.set('GetTunStatus', () => ({ revision: 1, state: 'starting' }))
  wails.handlers.set('StopTun', () => ({ revision: 4, state: 'off' }))
  const user = userEvent.setup()
  render(<Workbench />)
  expect(await screen.findByText('TUN 开启中…')).toBeVisible()

  emitTraffic('tun_state', { revision: 2, state: 'stopping', error: cause })
  let dialog = screen.getByRole('alertdialog')
  expect(dialog).toHaveTextContent(cause)
  expect(dialog).toHaveTextContent('网卡移除后状态会自动更新')
  await user.click(within(dialog).getByRole('button', { name: '关闭' }))

  emitTraffic('tun_state', { revision: 3, state: 'failed', error: cause })
  expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
  await user.click(screen.getByRole('button', { name: 'TUN 出错' }))
  dialog = screen.getByRole('alertdialog')
  expect(dialog).toHaveTextContent(cause)
  expect(dialog).not.toHaveTextContent('网卡移除后状态会自动更新')
  await user.click(within(dialog).getByRole('button', { name: '关闭' }))
  expect(wails.call).toHaveBeenCalledWith(bridgeName('StopTun'))
  await waitFor(() => expect(screen.queryByRole('button', { name: 'TUN 出错' })).not.toBeInTheDocument())
})

test('TUN 模式：打开窗口前就已失败的只在状态栏常驻，点开查看、关闭后清除', async () => {
  wails.handlers.set('GetTunStatus', () => ({ revision: 3, state: 'failed', error: '虚拟网卡已失效（helper 退出）' }))
  wails.handlers.set('StopTun', () => ({ revision: 4, state: 'off' }))
  const user = userEvent.setup()
  render(<Workbench />)
  const failed = await screen.findByRole('button', { name: 'TUN 出错' })
  expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
  await user.click(failed)
  expect(wails.call).not.toHaveBeenCalledWith(bridgeName('StopTun'))
  const dialog = screen.getByRole('alertdialog')
  expect(dialog).toHaveTextContent('虚拟网卡已失效（helper 退出）')
  await user.click(within(dialog).getByRole('button', { name: '关闭' }))
  expect(wails.call).toHaveBeenCalledWith(bridgeName('StopTun'))
  await waitFor(() => expect(screen.queryByRole('button', { name: 'TUN 出错' })).not.toBeInTheDocument())
})

test('套用已保存的筛选替换芯片与搜索条件，并展开搜索行', async () => {
  usePrefs.getState().set({
    searchVisible: false,
    savedFilters: [
      { id: 'f1', name: '只看 JSON', chips: {}, conditions: [{ field: 'path', op: 'endsWith', value: '.json' }], logic: 'and' },
    ],
  })
  wails.handlers.set('GetSessions', () => ({
    data: [imageSession('a.png', 'image/png'), imageSession('b.json', 'application/json')],
    total: 2,
  }))
  const user = userEvent.setup()
  render(<Workbench />)
  await waitFor(() => expect(screen.getAllByText('/a.png').length).toBeGreaterThan(0))

  await user.click(screen.getByRole('button', { name: '图片' }))
  await user.click(screen.getByRole('button', { name: '已保存的筛选' }))
  await user.click(screen.getByRole('menuitem', { name: '只看 JSON' }))

  expect(usePrefs.getState().searchVisible).toBe(true)
  expect(screen.getByRole('textbox', { name: '搜索流量' })).toHaveValue('.json')
  await waitFor(() => expect(screen.queryAllByText('/a.png')).toHaveLength(0))
  expect(screen.getAllByText('/b.json').length).toBeGreaterThan(0)
  usePrefs.getState().set({ searchVisible: false, savedFilters: [] })
})

test('MCP 页的记录定位会话：被筛选挡住时清掉筛选再选中，会话已不在时说明', async () => {
  usePrefs.getState().set({
    savedFilters: [
      { id: 'f1', name: '只看 JSON', chips: {}, conditions: [{ field: 'path', op: 'endsWith', value: '.json' }], logic: 'and' },
    ],
  })
  wails.handlers.set('GetSessions', () => ({
    data: [imageSession('a.png', 'image/png'), imageSession('b.json', 'application/json')],
    total: 2,
  }))
  const call = { time: '2026-10-08T10:00:00Z', client: 'Claude Code', transport: 'socket', args: '{}', result: 'ok' }
  wails.handlers.set('GetMCPActivity', () => [
    { ...call, tool: 'send_request', objects: ['a.png'], args: '{"url":"/a.png"}' },
    { ...call, time: '2026-10-08T10:00:01Z', tool: 'send_request', objects: ['gone'], args: '{"url":"/gone"}' },
  ])
  const user = userEvent.setup()
  const openMcp = async () => {
    await user.click(screen.getByRole('button', { name: '视图' }))
    await user.click(await screen.findByText('MCP'))
  }
  render(<Workbench />)
  await waitFor(() => expect(screen.getAllByText('/a.png').length).toBeGreaterThan(0))
  await user.click(screen.getByRole('button', { name: '已保存的筛选' }))
  await user.click(screen.getByRole('menuitem', { name: '只看 JSON' }))
  await waitFor(() => expect(screen.queryAllByText('/a.png')).toHaveLength(0))

  await openMcp()
  await user.click(await screen.findByRole('tab', { name: /^操作记录/ }))
  await user.click(await screen.findByText('{"url":"/a.png"}'))
  await user.click(screen.getByRole('button', { name: '定位会话 a.png' }))
  await waitFor(() => expect(document.querySelector('.wb-traffic-row-focused')).toHaveTextContent('/a.png'))
  expect(screen.getByRole('textbox', { name: '搜索流量' })).toHaveValue('')

  await openMcp()
  await user.click(await screen.findByRole('tab', { name: /^操作记录/ }))
  await user.click(await screen.findByText('{"url":"/gone"}'))
  await user.click(screen.getByRole('button', { name: '定位会话 gone' }))
  expect(await screen.findByText('这条会话已不在列表里（可能已被删除或清空）。')).toBeVisible()
  usePrefs.getState().set({ searchVisible: false, savedFilters: [] })
})

function bodySession(id: string, req: string, res: string): HttpSession {
  const s = imageSession(id, 'text/plain')
  return {
    ...s,
    request: { ...s.request, method: 'POST', body: req, size: req.length, textBody: req !== '' },
    response: { ...s.response!, body: res, size: res.length, textBody: res !== '' },
  }
}

test('按响应体搜索交给后端判定，只列出命中的会话', async () => {
  usePrefs.getState().set({
    searchVisible: false,
    savedFilters: [
      { id: 'f1', name: '含 token', chips: {}, conditions: [{ field: 'resBody', op: 'contains', value: 'token' }], logic: 'and' },
    ],
  })
  wails.handlers.set('GetSessions', () => ({
    data: [bodySession('a', '', '{"token":1}'), bodySession('b', '', 'plain')],
    total: 2,
  }))
  wails.handlers.set('SearchSessionBodies', q => (q as { ids: string[] }).ids.filter(id => id === 'a'))
  const user = userEvent.setup()
  render(<Workbench />)
  await waitFor(() => expect(screen.getAllByText('/b').length).toBeGreaterThan(0))

  await user.click(screen.getByRole('button', { name: '已保存的筛选' }))
  await user.click(screen.getByRole('menuitem', { name: '含 token' }))

  // 后端答复之前两条都不列出，答复后只留命中的。
  await waitFor(() => expect(screen.getAllByText('/a').length).toBeGreaterThan(0))
  expect(screen.queryAllByText('/b')).toHaveLength(0)
  expect(
    wails.call.mock.calls.filter(([name]) => name === bridgeName('SearchSessionBodies')).map(([, q]) => q)
  ).toEqual([{ side: 'response', op: 'contains', value: 'token', ids: expect.arrayContaining(['a', 'b']) }])
  usePrefs.getState().set({ searchVisible: false, savedFilters: [] })
})

test('右键复制请求体与响应体时按需取正文', async () => {
  const session = bodySession('a', 'q=1', 'pong')
  wails.handlers.set('GetSessions', () => ({ data: [session], total: 1 }))
  wails.handlers.set('GetSession', () => session)
  const user = userEvent.setup()
  render(<Workbench />)
  const path = (await screen.findAllByText('/a'))[0]

  for (const [label, text] of [['响应体', 'pong'], ['请求体', 'q=1']]) {
    await user.pointer({ keys: '[MouseRight]', target: path })
    const menu = within(screen.getByRole('button', { name: '选择' }).parentElement!)
    await user.hover(menu.getByRole('button', { name: '复制' }))
    const submenu = within((await screen.findByRole('button', { name: /^以 cURL \(bash\)/ })).parentElement!)
    await user.click(submenu.getByRole('button', { name: label }))
    await waitFor(async () => expect(await navigator.clipboard.readText()).toBe(text))
  }
  expect(wails.call.mock.calls.filter(([name]) => name === bridgeName('GetSession'))).toHaveLength(1)
})

test('正文没有文本可复制时，右键复制请求体与响应体不可点', async () => {
  const s = imageSession('a.png', 'image/png')
  const session = { ...s, request: { ...s.request, method: 'POST', size: 32 } }
  wails.handlers.set('GetSessions', () => ({ data: [session], total: 1 }))
  const user = userEvent.setup()
  render(<Workbench />)
  const path = (await screen.findAllByText('/a.png'))[0]

  await user.pointer({ keys: '[MouseRight]', target: path })
  const menu = within(screen.getByRole('button', { name: '选择' }).parentElement!)
  await user.hover(menu.getByRole('button', { name: '复制' }))
  const submenu = within((await screen.findByRole('button', { name: /^以 cURL \(bash\)/ })).parentElement!)
  expect(submenu.getByRole('button', { name: '请求体' })).toBeDisabled()
  expect(submenu.getByRole('button', { name: '响应体' })).toBeDisabled()
})
