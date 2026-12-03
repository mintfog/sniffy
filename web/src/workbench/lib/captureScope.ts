import { useEffect } from 'react'
import type { TFunction } from 'i18next'
import { create } from 'zustand'
import { Events } from '@wailsio/runtime'
import { ALL_CAPTURE_PROFILE, Bridge, type CaptureProfile, type CaptureProfiles } from '@/lib/bridge'

interface CaptureScopeState {
  /** 还没从后端取到时为 null（含浏览器直开、没有后端的预览）。 */
  data: CaptureProfiles | null
}

/** 抓取范围方案的共享状态：工具栏、设置页与会话右键各自改动后，后端推送 capture_scope，统一重新拉取。 */
export const useCaptureScope = create<CaptureScopeState>(() => ({ data: null }))

// 并发的拉取只采纳最后发出的那次，避免旧结果盖掉新结果。
let seq = 0

export function refreshCaptureScope(): Promise<void> {
  const id = ++seq
  return Bridge.getCaptureProfiles()
    .then((data) => {
      if (id === seq && Array.isArray(data?.profiles)) useCaptureScope.setState({ data })
    })
    .catch(() => {})
}

/** 用保存接口返回的方案立即更新共享状态，并作废还没返回的拉取：它们取到的可能是保存前的内容。 */
export function applySavedProfile(saved: CaptureProfile): void {
  seq++
  useCaptureScope.setState(({ data }) => ({
    data: data && { ...data, profiles: data.profiles.map((p) => (p.id === saved.id ? saved : p)) },
  }))
}

/** 挂载时拉取一次，此后随 capture_scope 事件刷新。同一窗口里挂几处都行。 */
export function useCaptureScopeSync(): void {
  useEffect(() => {
    void refreshCaptureScope()
    let off: (() => void) | undefined
    try {
      off = Events.On('capture_scope', () => void refreshCaptureScope())
    } catch {
      /* 非 Wails 环境没有事件 */
    }
    return () => off?.()
  }, [])
}

export function activeProfile(data: CaptureProfiles | null): CaptureProfile | undefined {
  return data?.profiles.find((p) => p.id === data.active)
}

export function isBuiltinProfile(p: CaptureProfile): boolean {
  return p.id === ALL_CAPTURE_PROFILE
}

/** 方案的显示名：内置方案按界面语言。 */
export function profileName(p: CaptureProfile, t: TFunction): string {
  return isBuiltinProfile(p) ? t('settings.captureScope.all') : p.name
}

/** 名单的路径只取最后一段：摘要放在工具栏里，一长串路径看不全。 */
function shortApp(entry: string): string {
  return entry.split(/[\\/]/).filter(Boolean).pop() ?? entry
}

/** 一行摘要（如「只抓 Chrome 等 2 个应用 · 3 个主机」）；不限应用也不限主机时为空串。 */
export function profileSummary(p: CaptureProfile, t: TFunction): string {
  const parts: string[] = []
  if (p.appMode !== 'all') {
    const apps = p.apps ?? []
    const list =
      apps.length === 0
        ? t('proxyBar.captureScope.noApps')
        : apps.length === 1
          ? shortApp(apps[0])
          : t('proxyBar.captureScope.appsMore', { first: shortApp(apps[0]), count: apps.length })
    parts.push(t(`proxyBar.captureScope.${p.appMode}`, { apps: list }))
  }
  if (p.hosts?.length) parts.push(t('proxyBar.captureScope.hosts', { count: p.hosts.length }))
  return parts.join(t('proxyBar.captureScope.separator'))
}
