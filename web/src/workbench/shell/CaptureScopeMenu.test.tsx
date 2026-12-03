import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, expect, test } from 'vitest'
import { bridgeName, resetWails, wails } from '@/test/wails'
import { useCaptureScope } from '../lib/captureScope'
import { CaptureScopeMenu } from './CaptureScopeMenu'

beforeEach(() => {
  resetWails()
  useCaptureScope.setState({ data: null })
})

const profiles = {
  active: 'p1',
  profiles: [
    { id: 'all', name: '', appMode: 'all' },
    { id: 'p1', name: '工作', appMode: 'include', apps: ['/Applications/Google Chrome.app', 'curl'], hosts: ['a.test', 'b.test', 'c.test'] },
    { id: 'p2', name: '手机', appMode: 'all', hosts: ['api.test'] },
  ],
}

test('显示当前方案与摘要，点开可切换方案或打开弹窗管理', async () => {
  let data = structuredClone(profiles)
  wails.handlers.set('GetCaptureProfiles', () => data)
  wails.handlers.set('SetActiveCaptureProfile', (id) => {
    data = { ...data, active: id as string }
  })
  const user = userEvent.setup()
  render(<CaptureScopeMenu />)
  const trigger = await screen.findByRole('button', { name: '抓取范围' })
  expect(trigger).toHaveTextContent('抓取范围工作只抓 Google Chrome.app 等 2 个应用 · 3 个主机')

  await user.click(trigger)
  await user.click(screen.getByRole('menuitem', { name: '手机' }))
  expect(wails.call).toHaveBeenCalledWith(bridgeName('SetActiveCaptureProfile'), 'p2')
  await waitFor(() => expect(trigger).toHaveTextContent('抓取范围手机1 个主机'))

  await user.click(trigger)
  await user.click(screen.getByRole('menuitem', { name: '管理方案…' }))
  const dialog = await screen.findByRole('dialog', { name: '抓取范围' })
  expect(within(within(dialog).getByRole('list', { name: '方案' })).getByRole('button', { name: /^手机/ })).toHaveAttribute('aria-current', 'true')
  expect(wails.call).not.toHaveBeenCalledWith(bridgeName('OpenWindow'), expect.anything(), expect.anything())
  await user.click(within(dialog).getByRole('button', { name: '关闭' }))
  expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
})

test('后端推送 capture_scope 时重新拉取；「全部」不显示摘要', async () => {
  let data = structuredClone(profiles)
  wails.handlers.set('GetCaptureProfiles', () => data)
  render(<CaptureScopeMenu />)
  const trigger = await screen.findByRole('button', { name: '抓取范围' })
  await waitFor(() => expect(trigger).toHaveTextContent('抓取范围工作'))
  data = { ...data, active: 'all' }
  wails.listeners.get('capture_scope')?.forEach((listener) => listener({ data: null }))
  await waitFor(() => expect(trigger).toHaveTextContent(/^抓取范围全部$/))
})
