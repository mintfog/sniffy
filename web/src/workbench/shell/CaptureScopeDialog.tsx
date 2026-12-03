import { useEffect, useRef, useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { CheckCircle2, Crosshair, Info, Plus, Trash2, X } from 'lucide-react'
import { Bridge, type CaptureAppMode, type CaptureProfile } from '@/lib/bridge'
import {
  applySavedProfile,
  isBuiltinProfile,
  profileName,
  profileSummary,
  refreshCaptureScope,
  useCaptureScope,
  useCaptureScopeSync,
} from '../lib/captureScope'
import { ConfirmDialog } from '../ui/ConfirmDialog'
import { Button, SegTabs, TextInput } from '../ui/controls'
import { cx, EmptyState, IconButton } from '../ui/primitives'
import { AppList } from '../views/settings/AppList'
import { HostListField } from '../views/settings/SettingsLayout'

const APP_MODES: CaptureAppMode[] = ['all', 'include', 'exclude']

/**
 * 管理抓取范围方案的弹窗，从代理栏的方案菜单打开。左侧列出方案，右侧编辑选中的那个；改动失焦或选定即保存，
 * 显示后端规范化的结果，后端拒绝时（名称重复、主机写法不对等）保留输入并显示原因。
 */
export function CaptureScopeDialog({ onClose }: { onClose: () => void }) {
  const { t } = useTranslation()
  useCaptureScopeSync()
  const data = useCaptureScope((s) => s.data)
  const dialogRef = useRef<HTMLDivElement>(null)
  const [selectedId, setSelectedId] = useState<string>()
  const [error, setError] = useState('')
  const [confirmDelete, setConfirmDelete] = useState(false)
  const saveQueue = useRef<Promise<unknown>>(Promise.resolve())

  useEffect(() => {
    // 选应用、确认删除也是弹窗，各自在 window 上响应 Esc；只有自己在最上层时才关，免得一次 Esc 连关两层。
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== 'Escape') return
      const modals = document.querySelectorAll('[aria-modal="true"]')
      if (modals[modals.length - 1] === dialogRef.current) onClose()
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [onClose])

  const selected = data && (data.profiles.find((p) => p.id === (selectedId ?? data.active)) ?? data.profiles[0])
  const report = (e: unknown) => setError(t('settings.captureScope.saveFailed', { error: e instanceof Error ? e.message : String(e) }))

  // 保存逐个进行，每次都以共享状态里最新的方案为底合并改动：失焦保存还没完成就改了别的项时，后一次保存
  // 不会拿渲染时的旧内容盖掉前一次。返回后端规范化的方案，保存失败时为 undefined。
  const save = (id: string, patch: Partial<CaptureProfile>): Promise<CaptureProfile | undefined> => {
    const run = saveQueue.current.then(async () => {
      const latest = useCaptureScope.getState().data?.profiles.find((p) => p.id === id)
      if (!latest) return undefined
      let saved: CaptureProfile | undefined
      try {
        saved = await Bridge.saveCaptureProfile({ ...latest, ...patch })
        applySavedProfile(saved)
        setError('')
      } catch (e) {
        report(e)
      }
      await refreshCaptureScope()
      return saved
    })
    saveQueue.current = run
    return run
  }
  const create = async () => {
    const taken = new Set(data?.profiles.map((p) => p.name.toLowerCase()))
    const base = t('settings.captureScope.defaultName')
    let name = base
    for (let i = 2; taken.has(name.toLowerCase()); i++) name = `${base} ${i}`
    try {
      const p = await Bridge.saveCaptureProfile({ id: '', name, appMode: 'all' })
      setSelectedId(p.id)
      setError('')
    } catch (e) {
      report(e)
    }
    await refreshCaptureScope()
  }
  const select = (id: string) => {
    setSelectedId(id)
    setError('')
  }
  const activate = (id: string) => Bridge.setActiveCaptureProfile(id).then(refreshCaptureScope, report)
  const remove = (id: string) => {
    setConfirmDelete(false)
    Bridge.deleteCaptureProfile(id)
      .then(() => setSelectedId(undefined), report)
      .finally(() => void refreshCaptureScope())
  }

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-overlay p-4" onClick={onClose} role="presentation">
      <div
        ref={dialogRef}
        className="flex h-[min(680px,90vh)] w-full max-w-3xl flex-col overflow-hidden rounded-lg border border-line bg-popover shadow-dialog"
        onClick={(e) => e.stopPropagation()}
        role="dialog"
        aria-modal="true"
        aria-labelledby="capture-scope-dialog-title"
      >
        <header className="flex shrink-0 items-center gap-2 border-b border-line px-4 py-3">
          <Crosshair className="h-4 w-4 text-accent" />
          <span id="capture-scope-dialog-title" className="text-[13px] font-semibold text-fg">
            {t('proxyBar.captureScope.label')}
          </span>
          <button
            type="button"
            onClick={onClose}
            aria-label={t('proxyBar.captureScope.close')}
            title={t('proxyBar.captureScope.close')}
            className="ml-auto text-fg-faint hover:text-fg"
          >
            <X className="h-4 w-4" />
          </button>
        </header>

        {data && selected && (
          <div className="flex min-h-0 flex-1">
            <aside className="flex w-56 shrink-0 flex-col border-r border-line bg-inset/40">
              <div className="p-3">
                <Button variant="primary" icon={<Plus className="h-3.5 w-3.5" />} onClick={() => void create()} className="h-8 w-full">
                  {t('settings.captureScope.newProfile')}
                </Button>
              </div>
              <ul aria-label={t('settings.captureScope.profile')} className="min-h-0 flex-1 space-y-1 overflow-y-auto px-2 pb-2">
                {data.profiles.map((p) => (
                  <li key={p.id}>
                    <ProfileItem
                      name={profileName(p, t)}
                      summary={profileSummary(p, t) || t('settings.captureScope.noLimit')}
                      active={p.id === data.active}
                      selected={p.id === selected.id}
                      onSelect={() => select(p.id)}
                    />
                  </li>
                ))}
              </ul>
            </aside>

            <section className="flex min-w-0 flex-1 flex-col overflow-y-auto">
              {isBuiltinProfile(selected) ? (
                <>
                  <PaneHeader active={selected.id === data.active} onActivate={() => void activate(selected.id)}>
                    <span className="min-w-0 flex-1 truncate text-[14px] font-semibold text-fg">{profileName(selected, t)}</span>
                  </PaneHeader>
                  {error && <SaveError message={error} />}
                  <div className="min-h-0 flex-1">
                    <EmptyState icon={<Crosshair className="h-6 w-6" />} title={t('settings.captureScope.noLimit')} hint={t('settings.captureScope.allHint')} />
                  </div>
                </>
              ) : (
                <ProfileEditor
                  key={selected.id}
                  profile={selected}
                  active={selected.id === data.active}
                  error={error}
                  onSave={(patch) => save(selected.id, patch)}
                  onActivate={() => void activate(selected.id)}
                  onDelete={() => setConfirmDelete(true)}
                />
              )}
            </section>
          </div>
        )}

        <footer className="flex shrink-0 gap-2 border-t border-line px-4 py-2.5 text-2xs leading-relaxed text-fg-faint">
          <Info className="mt-0.5 h-3 w-3 shrink-0" />
          <span>{t('settings.captureScope.note')}</span>
        </footer>
        {confirmDelete && selected && (
          <ConfirmDialog
            title={t('settings.captureScope.delete')}
            message={t(selected.id === data?.active ? 'settings.captureScope.deleteConfirmActive' : 'settings.captureScope.deleteConfirm', { name: selected.name })}
            confirmLabel={t('settings.captureScope.delete')}
            cancelLabel={t('settings.captureScope.cancel')}
            tone="danger"
            onConfirm={() => remove(selected.id)}
            onClose={() => setConfirmDelete(false)}
          />
        )}
      </div>
    </div>
  )
}

