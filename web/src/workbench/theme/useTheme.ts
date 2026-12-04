import { useCallback } from 'react'
import { usePrefs, useEffectiveTheme, type ThemeMode } from '../prefs'

export type { ThemeMode }

/**
 * 工作台主题（深/亮）。
 *
 * 已并入统一偏好 store（见 ../prefs）：主题与配色方案/密度等一同持久化、并跨窗口同步。
 * 本 hook 保留为兼容旧调用点的薄封装；CSS 变量的实际应用由 usePrefsBridge() 负责。
 * mode 是实际显示的主题；跟随系统时切换会固定到与当前显示相反的主题。
 */
export function useTheme() {
  const mode = useEffectiveTheme()
  const set = usePrefs((s) => s.set)

  const toggle = useCallback(() => set({ theme: mode === 'dark' ? 'light' : 'dark' }), [set, mode])

  return { mode, toggle, isDark: mode === 'dark' }
}
