import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Check, FolderOpen, Pencil, Plus, X } from 'lucide-react'
import { Bridge, type AppChoice, type CaptureAppMode } from '@/lib/bridge'
import { detectPlatform } from '@/lib/platform'
import { MAX_APP_ENTRIES, parseAppEntries, type AppEntriesProblem } from '../../lib/appEntries'
import { Button } from '../../ui/controls'
import { cx, IconButton, ProcessAvatar } from '../../ui/primitives'
import { AppPicker } from './AppPicker'
import { ListTextarea } from './SettingsLayout'

export type ScopedAppMode = Exclude<CaptureAppMode, 'all'>

/**
 * 一种模式的应用名单：逐项列出并标出此刻有没有在运行。可以从正在联网的程序里勾选、选择程序文件，或手动编辑
 * （按本机平台的规则校验，与后端一致）；改动立即保存，显示后端规范化的结果。
 */
export function AppList({ mode, apps, onSave }: { mode: ScopedAppMode; apps: string[]; onSave: (apps: string[]) => Promise<unknown> }) {
  const { t } = useTranslation()
  const platform = detectPlatform()
  const running = useRunningApps(apps)
  const [problem, setProblem] = useState<AppEntriesProblem>()
  const [editing, setEditing] = useState(false)
  const [text, setText] = useState('')
  const [picking, setPicking] = useState(false)
  // 选择列表里带回的图标，名单里的其它项显示首字母。
  const [icons, setIcons] = useState<Record<string, AppChoice>>({})

  const replace = (next: string[]) => {
    if (next.length > MAX_APP_ENTRIES) {
      setProblem({ kind: 'tooMany', max: MAX_APP_ENTRIES })
      return
    }
    setProblem(undefined)
    onSave(next).catch(() => {})
  }
  const add = (entries: string[]) => replace([...apps, ...entries.filter((e) => !apps.includes(e))])
  const addPicked = (picked: AppChoice[]) => {
    setPicking(false)
    const byEntry = Object.fromEntries(picked.map((a) => [a.entry, a]))
    setIcons((prev) => ({ ...prev, ...byEntry }))
    add(picked.map((a) => a.entry))
  }
  const pickFile = () =>
    Bridge.pickProgram(t('settings.captureScope.pickProgramTitle'))
      .then((path) => path && add([path]))
      .catch(() => {})

  const startEditing = () => {
    setText(apps.join('\n'))
    setProblem(undefined)
    setEditing(true)
  }
  // 失焦即保存。点「完成」时输入框先失焦、内容已经保存过，finishEditing 只在内容有效时退出编辑。
  const saveText = () => {
    const parsed = parseAppEntries(text, platform)
    setProblem(parsed.problem)
    if (parsed.list) onSave(parsed.list).catch(() => {})
  }
  const finishEditing = () => {
    if (parseAppEntries(text, platform).list) setEditing(false)
  }

  const label = t('settings.captureScope.appList')
  const problemKey = problem?.kind === 'relative' && platform === 'windows' ? 'relativeWindows' : problem?.kind
  const error = problem && t(`settings.captureScope.appsErrors.${problemKey}`, problem)
  const hintKey = editing ? 'appsEditHint' : platform === 'mac' ? 'appsHintMac' : 'appsHint'
  return (
    <div className="settings-host-list">
      <div className="flex items-center gap-2">
        <div className="settings-field-label min-w-0 flex-1">{label}</div>
        {editing ? (
          <Button size="sm" icon={<Check className="h-3.5 w-3.5" />} onClick={finishEditing}>
            {t('settings.captureScope.doneEditing')}
          </Button>
        ) : (
          <>
            <Button size="sm" icon={<Plus className="h-3.5 w-3.5" />} onClick={() => setPicking(true)}>
              {t('settings.captureScope.addApps')}
            </Button>
            <Button size="sm" icon={<FolderOpen className="h-3.5 w-3.5" />} onClick={pickFile}>
              {t('settings.captureScope.pickProgram')}
            </Button>
            <IconButton size="sm" aria-label={t('settings.captureScope.editApps')} title={t('settings.captureScope.editApps')} onClick={startEditing}>
              <Pencil className="h-3.5 w-3.5" />
            </IconButton>
          </>
        )}
      </div>
      <div className="settings-field-hint">{t(`settings.captureScope.${hintKey}`)}</div>
      <div className="mt-2.5">
        {editing ? (
          <ListTextarea
            label={label}
            value={text}
            onChange={(v) => {
              setText(v)
              setProblem(undefined)
            }}
            onBlur={saveText}
            placeholder={t(`settings.captureScope.appsPlaceholder.${platform}`)}
            error={error}
          />
        ) : apps.length > 0 ? (
          <ul aria-label={label} className="max-h-72 divide-y divide-line overflow-y-auto border-y border-line">
            {apps.map((app, i) => (
              <li key={app} className="flex items-center gap-3 py-2">
                <ProcessAvatar name={appLabel(app)} iconData={icons[app]?.iconData} iconType={icons[app]?.iconType} size={20} />
                <div className="min-w-0 flex-1 truncate text-[13px] text-fg">{app}</div>
                {running && (
                  <span className={cx('shrink-0 text-2xs', running[i] ? 'text-ok' : 'text-fg-faint')}>
                    {t(running[i] ? 'settings.captureScope.running' : 'settings.captureScope.notRunning')}
                  </span>
                )}
                <IconButton size="sm" aria-label={t('settings.captureScope.removeApp', { app })} title={t('settings.captureScope.removeApp', { app })} onClick={() => replace(apps.filter((e) => e !== app))}>
                  <X className="h-3.5 w-3.5" />
                </IconButton>
              </li>
            ))}
          </ul>
        ) : (
          <div className="text-[12px] leading-relaxed text-fg-faint">{t(`settings.captureScope.appsEmpty.${mode}`)}</div>
        )}
        {!editing && error && (
          <div role="alert" className="mt-1 text-[12px] leading-relaxed text-danger">
            {error}
          </div>
        )}
      </div>
      {picking && <AppPicker listed={apps} onAdd={addPicked} onClose={() => setPicking(false)} />}
    </div>
  )
}

/** 名单里每一项此刻有没有进程在运行，与 apps 一一对应；名单变了、窗口获得焦点时重查，还没有结果时为 null。 */
function useRunningApps(apps: string[]): boolean[] | null {
  const [result, setResult] = useState<{ apps: string[]; running: boolean[] } | null>(null)
  const [focusTick, setFocusTick] = useState(0)
  useEffect(() => {
    const onFocus = () => setFocusTick((n) => n + 1)
    window.addEventListener('focus', onFocus)
    return () => window.removeEventListener('focus', onFocus)
  }, [])
  useEffect(() => {
    if (apps.length === 0) return
    let alive = true
    Bridge.getAppsRunning(apps)
      .then((running) => alive && setResult({ apps, running }))
      .catch(() => {})
    return () => {
      alive = false
    }
  }, [apps, focusTick])
  return result?.apps === apps ? result.running : null
}

/** 名单项的显示名：路径取最后一段，供首字母头像用。 */
function appLabel(entry: string): string {
  return entry.split(/[\\/]/).filter(Boolean).pop() ?? entry
}