function ProfileItem({
  name,
  summary,
  active,
  selected,
  onSelect,
}: {
  name: string
  summary: string
  active: boolean
  selected: boolean
  onSelect: () => void
}) {
  const { t } = useTranslation()
  return (
    <button
      type="button"
      aria-current={selected ? 'true' : undefined}
      onClick={onSelect}
      title={summary}
      className={cx(
        'flex w-full flex-col gap-1 rounded-lg px-2.5 py-2 text-left outline-none transition-colors focus-visible:shadow-focus',
        selected ? 'wb-row-current bg-row-selected' : 'hover:bg-hover',
      )}
    >
      <span className="flex w-full items-center gap-2">
        <span className="min-w-0 flex-1 truncate text-[13px] font-medium text-fg">{name}</span>
        {active && (
          <span className="shrink-0 rounded-full bg-ok/[.12] px-1.5 text-[10px] font-medium leading-4 text-ok">{t('settings.captureScope.active')}</span>
        )}
      </span>
      <span className="block w-full truncate text-[11px] text-fg-faint">{summary}</span>
    </button>
  )
}

/** 右侧顶部一行：方案名，右边是「设为当前方案」或「当前方案」标记，最右是 extra（如删除）。 */
function PaneHeader({ active, onActivate, extra, children }: { active: boolean; onActivate: () => void; extra?: ReactNode; children: ReactNode }) {
  const { t } = useTranslation()
  return (
    <div className="flex shrink-0 items-center gap-2 border-b border-line px-4 py-3">
      {children}
      {active ? (
        <span className="inline-flex shrink-0 items-center gap-1 text-[12px] font-medium text-ok">
          <CheckCircle2 className="h-3.5 w-3.5" />
          {t('settings.captureScope.active')}
        </span>
      ) : (
        <Button size="sm" icon={<CheckCircle2 className="h-3.5 w-3.5" />} onClick={onActivate}>
          {t('settings.captureScope.activate')}
        </Button>
      )}
      {extra}
    </div>
  )
}

