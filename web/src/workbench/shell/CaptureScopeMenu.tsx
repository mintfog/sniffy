import { useRef, useState } from 'react'
import { ChevronDown, Crosshair } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Bridge } from '@/lib/bridge'
import { activeProfile, profileName, profileSummary, refreshCaptureScope, useCaptureScope, useCaptureScopeSync } from '../lib/captureScope'
import { ContextMenu, type MenuNode } from '../ui/Menu'
import { cx, Tooltip } from '../ui/primitives'
import { CaptureScopeDialog } from './CaptureScopeDialog'

/**
 * 代理栏里的抓取范围：当前方案名与一行摘要，点开切换方案或打开弹窗管理方案。限定了范围时着色并显示摘要，
 * 提示有流量不会被记录。
 */
export function CaptureScopeMenu() {
  const { t } = useTranslation()
  useCaptureScopeSync()
  const data = useCaptureScope((s) => s.data)
  const triggerRef = useRef<HTMLButtonElement>(null)
  const [menuAt, setMenuAt] = useState<{ x: number; y: number } | null>(null)
  const [managing, setManaging] = useState(false)
  const active = activeProfile(data)
  if (!data || !active) return null

  const name = profileName(active, t)
  const summary = profileSummary(active, t)
  const items: MenuNode[] = [
    ...data.profiles.map(
      (p): MenuNode => ({
        label: profileName(p, t),
        checked: p.id === data.active,
        onSelect: () => void Bridge.setActiveCaptureProfile(p.id).then(refreshCaptureScope, refreshCaptureScope),
      }),
    ),
    { type: 'separator' },
    { label: t('proxyBar.captureScope.manage'), onSelect: () => setManaging(true) },
  ]
  const toggle = () => {
    if (menuAt) {
      setMenuAt(null)
      return
    }
    const r = triggerRef.current?.getBoundingClientRect()
    setMenuAt(r ? { x: r.left, y: r.bottom + 4 } : { x: 0, y: 0 })
  }
  return (
    <>
      <Tooltip label={t('proxyBar.captureScope.hint')} placement="bottom">
        <button
          ref={triggerRef}
          type="button"
          onClick={toggle}
          aria-label={t('proxyBar.captureScope.label')}
          aria-haspopup="menu"
          className={cx(
            'group inline-flex h-5 min-w-0 shrink items-center gap-1 rounded-full px-2 text-[11px] leading-[14px] outline-none transition-colors focus-visible:shadow-focus',
            summary ? 'bg-accent/[.12] text-accent hover:bg-accent/[.18]' : 'text-fg-muted hover:bg-hover hover:text-fg',
          )}
        >
          <Crosshair className="h-3 w-3 shrink-0" />
          <span className="shrink-0">{t('proxyBar.captureScope.label')}</span>
          <span className="shrink-0 font-medium">{name}</span>
          {summary && <span className="min-w-0 truncate opacity-80">{summary}</span>}
          <ChevronDown className="h-3 w-3 shrink-0" />
        </button>
      </Tooltip>
      {menuAt && <ContextMenu x={menuAt.x} y={menuAt.y} items={items} trigger={triggerRef.current ?? undefined} onClose={() => setMenuAt(null)} />}
      {managing && <CaptureScopeDialog onClose={() => setManaging(false)} />}
    </>
  )
}
