import { useCallback, useState } from 'react'
import { AppWindow } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Bridge, type AppCaptureChange } from '@/lib/bridge'
import { profileName, refreshCaptureScope } from '../lib/captureScope'
import type { TrafficRow } from '../lib/types'
import type { MenuNode } from '../ui/Menu'

export interface CaptureAppNotice {
  tone: 'success' | 'error'
  title: string
  message: string
}

/** 结果里最多列出的应用数，再多的只报总数。 */
const LISTED_APPS = 5

/** 流量行右键的「抓取范围」子菜单：只抓、不抓这条会话所属的应用（改当前方案），改完后给出说明。 */
export function useCaptureAppMenu() {
  const { t } = useTranslation()
  const [notice, setNotice] = useState<CaptureAppNotice | null>(null)

  const describe = useCallback(
    ({ app, profile, created }: AppCaptureChange, capture: boolean): CaptureAppNotice => {
      const include = profile.appMode === 'include'
      const apps = profile.apps ?? []
      const listed = apps.slice(0, LISTED_APPS).join(t('workbench.ctx.captureApp.separator'))
      const list = apps.length > LISTED_APPS ? t('workbench.ctx.captureApp.more', { list: listed, count: apps.length }) : listed
      const stateKey = include ? (apps.length > 0 ? 'onlyList' : 'nothing') : apps.length > 0 ? 'exceptList' : 'exceptNone'
      const name = profileName(profile, t)
      // 标题按改后的方案说：「只抓」在名单除外的方案上是把它移出排除名单，在只抓名单的方案上是追加进名单。
      const captureKey = !include ? 'unexcluded' : apps.length > 1 ? 'added' : 'captured'
      const titleKey = capture ? captureKey : include ? 'removed' : 'skipped'
      return {
        tone: 'success',
        title: t(`workbench.ctx.captureApp.${titleKey}`, { app }),
        message: [
          created ? t('workbench.ctx.captureApp.created', { profile: name }) : '',
          t(`workbench.ctx.captureApp.${stateKey}`, { list, profile: name }),
          t('workbench.ctx.captureApp.where'),
        ]
          .filter(Boolean)
          .join('\n'),
      }
    },
    [t],
  )

  const apply = useCallback(
    async (row: TrafficRow, capture: boolean) => {
      try {
        setNotice(describe(await Bridge.setAppCaptured(row.processPath ?? '', row.process ?? '', capture), capture))
        void refreshCaptureScope()
      } catch (e) {
        setNotice({ tone: 'error', title: t('workbench.ctx.captureApp.failed'), message: e instanceof Error ? e.message : String(e) })
      }
    },
    [describe, t],
  )

  const menuFor = useCallback(
    (row: TrafficRow): MenuNode[] => {
      if (!row.process && !row.processPath) return []
      return [
        {
          label: t('workbench.ctx.captureApp.title'),
          icon: AppWindow,
          submenu: [
            { label: t('workbench.ctx.captureApp.capture'), onSelect: () => void apply(row, true) },
            { label: t('workbench.ctx.captureApp.skip'), onSelect: () => void apply(row, false) },
          ],
        },
        { type: 'separator' },
      ]
    },
    [apply, t],
  )

  const clearNotice = useCallback(() => setNotice(null), [])

  return { menuFor, notice, clearNotice }
}