function SaveError({ message }: { message: string }) {
  return (
    <div role="alert" className="px-4 pt-3 text-[12px] leading-relaxed text-danger">
      {message}
    </div>
  )
}

/** 一个用户方案的名称、应用条件与主机白名单。不限应用时名单不显示，内容仍保留在方案里。 */
function ProfileEditor({
  profile,
  active,
  error,
  onSave,
  onActivate,
  onDelete,
}: {
  profile: CaptureProfile
  active: boolean
  error: string
  onSave: (patch: Partial<CaptureProfile>) => Promise<CaptureProfile | undefined>
  onActivate: () => void
  onDelete: () => void
}) {
  const { t } = useTranslation()
  const [name, setName] = useState(profile.name)
  const [hosts, setHosts] = useState(() => (profile.hosts ?? []).join('\n'))
  // 方案的主机白名单在别处改了时跟着换。
  const savedHosts = (profile.hosts ?? []).join('\n')
  useEffect(() => setHosts(savedHosts), [savedHosts])
  useEffect(() => setName(profile.name), [profile.name])
  const saveHosts = () => {
    const list = hosts
      .split(/\r?\n/)
      .map((s) => s.trim())
      .filter(Boolean)
    // 保存成功后换成后端规范化的写法：规范化的结果可能与原先相同（只差大小写或多了重复项），上面的同步不会触发。
    // 被拒绝时方案没变，输入框保留原样供修改。
    void onSave({ hosts: list }).then((saved) => saved && setHosts((saved.hosts ?? []).join('\n')))
  }
  return (
    <>
      <PaneHeader
        active={active}
        onActivate={onActivate}
        extra={
          <IconButton size="sm" tone="danger" aria-label={t('settings.captureScope.delete')} title={t('settings.captureScope.delete')} onClick={onDelete}>
            <Trash2 className="h-3.5 w-3.5" />
          </IconButton>
        }
      >
        <TextInput
          aria-label={t('settings.captureScope.name')}
          value={name}
          maxLength={64}
          onChange={(e) => setName(e.target.value)}
          onBlur={() => name.trim() !== profile.name && void onSave({ name })}
          className="min-w-0 flex-1 border-transparent px-2 text-[14px] font-semibold hover:border-line focus:border-line"
        />
      </PaneHeader>
      {error && <SaveError message={error} />}
      <div className="divide-y divide-line">
        <div className="settings-host-list" role="group" aria-label={t('settings.captureScope.appMode')}>
          <div className="settings-field-label">{t('settings.captureScope.appMode')}</div>
          <div className="settings-field-hint">{t('settings.captureScope.appModeHint')}</div>
          <SegTabs
            value={profile.appMode}
            onChange={(appMode) => void onSave({ appMode })}
            options={APP_MODES.map((m) => ({ key: m, label: t(`settings.captureScope.appModes.${m}`) }))}
            className="mt-2.5"
          />
        </div>
        {profile.appMode !== 'all' && (
          <AppList key={profile.appMode} mode={profile.appMode} apps={profile.apps ?? []} onSave={(apps) => onSave({ apps })} />
        )}
        <HostListField
          label={t('settings.captureScope.hosts')}
          hint={t('settings.captureScope.hostsHint')}
          value={hosts}
          onChange={setHosts}
          onBlur={saveHosts}
          placeholder={t('settings.captureScope.hostsPlaceholder')}
        />
      </div>
    </>
  )
}
