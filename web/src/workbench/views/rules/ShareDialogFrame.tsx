import { useEffect, useId, type ReactNode } from 'react'
import { X } from 'lucide-react'

/** 规则导入、导出对话框共用的外框：标题栏、可滚动的正文与底栏。 */
export function ShareDialogFrame({
  icon,
  title,
  closeLabel,
  busy,
  footer,
  children,
  onClose,
}: {
  icon: ReactNode
  title: string
  closeLabel: string
  busy?: boolean
  footer: ReactNode
  children: ReactNode
  onClose: () => void
}) {
  const titleId = useId()
  useEffect(() => {
    const onKey = (event: KeyboardEvent) => {
      if (event.key === 'Escape' && !busy) onClose()
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [onClose, busy])

  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-overlay p-4"
      onClick={() => !busy && onClose()}
      role="presentation"
    >
      <div
        className="flex max-h-[85vh] w-full max-w-xl flex-col overflow-hidden rounded-lg border border-line bg-popover shadow-dialog"
        onClick={event => event.stopPropagation()}
        role="dialog"
        aria-modal="true"
        aria-labelledby={titleId}
      >
        <header className="flex shrink-0 items-center gap-2 border-b border-line px-4 py-3">
          {icon}
          <span id={titleId} className="text-[13px] font-semibold text-fg">
            {title}
          </span>
          <button
            type="button"
            onClick={onClose}
            disabled={busy}
            aria-label={closeLabel}
            title={closeLabel}
            className="ml-auto text-fg-faint hover:text-fg disabled:opacity-50"
          >
            <X className="h-4 w-4" />
          </button>
        </header>
        <div className="min-h-0 flex-1 overflow-auto px-4 py-4">{children}</div>
        <footer className="flex shrink-0 items-center justify-end gap-2 border-t border-line px-4 py-2.5">
          {footer}
        </footer>
      </div>
    </div>
  )
}
