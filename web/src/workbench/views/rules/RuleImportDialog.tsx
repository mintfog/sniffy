import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { AlertTriangle, FileUp, FolderOpen } from 'lucide-react'
import type { InterceptRule } from '@/types'
import {
  Bridge,
  type RuleImpactLevel,
  type RuleImportItem,
  type RuleImportPreview,
} from '@/lib/bridge'
import { Button } from '../../ui/controls'
import { cx } from '../../ui/primitives'
import { ShareDialogFrame } from './ShareDialogFrame'
import { shareError, sharedToIntercept } from './share'

const LEVEL_TONE: Record<RuleImpactLevel, string> = {
  high: 'bg-danger/15 text-danger',
  medium: 'bg-warn/15 text-warn',
  low: 'bg-elevated text-fg-muted',
}

interface RuleImportDialogProps {
  /** 条件摘要，与规则列表里的一致。 */
  summarize: (rule: InterceptRule) => string
  onImported: (rules: InterceptRule[]) => void
  onClose: () => void
}

export function RuleImportDialog({
  summarize,
  onImported,
  onClose,
}: RuleImportDialogProps) {
  const { t } = useTranslation()
  const [text, setText] = useState('')
  const [preview, setPreview] = useState<RuleImportPreview | null>(null)
  const [selected, setSelected] = useState<Set<number>>(new Set())
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')

  const load = async (input: string) => {
    if (!input.trim()) return
    setBusy(true)
    setError('')
    try {
      const result = await Bridge.previewRuleImport(input)
      setText(input)
      setPreview(result)
      setSelected(
        new Set(
          result.rules
            .filter(item => !item.error && !item.duplicate)
            .map(item => item.index)
        )
      )
    } catch (err) {
      setError(shareError(t, err))
    } finally {
      setBusy(false)
    }
  }

  const pickFile = async () => {
    setError('')
    try {
      const content = await Bridge.readRuleImportFile(
        t('rules.share.import.fileTitle')
      )
      if (content) await load(content)
    } catch (err) {
      setError(shareError(t, err))
    }
  }

  const submit = async () => {
    setBusy(true)
    setError('')
    try {
      const result = await Bridge.importRules(text, [...selected])
      onImported(result.rules ?? [])
    } catch (err) {
      setError(shareError(t, err))
      setBusy(false)
    }
  }

  const toggle = (index: number, on: boolean) =>
    setSelected(cur => {
      const next = new Set(cur)
      if (on) next.add(index)
      else next.delete(index)
      return next
    })

  const footer = preview ? (
    <>
      <Button
        className="mr-auto"
        disabled={busy}
        onClick={() => {
          setPreview(null)
          setError('')
        }}
      >
        {t('rules.share.import.back')}
      </Button>
      <Button onClick={onClose} disabled={busy}>
        {t('rules.share.cancel')}
      </Button>
      <Button
        variant="primary"
        disabled={busy || selected.size === 0}
        onClick={() => void submit()}
      >
        {t('rules.share.import.confirm', { count: selected.size })}
      </Button>
    </>
  ) : (
    <>
      <Button
        className="mr-auto"
        icon={<FolderOpen className="h-3.5 w-3.5" />}
        disabled={busy}
        onClick={() => void pickFile()}
      >
        {t('rules.share.import.pickFile')}
      </Button>
      <Button onClick={onClose} disabled={busy}>
        {t('rules.share.cancel')}
      </Button>
      <Button
        variant="primary"
        disabled={busy || !text.trim()}
        onClick={() => void load(text)}
      >
        {t('rules.share.import.preview')}
      </Button>
    </>
  )

  return (
    <ShareDialogFrame
      icon={<FileUp className="h-4 w-4 text-accent" />}
      title={t('rules.share.import.title')}
      closeLabel={t('rules.share.cancel')}
      busy={busy}
      footer={footer}
      onClose={onClose}
    >
      {preview ? (
        <div className="flex flex-col gap-3">
          <div className="flex items-baseline gap-2">
            <span className="truncate text-[13px] font-medium text-fg">
              {preview.name || t('rules.share.import.unnamed')}
            </span>
            <span className="shrink-0 text-2xs text-fg-faint">
              {t('rules.share.import.count', { count: preview.rules.length })}
            </span>
          </div>
          <p className="rounded-wb bg-inset px-3 py-2 text-2xs leading-relaxed text-fg-muted">
            {t('rules.share.import.disabledNote')}
          </p>
          <ul className="flex flex-col gap-2">
            {preview.rules.map(item => (
              <ImportItem
                key={item.index}
                item={item}
                summary={summarize(sharedToIntercept(item))}
                checked={selected.has(item.index)}
                onChange={on => toggle(item.index, on)}
              />
            ))}
          </ul>
        </div>
      ) : (
        <label className="flex flex-col gap-1.5">
          <span className="text-[12px] text-fg">
            {t('rules.share.import.pasteLabel')}
          </span>
          <textarea
            spellCheck={false}
            value={text}
            onChange={event => setText(event.target.value)}
            placeholder={t('rules.share.import.pastePlaceholder')}
            className="h-40 resize-none rounded-wb border border-line bg-inset px-2 py-1.5 font-mono text-[12px] text-fg outline-none placeholder:text-fg-faint focus:border-accent focus:bg-surface"
          />
        </label>
      )}
      {error && (
        <p role="alert" className="mt-3 text-2xs text-danger">
          {error}
        </p>
      )}
    </ShareDialogFrame>
  )
}

function ImportItem({
  item,
  summary,
  checked,
  onChange,
}: {
  item: RuleImportItem
  summary: string
  checked: boolean
  onChange: (on: boolean) => void
}) {
  const { t } = useTranslation()
  const invalid = !!item.error
  return (
    <li
      className={cx(
        'rounded-wb border border-line px-3 py-2.5',
        invalid && 'opacity-70'
      )}
    >
      <label className="flex items-start gap-2.5">
        <input
          type="checkbox"
          className="mt-0.5"
          checked={checked}
          disabled={invalid}
          onChange={event => onChange(event.target.checked)}
        />
        <span className="flex min-w-0 flex-1 flex-col gap-1">
          <span className="flex items-center gap-2">
            <span className="truncate text-[12px] font-medium text-fg">
              {item.rule.name}
            </span>
            {item.level && (
              <span
                className={cx(
                  'shrink-0 rounded px-1 text-[10px] leading-4',
                  LEVEL_TONE[item.level]
                )}
              >
                {t(`rules.share.level.${item.level}`)}
              </span>
            )}
            {item.duplicate && (
              <span className="shrink-0 rounded bg-elevated px-1 text-[10px] leading-4 text-fg-muted">
                {t('rules.share.import.duplicate')}
              </span>
            )}
          </span>
          <span className="truncate text-[11px] text-fg-faint">{summary}</span>
          {item.impacts?.map((impact, i) => (
            <span key={i} className="text-2xs leading-relaxed text-fg-muted">
              {t(
                `rules.share.impact.${impact.action}`,
                impact.target
                  ? { context: 'target', target: impact.target }
                  : undefined
              )}
            </span>
          ))}
          {item.anyHost && (
            <span className="flex items-center gap-1 text-2xs text-warn">
              <AlertTriangle className="h-3 w-3 shrink-0" />
              {t('rules.share.import.anyHost')}
            </span>
          )}
          {item.error && (
            <span className="break-all text-2xs text-danger">
              {t('rules.share.import.invalid', { error: item.error })}
            </span>
          )}
        </span>
      </label>
    </li>
  )
}
