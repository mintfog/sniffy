import { act, renderHook, waitFor } from '@testing-library/react'
import { beforeEach, expect, test } from 'vitest'
import { bridgeName, resetWails, wails } from '@/test/wails'
import { usePrefs, usePrefsBridge } from './prefs'

beforeEach(() => {
  resetWails()
  usePrefs.getState().set({ systemProxy: true })
})

test('后端推送 system_proxy 关闭时，开关同步关闭并下发', async () => {
  wails.handlers.set('GetConfig', () => ({ systemProxy: true }))
  wails.handlers.set('UpdateConfig', (patch) => patch)
  renderHook(() => usePrefsBridge())
  await waitFor(() => expect(wails.listeners.get('system_proxy')?.size).toBe(1))

  act(() => wails.listeners.get('system_proxy')?.forEach((listener) => listener({ data: false })))
  expect(usePrefs.getState().systemProxy).toBe(false)
  await waitFor(() => expect(wails.call).toHaveBeenCalledWith(bridgeName('UpdateConfig'), { systemProxy: false }))
})
