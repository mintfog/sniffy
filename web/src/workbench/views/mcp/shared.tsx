import { useEffect, useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { Check, Copy } from 'lucide-react'
import { copyText } from '../../lib/clipboard'
import { Button } from '../../ui/controls'
import { cx } from '../../ui/primitives'

/** 复制按钮：复制成功后短暂显示对勾。text 为函数时在点击时取值。 */
export function CopyButton({
  label,
  text,
  children,
}: {
  label: string
  text: string | (() => Promise<string>)
  children?: ReactNode
}) {
  const { t } = useTranslation()
  const [copied, setCopied] = useState(false)
  useEffect(() => {
    if (!copied) return
    const timer = setTimeout(() => setCopied(false), 1500)
    return () => clearTimeout(timer)
  }, [copied])
  const copy = async () => {
    const value = typeof text === 'string' ? text : await text().catch(() => '')
    if (value && (await copyText(value))) setCopied(true)
  }
  return (
    <Button
      size="sm"
      aria-label={label}
      icon={copied ? <Check className="h-3.5 w-3.5" /> : <Copy className="h-3.5 w-3.5" />}
      onClick={() => void copy()}
    >
      {copied ? t('mcp.copied') : (children ?? t('mcp.copy'))}
    </Button>
  )
}

/** prose 用于成段的文字（如交给 AI 的提示词）：自动换行、正文字体。 */
export function Snippet({ text, label, prose }: { text: string; label: string; prose?: boolean }) {
  return (
    <div className="relative rounded-wb border border-line bg-inset">
      <pre
        className={cx(
          'px-3 py-2.5 pr-20 text-fg',
          prose ? 'whitespace-pre-wrap break-words font-sans text-[13px] leading-5' : 'overflow-x-auto whitespace-pre font-mono text-[12px] leading-[18px]',
        )}
      >
        {text}
      </pre>
      <div className="absolute right-2 top-2">
        <CopyButton label={label} text={text} />
      </div>
    </div>
  )
}

export function Row({
  label,
  hint,
  children,
  labelWidth = 'w-40',
}: {
  label: ReactNode
  hint?: ReactNode
  children?: ReactNode
  labelWidth?: string
}) {
  return (
    <div className="flex min-h-[44px] items-center gap-4 px-4 py-2">
      <div className={cx('shrink-0 text-[13px] font-medium text-fg', labelWidth)}>{label}</div>
      <div className="min-w-0 flex-1 text-[12px] leading-4 text-fg-muted">{hint}</div>
      {children && <div className="flex shrink-0 items-center gap-2">{children}</div>}
    </div>
  )
}

export function Notice({ tone, children }: { tone: 'warn' | 'danger' | 'muted'; children: ReactNode }) {
  return (
    <div
      role={tone === 'muted' ? undefined : 'alert'}
      className={cx(
        'px-4 py-2.5 text-[12px] leading-relaxed',
        tone === 'warn' ? 'text-warn' : tone === 'danger' ? 'text-danger' : 'text-fg-muted',
      )}
    >
      {children}
    </div>
  )
}
