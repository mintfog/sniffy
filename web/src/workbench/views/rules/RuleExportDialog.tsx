import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import type { TFunction } from 'i18next'
import { AlertTriangle, Check, Copy, FileDown, Save } from 'lucide-react'
import { Bridge, type RuleExportScan, type RuleSecret } from '@/lib/bridge'
import { copyText } from '../../lib/clipboard'
import { Button, TextInput } from '../../ui/controls'
import { LoadingSpinner } from '../../ui/primitives'
import { ShareDialogFrame } from './ShareDialogFrame'
import { ruleBundleFileName, shareError } from './share'

function secretWhere(t: TFunction, s: RuleSecret): string {
  const where = t(
    s.section === 'conditions'
      ? 'rules.share.export.where.condition'
      : 'rules.share.export.where.action',
    { n: s.index + 1 }
  )
  const what =
    s.kind === 'header'
      ? t('rules.share.export.kind.header', { name: s.header })
      : t(`rules.share.export.kind.${s.kind}`)
  const parts = [where, what]
  if (s.fields?.length)
    parts.push(t('rules.share.export.fields', { fields: s.fields.join(', ') }))
  return parts.join(' · ')
}

interface RuleExportDialogProps {
  ids: string[]
  defaultName: string
  onClose: () => void
}

export function RuleExportDialog({
  ids,
  defaultName,
  onClose,
}: RuleExportDialogProps) {
  const { t } = useTranslation()
  const [scan, setScan] = useState<RuleExportScan | null>(null)
  const [keep, setKeep] = useState<Set<string>>(new Set())
  const [name, setName] = useState(defaultName)
  const [busy, setBusy] = useState(false)
  const [done, setDone] = useState<'copied' | 'saved' | null>(null)
  const [error, setError] = useState('')

  useEffect(() => {
    let alive = true
    Bridge.scanRuleExport(ids)
      .then(result => alive && setScan(result))
      .catch(err => {
        if (!alive) return
        setScan({ rules: [], secrets: [] })
        setError(shareError(t, err))
      })
    return () => {
      alive = false
    }
    // 只在打开时扫描一次，导出范围在对话框存续期间不变。
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  const ruleName = new Map(scan?.rules.map(r => [r.id, r.name]) ?? [])
  const rejected = scan?.rules.filter(r => r.error) ?? []
  const secrets = scan?.secrets ?? []
  const cleared = secrets.filter(s => !keep.has(s.id)).length

  const run = async (mode: 'copy' | 'save') => {
    setBusy(true)
    setError('')
    setDone(null)
    try {
      const out = await Bridge.exportRules(ids, name, [...keep])
      if (mode === 'copy') {
        if (await copyText(out.code)) setDone('copied')
        else setError(t('rules.share.export.copyFailed'))
      } else if (
        await Bridge.saveTextFile(ruleBundleFileName(name), out.bundle)
      ) {
        setDone('saved')
      }
    } catch (err) {
      setError(shareError(t, err))
    } finally {
      setBusy(false)
    }
  }

  const setCleared = (id: string, cleared: boolean) =>
    setKeep(cur => {
      const next = new Set(cur)
      if (cleared) next.delete(id)
      else next.add(id)
      return next
    })

  return (
    <ShareDialogFrame
      icon={<FileDown className="h-4 w-4 text-accent" />}
      title={t('rules.share.export.title', { count: ids.length })}
      closeLabel={t('rules.share.cancel')}
      busy={busy}
      onClose={onClose}
      footer={
        <>
          <span
            role="status"
            className="mr-auto flex items-center gap-1 text-2xs text-fg-faint"
          >
            {done && <Check className="h-3 w-3 text-ok" />}
            {done
              ? t(`rules.share.export.${done}`)
              : scan &&
                t('rules.share.export.clearedCount', { count: cleared })}
          </span>
          <Button onClick={onClose} disabled={busy}>
            {t('rules.share.close')}
          </Button>
          <Button
            icon={<Copy className="h-3.5 w-3.5" />}
            disabled={busy || !scan}
            onClick={() => void run('copy')}
          >
            {t('rules.share.export.copyCode')}
          </Button>
          <Button
            variant="primary"
            icon={<Save className="h-3.5 w-3.5" />}
            disabled={busy || !scan}
            onClick={() => void run('save')}
          >
            {t('rules.share.export.saveFile')}
          </Button>
        </>
      }
    >
      <div className="flex flex-col gap-4">
        <label className="flex items-center gap-2.5">
          <span className="shrink-0 text-2xs text-fg-muted">
            {t('rules.share.export.name')}
          </span>
          <TextInput
            value={name}
            onChange={event => {
              setName(event.target.value)
              setDone(null)
            }}
            className="w-full"
          />
        </label>
        <p className="-mt-2 text-2xs leading-relaxed text-fg-faint">
          {t('rules.share.export.nameHint')}
        </p>
        {!scan ? (
          <div className="flex items-center gap-2 text-2xs text-fg-faint">
            <LoadingSpinner className="h-3 w-3" />
            {t('rules.share.export.scanning')}
          </div>
        ) : (
          <section className="flex flex-col gap-2">
            <h3 className="text-[12px] font-medium text-fg">
              {t('rules.share.export.secretsTitle', { count: secrets.length })}
            </h3>
            {secrets.length === 0 ? (
              <p className="text-2xs text-fg-faint">
                {t('rules.share.export.noSecrets')}
              </p>
            ) : (
              <>
                <p className="text-2xs leading-relaxed text-fg-muted">
                  {t('rules.share.export.secretsHint')}
                </p>
                <ul className="flex flex-col gap-1.5">
                  {secrets.map(s => (
                    <li key={s.id}>
                      <label className="flex items-start gap-2.5 rounded-wb border border-line px-3 py-2">
                        <input
                          type="checkbox"
                          className="mt-0.5"
                          checked={!keep.has(s.id)}
                          onChange={event => {
                            setCleared(s.id, event.target.checked)
                            setDone(null)
                          }}
                          aria-label={t('rules.share.export.clear')}
                        />
                        <span className="flex min-w-0 flex-1 flex-col gap-0.5">
                          <span className="truncate text-[12px] text-fg">
                            {ruleName.get(s.ruleId) || t('rules.untitled')}
                          </span>
                          <span className="text-2xs text-fg-muted">
                            {secretWhere(t, s)}
                          </span>
                          {s.breaksImport && !keep.has(s.id) && (
                            <span className="text-2xs text-warn">
                              {t('rules.share.export.breaksImport')}
                            </span>
                          )}
                        </span>
                        <span className="shrink-0 text-2xs text-fg-faint">
                          {t(
                            keep.has(s.id)
                              ? 'rules.share.export.keep'
                              : 'rules.share.export.clear'
                          )}
                        </span>
                      </label>
                    </li>
                  ))}
                </ul>
              </>
            )}
          </section>
        )}
        {rejected.length > 0 && (
          <section className="flex flex-col gap-1.5 rounded-wb bg-inset px-3 py-2">
            <span className="flex items-center gap-1 text-2xs font-medium text-warn">
              <AlertTriangle className="h-3 w-3" />
              {t('rules.share.export.rejectedTitle', {
                count: rejected.length,
              })}
            </span>
            {rejected.map(r => (
              <span key={r.id} className="break-all text-2xs text-fg-muted">
                {t('rules.share.export.rejectedItem', {
                  name: r.name || t('rules.untitled'),
                  error: r.error,
                })}
              </span>
            ))}
          </section>
        )}
        {error && (
          <p role="alert" className="text-2xs text-danger">
            {error}
          </p>
        )}
      </div>
    </ShareDialogFrame>
  )
}
