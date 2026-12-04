import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { act, renderHook } from '@testing-library/react'
import { afterEach, beforeEach, expect, test } from 'vitest'
import { effectiveTheme, usePrefs, usePrefsBridge, type ThemePreference } from './prefs'
import { useTheme } from './theme/useTheme'

let systemDark = false
const listeners = new Set<() => void>()

function setSystemDark(dark: boolean) {
  systemDark = dark
  listeners.forEach((listener) => listener())
}

beforeEach(() => {
  systemDark = false
  listeners.clear()
  Object.defineProperty(window, 'matchMedia', {
    configurable: true,
    value: (query: string) => ({
      media: query,
      get matches() {
        return query === '(prefers-color-scheme: dark)' && systemDark
      },
      addEventListener: (_: string, listener: () => void) => listeners.add(listener),
      removeEventListener: (_: string, listener: () => void) => listeners.delete(listener),
    }),
  })
  usePrefs.getState().set({ theme: 'system' })
  localStorage.removeItem('sniffy-prefs')
  document.documentElement.removeAttribute('data-theme')
})

afterEach(() => {
  delete (window as { matchMedia?: unknown }).matchMedia
})

test('跟随系统时随系统深浅色切换', () => {
  renderHook(() => usePrefsBridge())
  expect(document.documentElement.dataset.theme).toBe('light')
  act(() => setSystemDark(true))
  expect(document.documentElement.dataset.theme).toBe('dark')
})

test('固定主题不随系统变化', () => {
  usePrefs.getState().set({ theme: 'light' })
  renderHook(() => usePrefsBridge())
  act(() => setSystemDark(true))
  expect(document.documentElement.dataset.theme).toBe('light')
})

test('跟随系统时切换主题固定到与当前显示相反的主题', () => {
  setSystemDark(true)
  const { result } = renderHook(() => useTheme())
  expect(result.current.isDark).toBe(true)
  act(() => result.current.toggle())
  expect(usePrefs.getState().theme).toBe('light')
})

test.each([
  [5, 'dark', 'system'],
  [5, 'light', 'system'],
  [6, 'light', 'light'],
])('version %i 的主题 %s 恢复后为 %s', async (version, theme, expected) => {
  localStorage.setItem('sniffy-prefs', JSON.stringify({ state: { theme }, version }))
  await usePrefs.persist.rehydrate()
  expect(usePrefs.getState().theme).toBe(expected)
})

const indexHtml = readFileSync(resolve(__dirname, '../../index.html'), 'utf8')
const firstFrameScript = /<script>([\s\S]*?)<\/script>/.exec(indexHtml)![1]

test.each<[string, number | null, ThemePreference | null, boolean]>([
  ['无偏好', null, null, true],
  ['跟随系统', 6, 'system', true],
  ['固定亮色', 6, 'light', true],
  ['固定深色', 6, 'dark', false],
  ['待迁移的旧偏好', 5, 'dark', false],
])('index.html 首帧主题与 effectiveTheme 一致：%s', async (_, version, theme, dark) => {
  if (version !== null) localStorage.setItem('sniffy-prefs', JSON.stringify({ state: { theme }, version }))
  setSystemDark(dark)
  new Function(firstFrameScript)()
  await usePrefs.persist.rehydrate()
  expect(document.documentElement.dataset.theme).toBe(effectiveTheme(usePrefs.getState().theme))
})
