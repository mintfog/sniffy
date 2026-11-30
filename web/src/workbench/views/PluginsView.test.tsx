import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { EditorView } from '@codemirror/view'
import { beforeEach, expect, test } from 'vitest'
import { bridgeName, resetWails, wails } from '@/test/wails'
import { openPluginsWindow } from '../lib/windows'
import { PluginsView } from './PluginsView'

const mine = { id: 'mine', name: '我的插件', version: '1.0.0', description: '', enabled: true, whitelist: [] as string[] }
const agent = { id: 'agent', name: '模型写的插件', version: '1.0.0', description: '', enabled: false, createdBy: 'mcp:Claude Code' }

let source = 'function onRequest(f){}'

beforeEach(() => {
  resetWails()
  source = 'function onRequest(f){}'
  wails.handlers.set('GetPlugins', () => [mine])
  wails.handlers.set('GetPluginSource', () => source)
})

const sourceLoads = () => wails.call.mock.calls.filter(c => c[0] === bridgeName('GetPluginSource')).length

// 列表晚一点才回来，像真实的进程间调用那样。
const slowPlugins = (list: unknown[]) => wails.handlers.set('GetPlugins', () => new Promise(r => setTimeout(() => r(list), 20)))

const changed = () => act(async () => {
  await wails.emit('plugins_changed', null)
})

const editor = (container: HTMLElement) => EditorView.findFromDOM(container.querySelector('.cm-editor') as HTMLElement)!

async function opened() {
  const view = render(<PluginsView />)
  expect(await screen.findAllByText('我的插件')).not.toHaveLength(0)
  await waitFor(() => expect(editor(view.container).state.doc.toString()).toBe(source))
  return view
}

test('插件在别处增删改后按 plugins_changed 刷新，并标出 MCP 建的插件', async () => {
  await opened()
  expect(screen.queryByText('MCP')).not.toBeInTheDocument()

  wails.handlers.set('GetPlugins', () => [agent, mine])
  await changed()
  expect(await screen.findByText('模型写的插件')).toBeVisible()
  expect(screen.getByTitle('由 Claude Code 经 MCP 创建')).toHaveTextContent('MCP')
})

test('按 ID 定位插件：新窗口挂载时选中，开着的窗口收到定位后切换；有未保存的改动时先确认，目标已删除时不打扰', async () => {
  wails.handlers.set('GetPlugins', () => [mine, agent])
  await openPluginsWindow('agent')
  render(<PluginsView />)
  expect(await screen.findByDisplayValue('模型写的插件')).toBeInTheDocument()
  expect(wails.call.mock.calls.find(c => c[0] === bridgeName('OpenWindow'))?.slice(1)).toEqual(['plugins', 'plugin=agent'])

  await act(async () => {
    await openPluginsWindow('mine')
  })
  expect(await screen.findByDisplayValue('我的插件')).toBeInTheDocument()

  fireEvent.change(screen.getByDisplayValue('我的插件'), { target: { value: '本地改动' } })
  await act(async () => {
    await openPluginsWindow('deleted')
  })
  expect(await screen.findByText('插件 deleted 已删除或不存在。')).toBeVisible()
  expect(screen.queryByText('未保存的修改')).not.toBeInTheDocument()
  expect(screen.getByDisplayValue('本地改动')).toBeInTheDocument()
  fireEvent.click(screen.getByText('关闭'))

  await act(async () => {
    await openPluginsWindow('agent')
  })
  expect(await screen.findByText('未保存的修改')).toBeVisible()
  expect(screen.getByDisplayValue('本地改动')).toBeInTheDocument()
  await act(async () => {
    fireEvent.click(screen.getByText('放弃并切换'))
  })
  expect(await screen.findByDisplayValue('模型写的插件')).toBeInTheDocument()
})

test('确认放弃草稿时目标已被删除，不切换，草稿留着并说明', async () => {
  let list = [mine, agent]
  wails.handlers.set('GetPlugins', () => list)
  await opened()
  fireEvent.change(screen.getByDisplayValue('我的插件'), { target: { value: '本地改动' } })
  fireEvent.click(screen.getByText('模型写的插件'))
  expect(screen.getByText('未保存的修改')).toBeVisible()

  list = [mine]
  await changed()
  await waitFor(() => expect(screen.queryByText('模型写的插件')).not.toBeInTheDocument())
  fireEvent.click(screen.getByText('放弃并切换'))
  expect(await screen.findByText('插件 agent 已删除或不存在。')).toBeVisible()
  expect(screen.getByDisplayValue('本地改动')).toBeInTheDocument()
})

test('新窗口要定位的插件已删除时显示第一个插件并说明', async () => {
  await openPluginsWindow('deleted')
  render(<PluginsView />)
  expect(await screen.findByText('插件 deleted 已删除或不存在。')).toBeVisible()
  expect(screen.getByDisplayValue('我的插件')).toBeInTheDocument()
})

