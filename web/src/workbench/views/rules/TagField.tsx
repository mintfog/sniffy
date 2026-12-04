import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { X } from 'lucide-react'
import { addTags } from './share'

/** 规则的标签：回车、逗号或失焦时把输入框里的文字加成标签。 */
export function TagField({
  tags,
  onChange,
}: {
  tags: string[]
  onChange: (tags: string[]) => void
}) {
  const { t } = useTranslation()
  const [draft, setDraft] = useState('')
  const commit = (input: string) => {
    setDraft('')
    const next = addTags(tags, input)
    if (next.length !== tags.length) onChange(next)
  }
  return (
    <div className="flex min-h-7 w-full flex-wrap items-center gap-1 rounded-control border border-line bg-inset px-1.5 py-0.5 focus-within:border-accent">
      {tags.map(tag => (
        <span
          key={tag}
          className="flex items-center gap-0.5 rounded bg-elevated px-1.5 text-[11px] leading-5 text-fg-muted"
        >
          {tag}
          <button
            type="button"
            aria-label={t('rules.tags.remove', { tag })}
            title={t('rules.tags.remove', { tag })}
            onClick={() => onChange(tags.filter(item => item !== tag))}
            className="text-fg-faint hover:text-fg"
          >
            <X className="h-2.5 w-2.5" />
          </button>
        </span>
      ))}
      <input
        aria-label={t('rules.tags.label')}
        spellCheck={false}
        value={draft}
        onChange={event => {
          const value = event.target.value
          if (/[,，]/.test(value)) commit(value)
          else setDraft(value)
        }}
        onKeyDown={event => {
          if (event.key === 'Enter') {
            event.preventDefault()
            commit(draft)
          } else if (event.key === 'Backspace' && !draft && tags.length) {
            onChange(tags.slice(0, -1))
          }
        }}
        onBlur={() => commit(draft)}
        placeholder={tags.length ? '' : t('rules.tags.placeholder')}
        className="h-6 min-w-[80px] flex-1 bg-transparent text-2xs text-fg outline-none placeholder:text-fg-faint"
      />
    </div>
  )
}