test('配置在别处改了，配置面板显示新值', async () => {
  await opened()
  slowPlugins([{ ...mine, name: '改过的名字', whitelist: ['https://api.example.com/*'] }])
  await changed()
  expect(await screen.findByDisplayValue('改过的名字')).toBeInTheDocument()
  expect(screen.getByDisplayValue('https://api.example.com/*')).toBeInTheDocument()
})

test('有未保存的配置改动时，别处的改动不覆盖本地内容', async () => {
  await opened()
  fireEvent.change(screen.getByDisplayValue('我的插件'), { target: { value: '本地改动' } })
  slowPlugins([{ ...mine, name: '改过的名字' }])
  await changed()
  expect(await screen.findAllByText('改过的名字')).not.toHaveLength(0)
  expect(screen.getByDisplayValue('本地改动')).toBeInTheDocument()
})

test('保存配置后刷新回来的是同样的内容，面板不重建，「已保存」提示与所在视图都留着', async () => {
  const schema = [{ key: 'mode', type: 'string' }]
  let current: Record<string, unknown> = { ...mine, settings: { mode: 'a' }, settingsSchema: schema }
  wails.handlers.set('GetPlugins', () => [current])
  wails.handlers.set('UpdatePluginManifest', (_id, patch) => {
    current = { ...current, ...(patch as Record<string, unknown>) }
    void wails.emit('plugins_changed', null)
    return null
  })
  await opened()
  fireEvent.click(screen.getByText('配置'))
  fireEvent.click(screen.getByText('JSON'))
  fireEvent.change(screen.getByDisplayValue('我的插件'), { target: { value: '新名字' } })
  await act(async () => {
    fireEvent.click(screen.getByText('应用'))
    await new Promise(r => setTimeout(r, 30))
  })
  expect(await screen.findAllByText('新名字')).not.toHaveLength(0)
  expect(screen.getByText('已保存')).toBeInTheDocument()
  // 仍在 JSON 视图：设置是 JSON 编辑器，不是表单里的输入框。
  expect(screen.getByLabelText('设置')).toHaveAttribute('contenteditable')
  expect(screen.queryByDisplayValue('a')).not.toBeInTheDocument()
})

test('保存配置后输入框显示存下的值：名称留空存成插件 ID，优先级无效存成 100，首尾空白去掉', async () => {
  let current: Record<string, unknown> = { ...mine, priority: 100 }
  wails.handlers.set('GetPlugins', () => [current])
  wails.handlers.set('UpdatePluginManifest', (_id, patch) => {
    current = { ...current, ...(patch as Record<string, unknown>) }
    void wails.emit('plugins_changed', null)
    return null
  })
  await opened()
  fireEvent.click(screen.getByText('配置'))
  fireEvent.change(screen.getByDisplayValue('我的插件'), { target: { value: '' } })
  fireEvent.change(screen.getByDisplayValue('100'), { target: { value: '0' } })
  fireEvent.change(screen.getByDisplayValue('1.0.0'), { target: { value: ' 2.0.0 ' } })
  await act(async () => {
    fireEvent.click(screen.getByText('应用'))
    await new Promise(r => setTimeout(r, 30))
  })
  expect(current).toMatchObject({ name: 'mine', priority: 100, version: '2.0.0' })
  expect(screen.getByText('已保存')).toBeInTheDocument()
  expect(screen.getByDisplayValue('mine')).toBeInTheDocument()
  expect(screen.getByDisplayValue('100')).toBeInTheDocument()
  expect(screen.getByDisplayValue('2.0.0')).toBeInTheDocument()
})

test('源码在别处改了，没有未保存的编辑时编辑器换成新源码', async () => {
  const { container } = await opened()
  source = 'function onRequest(f){ /* mcp */ }'
  await changed()
  await waitFor(() => expect(editor(container).state.doc.toString()).toBe(source))
})

test('有未保存的源码编辑时，别处的改动不覆盖编辑器', async () => {
  const { container } = await opened()
  const view = editor(container)
  act(() => view.dispatch({ changes: { from: 0, insert: '// 本地 ' } }))
  const local = view.state.doc.toString()
  source = 'function onRequest(f){ /* mcp */ }'
  await changed()
  await waitFor(() => expect(sourceLoads()).toBe(2))
  await new Promise(r => setTimeout(r, 10))
  expect(view.state.doc.toString()).toBe(local)
})

test('源码没变时 plugins_changed 不重建编辑器', async () => {
  const { container } = await opened()
  const view = editor(container)
  await changed()
  await waitFor(() => expect(sourceLoads()).toBe(2))
  expect(editor(container)).toBe(view)
})
