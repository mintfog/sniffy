import {
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
  type MouseEvent as ReactMouseEvent,
} from 'react'
import { Events } from '@wailsio/runtime'
import { useTranslation } from 'react-i18next'
import type { TFunction } from 'i18next'
import {
  Check,
  Copy,
  FileDown,
  FileUp,
  Filter,
  ListFilter,
  MoreHorizontal,
  Plus,
  Power,
  PowerOff,
  Search,
  Share2,
  Shuffle,
  SlidersHorizontal,
  Trash2,
  X,
} from 'lucide-react'
import { Bridge } from '@/lib/bridge'
import { takeRuleSelection } from '../lib/windows'
import { Button, TextInput, Toggle } from '../ui/controls'
import { SelectMenu } from '../ui/SelectMenu'
import { RegexPreview } from '../ui/RegexPreview'
import { cx, EmptyState, IconButton, LoadingSpinner } from '../ui/primitives'
import { SplitView, StatusFooter } from '../ui/native'
import { ContextMenu, type MenuNode } from '../ui/Menu'
import { ConfirmDialog } from '../ui/ConfirmDialog'
import { RuleActions } from './rules/RuleActions'
import { RuleImportDialog } from './rules/RuleImportDialog'
import { RuleExportDialog } from './rules/RuleExportDialog'
import { TagField } from './rules/TagField'
import { ACTION_ICON } from './rules/actions'
import './rules/rules.css'
import type { InterceptRule } from '@/types'
import {
  agentSource,
  importSource,
  mergeRules,
  toInterceptRule,
  toLocalRule,
  type Condition,
  type ConditionOp,
  type ConditionType,
  type Rule,
} from '../lib/rulesMap'

const conditionTypeOptions = (
  t: TFunction
): { value: ConditionType; label: string }[] => [
  { value: 'url', label: 'URL' },
  { value: 'host', label: 'Host' },
  { value: 'path', label: 'Path' },
  { value: 'method', label: t('rules.cond.type.method') },
  { value: 'reqHeader', label: t('rules.cond.type.reqHeader') },
  { value: 'status', label: t('rules.cond.type.status') },
  { value: 'query', label: t('rules.cond.type.query') },
]

const conditionOpOptions = (
  t: TFunction
): { value: ConditionOp; label: string }[] => [
  { value: 'eq', label: t('rules.cond.op.eq') },
  { value: 'ne', label: t('rules.cond.op.ne') },
  { value: 'contains', label: t('rules.cond.op.contains') },
  { value: 'prefix', label: t('rules.cond.op.prefix') },
  { value: 'suffix', label: t('rules.cond.op.suffix') },
  { value: 'regex', label: t('rules.cond.op.regex') },
]

const CONDITION_TYPE_LABEL: Record<ConditionType, string> = {
  url: 'URL',
  host: 'Host',
  path: 'Path',
  method: 'Method',
  reqHeader: 'Header',
  status: 'Status',
  query: 'Query',
}

type SourceFilter = 'all' | 'user' | 'mcp' | 'import'

const sourceFilterOptions = (
  t: TFunction
): { value: SourceFilter; label: string }[] => [
  { value: 'all', label: t('rules.source.all') },
  { value: 'user', label: t('rules.source.user') },
  { value: 'mcp', label: t('rules.source.mcp') },
  { value: 'import', label: t('rules.source.import') },
]

const ruleSource = (rule: Rule): Exclude<SourceFilter, 'all'> =>
  agentSource(rule) !== null
    ? 'mcp'
    : importSource(rule) !== null
      ? 'import'
      : 'user'

const matchesSource = (rule: Rule, source: SourceFilter) =>
  source === 'all' || ruleSource(rule) === source

/** 标签筛选的「全部」，不会与标签重名：标签去掉了首尾空白。 */
const ALL_TAGS = ' all'

let seq = 100
const nextId = (p: string) => `${p}${seq++}`

// 创建失败时保留本地草稿；临时标识不能用于后端更新。
const isTempId = (id: string) => !id || id.startsWith('rtmp')

function summarize(rule: Rule, t: TFunction): string {
  if (rule.conditions.length === 0) return t('rules.summary.none')
  const sep = rule.logic === 'and' ? ' · ' : ' | '
  return rule.conditions
    .map(
      c =>
        `${CONDITION_TYPE_LABEL[c.type]} ${t(`rules.cond.op.${c.op}`)} ${c.value || '…'}`
    )
    .join(sep)
}

export function RulesView() {
  const { t } = useTranslation()
  const moreId = useId()
  const newRuleId = useId()
  const [rules, setRules] = useState<Rule[]>([])
  const [selectedId, setSelectedId] = useState<string>('')
  const [query, setQuery] = useState('')
  const [source, setSource] = useState<SourceFilter>('all')
  const [tagFilter, setTagFilter] = useState(ALL_TAGS)
  const [listMenu, setListMenu] = useState<{
    x: number
    y: number
    trigger: HTMLElement
  } | null>(null)
  const [importOpen, setImportOpen] = useState(false)
  const [exportTarget, setExportTarget] = useState<{
    ids: string[]
    name: string
  } | null>(null)
  const [deleteGroup, setDeleteGroup] = useState<Rule[] | null>(null)
  const listMenuId = useId()
  const [ready, setReady] = useState(false)
  const [loadError, setLoadError] = useState(false)
  /** 拉取规则列表期间不提示「规则不存在」，定位目标可能还在路上。 */
  const [pulling, setPulling] = useState(false)
  const [ctxMenu, setCtxMenu] = useState<{
    x: number
    y: number
    ruleId: string
    trigger: HTMLElement
  } | null>(null)
  const [saveStates, setSaveStates] = useState<
    Record<string, 'pending' | 'saving' | 'saved' | 'error'>
  >({})
  const [focusNameId, setFocusNameId] = useState<string | null>(null)
  const nameRef = useRef<HTMLInputElement>(null)

  const rulesRef = useRef(rules)
  rulesRef.current = rules
  const deletedRef = useRef(new Set<string>())
  const saveRequests = useRef(new Map<string, Promise<boolean>>())
  const saveTimers = useRef<Record<string, ReturnType<typeof setTimeout>>>({})
  // 本窗口每次写入规则都记一个递增序号；拉取开始之后写过的规则，拉回的列表可能还是旧的。
  const writeSeq = useRef(0)
  const lastWrite = useRef(new Map<string, number>())
  const noteWrite = (id: string) => lastWrite.current.set(id, ++writeSeq.current)

  const conditionTypeOpts = useMemo(() => conditionTypeOptions(t), [t])
  const conditionOpOpts = useMemo(() => conditionOpOptions(t), [t])
  const sourceOpts = useMemo(() => sourceFilterOptions(t), [t])

  useEffect(() => {
    let alive = true
    let target =
      takeRuleSelection() ||
      new URLSearchParams(window.location.search).get('rule') ||
      ''
    setSelectedId(target)
    // 规则可能由别的窗口或 MCP 增删改，也可能到期：拉全量后合入，不覆盖正在编辑、保存中或拉取开始后
    // 本窗口写过的规则；本窗口删掉的不补回，删除请求可能尚未落盘。同一时刻只有一个拉取在途，
    // 在途时收到 rules_changed 就在它结束后再拉一次。
    let syncing = false
    let dirty = false
    let locates = 0
    const sync = () => {
      if (syncing) return
      syncing = true
      dirty = false
      const seen = locates
      const since = writeSeq.current
      const busy = (id: string) =>
        id in saveTimers.current ||
        saveRequests.current.has(id) ||
        (lastWrite.current.get(id) ?? 0) > since
      setPulling(true)
      setLoadError(false)
      Bridge.getRules()
        .then(list => {
          if (!alive) return
          syncing = false
          const fresh = (list ?? []).filter(r => !deletedRef.current.has(r.id))
          setReady(true)
          setRules(cur => mergeRules(cur, fresh, busy, isTempId))
          setSelectedId(cur => cur || fresh[0]?.id || '')
          // 拉取途中收到的定位目标可能在这份列表之后才创建。
          if (dirty || (locates !== seen && !fresh.some(r => r.id === target))) sync()
          else setPulling(false)
        })
        .catch(() => {
          if (!alive) return
          syncing = false
          setPulling(false)
          setLoadError(true)
        })
    }
    sync()
    let off = () => {}
    let offChanged = () => {}
    try {
      offChanged = Events.On('rules_changed', () => {
        if (syncing) dirty = true
        else sync()
      })
      off = Events.On('rule_select', (event: { data?: unknown }) => {
        if (typeof event.data !== 'string' || !event.data) return
        takeRuleSelection()
        setQuery('')
        setSource('all')
        setTagFilter(ALL_TAGS)
        setSelectedId(event.data)
        target = event.data
        locates++
        if (!rulesRef.current.some(r => r.id === target) && !deletedRef.current.has(target)) sync()
      })
    } catch {
      // 定位事件仅用于跨窗口跳转，订阅失败不影响规则编辑。
    }
    return () => {
      alive = false
      off()
      offChanged()
    }
  }, [])

  const allTags = [...new Set(rules.flatMap(r => r.tags ?? []))].sort((a, b) =>
    a.localeCompare(b)
  )
  // 选中的标签被删光后回到全部。
  const tag = allTags.includes(tagFilter) ? tagFilter : ALL_TAGS
  const tagOpts = [
    { value: ALL_TAGS, label: t('rules.tags.all') },
    ...allTags.map(value => ({ value, label: value })),
  ]
  const searchQuery = query.toLowerCase()
  const filtered = rules
    .filter(
      r =>
        matchesSource(r, source) &&
        (tag === ALL_TAGS || (r.tags ?? []).includes(tag)) &&
        (r.name.toLowerCase().includes(searchQuery) ||
          summarize(r, t).toLowerCase().includes(searchQuery))
    )
    .sort((a, b) => a.priority - b.priority)
  const selected = rules.find(r => r.id === selectedId) ?? null
  const lookupError =
    selectedId && !selected && !pulling
      ? loadError
        ? 'failed'
        : ready
          ? 'missing'
          : ''
      : ''
  const enabledCount = rules.filter(r => r.enabled).length

  useEffect(() => {
    if (!focusNameId || selectedId !== focusNameId) return
    nameRef.current?.focus()
    nameRef.current?.select()
    setFocusNameId(null)
  }, [focusNameId, selectedId])

  const saveRule = (rule: Rule) => {
    setSaveStates(states => ({ ...states, [rule.id]: 'saving' }))
    // 同一规则按编辑顺序写入，避免较早的请求在新编辑之后落盘。
    const previous = saveRequests.current.get(rule.id) ?? Promise.resolve(true)
    const request = previous
      .then(() => Bridge.updateRule(rule.id, toInterceptRule(rule)))
      .then(updated => {
        noteWrite(rule.id)
        if (!updated) return false
        // 只记下后端的版本与只读字段，内容以本地为准，免得覆盖保存途中的新编辑。
        setRules(rules =>
          rules.map(item =>
            item.id === rule.id
              ? {
                  ...item,
                  updatedAt: updated.updatedAt || undefined,
                  createdBy: updated.createdBy || undefined,
                  expiresAt: updated.expiresAt || undefined,
                }
              : item
          )
        )
        return true
      })
      .catch(() => false)
    saveRequests.current.set(rule.id, request)
    void request.then(saved => {
      if (saveRequests.current.get(rule.id) !== request) return
      saveRequests.current.delete(rule.id)
      if (saveTimers.current[rule.id]) return
      setSaveStates(states => ({
        ...states,
        [rule.id]: saved ? 'saved' : 'error',
      }))
    })
  }
  const scheduleSave = (rule: Rule) => {
    if (isTempId(rule.id)) return
    setSaveStates(states => ({ ...states, [rule.id]: 'pending' }))
    clearTimeout(saveTimers.current[rule.id])
    saveTimers.current[rule.id] = setTimeout(() => {
      delete saveTimers.current[rule.id]
      saveRule(rule)
    }, 400)
  }
  useEffect(
    () => () => Object.values(saveTimers.current).forEach(clearTimeout),
    []
  )

  const patchRule = (rule: Rule, patch: Partial<Rule>) => {
    const next = { ...rule, ...patch }
    setRules(rules => rules.map(item => (item.id === rule.id ? next : item)))
    scheduleSave(next)
  }

  const toggleRuleEnabled = (rule: Rule, enabled: boolean) => {
    // 开关影响实时流量，立即提交完整编辑，并取消持有旧开关状态的防抖保存。
    clearTimeout(saveTimers.current[rule.id])
    delete saveTimers.current[rule.id]
    const next = { ...rule, enabled }
    setRules(rules => rules.map(item => (item.id === rule.id ? next : item)))
    if (!isTempId(rule.id)) saveRule(next)
  }

  const createRule = async (draft: Rule) => {
    const created = await Bridge.createRule(toInterceptRule(draft)).catch(
      () => null
    )
    const rule = created ? toLocalRule(created) : draft
    if (created) noteWrite(rule.id)
    // 创建引起的 rules_changed 可能先一步把它拉了回来。
    setRules(rules =>
      rules.some(r => r.id === rule.id) ? rules : [...rules, rule]
    )
    setSelectedId(rule.id)
    setQuery('')
    setSource('all')
    setTagFilter(ALL_TAGS)
    setFocusNameId(rule.id)
  }

  const onImported = (created: InterceptRule[]) => {
    setImportOpen(false)
    if (!created.length) return
    created.forEach(r => noteWrite(r.id))
    setRules(cur => {
      const known = new Set(cur.map(r => r.id))
      return [...cur, ...created.filter(r => !known.has(r.id)).map(toLocalRule)]
    })
    setSelectedId(created[0].id)
    setQuery('')
    setSource('import')
    setTagFilter(ALL_TAGS)
  }

  const exportRules = (list: Rule[], name: string) => {
    const ids = list.map(r => r.id).filter(id => !isTempId(id))
    if (ids.length) setExportTarget({ ids, name })
  }

  // 标签组操作的对象是整组，不受搜索词与来源筛选影响。
  const groupRules =
    tag === ALL_TAGS ? [] : rules.filter(r => (r.tags ?? []).includes(tag))

  const addRule = () =>
    createRule({
      id: nextId('rtmp'),
      name: t('rules.untitled'),
      enabled: true,
      priority: (rules.reduce((m, x) => Math.max(m, x.priority), 0) || 0) + 10,
      note: '',
      logic: 'and',
      conditions: [{ id: nextId('c'), type: 'host', op: 'eq', value: '' }],
      actions: [],
    })

  const deleteRule = (id: string) => {
    deletedRef.current.add(id)
    clearTimeout(saveTimers.current[id])
    delete saveTimers.current[id]
    Bridge.deleteRule(id).catch(() => {})
    setRules(rs => rs.filter(r => r.id !== id))
    setSelectedId(cur => (cur === id ? '' : cur))
    if (selectedId === id)
      document.getElementById(newRuleId)?.focus({ preventScroll: true })
  }

  const duplicateRule = (source: Rule) =>
    createRule({
      ...source,
      id: nextId('rtmp'),
      name: `${source.name} ${t('rules.duplicateSuffix')}`,
      conditions: source.conditions.map(condition => ({
        ...condition,
        id: nextId('c'),
      })),
      actions: source.actions.map(action => ({ ...action, id: nextId('a') })),
    })

  const handleRuleContextMenu = (
    id: string,
    e: ReactMouseEvent<HTMLElement>
  ) => {
    e.preventDefault()
    e.stopPropagation()
    setSelectedId(id)
    setCtxMenu({
      x: e.clientX,
      y: e.clientY,
      ruleId: id,
      trigger: e.currentTarget,
    })
  }

  const contextRule = rules.find(rule => rule.id === ctxMenu?.ruleId)
  const ctxItems: MenuNode[] = contextRule
    ? [
        {
          label: contextRule.enabled
            ? t('rules.context.disable')
            : t('rules.context.enable'),
          icon: contextRule.enabled ? PowerOff : Power,
          onSelect: () => toggleRuleEnabled(contextRule, !contextRule.enabled),
        },
        {
          label: t('rules.context.duplicate'),
          icon: Copy,
          onSelect: () => void duplicateRule(contextRule),
        },
        {
          label: t('rules.context.export'),
          icon: FileDown,
          disabled: isTempId(contextRule.id),
          onSelect: () => exportRules([contextRule], contextRule.name),
        },
        { type: 'separator' },
        {
          label: t('rules.context.delete'),
          icon: Trash2,
          danger: true,
          onSelect: () => deleteRule(contextRule.id),
        },
      ]
    : []

  const listItems: MenuNode[] = [
    {
      label: t('rules.share.menu.import'),
      icon: FileUp,
      onSelect: () => setImportOpen(true),
    },
    {
      label: t('rules.share.menu.export', { count: filtered.length }),
      icon: FileDown,
      disabled: !filtered.some(r => !isTempId(r.id)),
      onSelect: () =>
        exportRules(
          filtered,
          tag === ALL_TAGS ? t('rules.share.export.defaultName') : tag
        ),
    },
    ...(groupRules.length
      ? ([
          { type: 'separator' },
          { type: 'label', label: t('rules.tags.group', { tag }) },
          {
            label: t('rules.tags.enableAll'),
            icon: Power,
            onSelect: () =>
              groupRules.forEach(r => !r.enabled && toggleRuleEnabled(r, true)),
          },
          {
            label: t('rules.tags.disableAll'),
            icon: PowerOff,
            onSelect: () =>
              groupRules.forEach(r => r.enabled && toggleRuleEnabled(r, false)),
          },
          {
            label: t('rules.tags.deleteAll'),
            icon: Trash2,
            danger: true,
            onSelect: () => setDeleteGroup(groupRules),
          },
        ] satisfies MenuNode[])
      : []),
  ]

  const updateCondition = (
    rule: Rule,
    condId: string,
    patch: Partial<Condition>
  ) => {
    patchRule(rule, {
      conditions: rule.conditions.map(c =>
        c.id === condId ? { ...c, ...patch } : c
      ),
    })
  }

  const selectedSaveState = selected
    ? isTempId(selected.id)
      ? 'draft'
      : (saveStates[selected.id] ?? 'saved')
    : 'saved'

  return (
    <SplitView
      status={
        <StatusFooter
          left={t('rules.statusbar', {
            total: rules.length,
            enabled: enabledCount,
          })}
        />
      }
      sidebar={
        <aside className="flex w-[210px] shrink-0 flex-col border-r border-line bg-inset/40 max-[800px]:w-[190px] min-[1000px]:w-56">
          <div className="px-4 pt-5 pb-4">
            <div className="mb-3 flex items-center gap-2">
              <h1 className="text-[14px] font-semibold">{t('rules.title')}</h1>
              <span className="text-2xs text-fg-faint">{rules.length}</span>
              <IconButton
                id={listMenuId}
                size="sm"
                className="ml-auto"
                title={t('rules.share.menu.label')}
                aria-label={t('rules.share.menu.label')}
                aria-haspopup="menu"
                aria-expanded={!!listMenu}
                onClick={event => {
                  if (listMenu) {
                    setListMenu(null)
                    return
                  }
                  const rect = event.currentTarget.getBoundingClientRect()
                  setListMenu({
                    x: rect.left,
                    y: rect.bottom + 4,
                    trigger: event.currentTarget,
                  })
                }}
              >
                <Share2 className="h-3.5 w-3.5" />
              </IconButton>
            </div>
            <Button
              id={newRuleId}
              variant="primary"
              icon={<Plus className="h-3.5 w-3.5" />}
              onClick={addRule}
              className="h-8 w-full"
            >
              {t('rules.newRule')}
            </Button>
            <div className="mt-3 flex h-8 items-center gap-2 rounded-control bg-elevated/60 px-2 text-fg-faint">
              <Search className="h-3.5 w-3.5 shrink-0" />
              <input
                aria-label={t('rules.searchPlaceholder')}
                spellCheck={false}
                value={query}
                onChange={event => setQuery(event.target.value)}
                placeholder={t('rules.searchPlaceholder')}
                className="min-w-0 flex-1 bg-transparent text-2xs text-fg outline-none placeholder:text-fg-faint"
              />
            </div>
          </div>
          <div className="mb-2 flex items-center justify-between gap-2 px-4 text-[11px] text-fg-faint">
            <SelectMenu
              label={t('rules.source.label')}
              value={source}
              onChange={setSource}
              options={sourceOpts}
              className="min-w-0"
            />
            <span>{filtered.length}</span>
          </div>
          {allTags.length > 0 && (
            <div className="mb-2 px-4 text-[11px] text-fg-faint">
              <SelectMenu
                label={t('rules.tags.filter')}
                value={tag}
                onChange={setTagFilter}
                options={tagOpts}
                className="min-w-0"
              />
            </div>
          )}
          <div className="min-h-0 flex-1 space-y-1 overflow-auto px-2">
            {!filtered.length && (
              <div className="px-3 py-6 text-center text-2xs text-fg-faint">
                {t('rules.noMatch')}
              </div>
            )}
            {filtered.map(rule => {
              const Icon = rule.actions[0]
                ? ACTION_ICON[rule.actions[0].type]
                : Shuffle
              const active = rule.id === selectedId
              const client = agentSource(rule)
              const imported = ruleSource(rule) === 'import'
              return (
                <button
                  key={rule.id}
                  type="button"
                  aria-current={active ? 'true' : undefined}
                  onClick={() => {
                    setSelectedId(rule.id)
                    setCtxMenu(null)
                  }}
                  onContextMenu={event => handleRuleContextMenu(rule.id, event)}
                  title={`${summarize(rule, t)} · ${t('rules.priority')} ${rule.priority}`}
                  className={cx(
                    'flex w-full items-start gap-2 rounded-lg p-2.5 text-left outline-none transition-colors focus-visible:shadow-focus',
                    active ? 'wb-row-current bg-row-selected' : 'hover:bg-hover',
                    !rule.enabled && 'opacity-60'
                  )}
                >
                  <span
                    className={cx(
                      'flex h-7 w-7 shrink-0 items-center justify-center rounded-control',
                      active
                        ? 'bg-surface text-row-indicator'
                        : 'bg-elevated/60 text-fg-faint'
                    )}
                  >
                    <Icon className="h-3.5 w-3.5" />
                  </span>
                  <span className="min-w-0 flex-1">
                    <span className="flex items-center gap-2">
                      <span className="truncate text-2xs font-medium">
                        {rule.name || t('rules.untitled')}
                      </span>
                      {client !== null && (
                        <span
                          title={t('rules.source.by', { client })}
                          className="shrink-0 rounded bg-elevated px-1 text-[10px] leading-4 text-fg-muted"
                        >
                          {t('rules.source.badge')}
                        </span>
                      )}
                      {imported && (
                        <span className="shrink-0 rounded bg-elevated px-1 text-[10px] leading-4 text-fg-muted">
                          {t('rules.source.importBadge')}
                        </span>
                      )}
                      <span
                        className={cx(
                          'ml-auto h-1.5 w-1.5 shrink-0 rounded-full',
                          rule.enabled ? 'bg-ok' : 'bg-fg-faint'
                        )}
                      />
                    </span>
                    <span className="mt-1 block truncate text-[11px] text-fg-faint">
                      {summarize(rule, t)}
                    </span>
                  </span>
                </button>
              )
            })}
          </div>
          <div className="flex items-center gap-1.5 px-4 py-4 text-[11px] text-fg-faint">
            <ListFilter className="h-3 w-3" />
            {t('rules.priorityOrder')}
          </div>
        </aside>
      }
    >
      {!selected ? (
        <EmptyState
          icon={<Shuffle className="h-8 w-8" />}
          title={
            lookupError
              ? t(`rules.open.${lookupError}`)
              : t('rules.empty.title')
          }
          hint={lookupError ? undefined : t('rules.empty.hint')}
        />
      ) : (
        <>
          <header className="flex h-12 shrink-0 items-center gap-2 border-b border-line px-6 max-[800px]:px-4">
            <SlidersHorizontal className="h-3.5 w-3.5 text-fg-faint" />
            <span className="text-2xs text-fg-muted">{t('rules.edit')}</span>
            <RuleOrigin rule={selected} />
            <span
              role="status"
              className={cx(
                'ml-auto flex items-center gap-1 text-[11px]',
                selectedSaveState === 'error' || selectedSaveState === 'draft'
                  ? 'text-warn'
                  : 'text-fg-faint'
              )}
            >
              {selectedSaveState === 'saved' && (
                <Check className="h-3 w-3 text-ok" />
              )}
              {(selectedSaveState === 'pending' ||
                selectedSaveState === 'saving') && (
                <LoadingSpinner className="h-3 w-3" />
              )}
              {t(`rules.save.${selectedSaveState}`)}
            </span>
            {selectedSaveState === 'error' && (
              <Button
                variant="ghost"
                size="sm"
                onClick={() => saveRule(selected)}
              >
                {t('rules.save.retry')}
              </Button>
            )}
            <Button
              variant="ghost"
              size="sm"
              icon={<Copy className="h-3 w-3" />}
              onClick={() => duplicateRule(selected)}
            >
              {t('rules.context.duplicate')}
            </Button>
            <IconButton
              id={moreId}
              size="sm"
              title={t('rules.more')}
              aria-label={t('rules.more')}
              aria-haspopup="menu"
              aria-expanded={ctxMenu?.trigger.id === moreId}
              aria-controls={
                ctxMenu?.trigger.id === moreId ? `${moreId}-menu` : undefined
              }
              onClick={event => {
                if (ctxMenu?.trigger === event.currentTarget) {
                  setCtxMenu(null)
                  return
                }
                const rect = event.currentTarget.getBoundingClientRect()
                setCtxMenu({
                  x: rect.right - 200,
                  y: rect.bottom + 4,
                  ruleId: selected.id,
                  trigger: event.currentTarget,
                })
              }}
            >
              <MoreHorizontal className="h-4 w-4" />
            </IconButton>
          </header>
          <div className="min-h-0 flex-1 overflow-auto px-6 py-6 max-[800px]:px-4">
            <div className="mx-auto max-w-[900px]">
              <div className="flex flex-wrap items-center gap-x-5 gap-y-2.5">
                <label className="flex min-w-0 max-w-[370px] flex-[1_1_240px] items-center gap-2.5">
                  <span className="shrink-0 text-2xs text-fg-muted">
                    {t('rules.basic.name')}
                  </span>
                  <TextInput
                    ref={nameRef}
                    value={selected.name}
                    onChange={event =>
                      patchRule(selected, { name: event.target.value })
                    }
                    className="rules-input w-full"
                  />
                </label>
                <label
                  className="flex items-center gap-2.5"
                  title={t('rules.basic.priorityHint')}
                >
                  <span className="text-2xs text-fg-muted">
                    {t('rules.basic.priority')}
                  </span>
                  <TextInput
                    type="number"
                    value={selected.priority}
                    onChange={event =>
                      patchRule(selected, {
                        priority: Number(event.target.value) || 0,
                      })
                    }
                    className="rules-input w-16 font-mono"
                  />
                </label>
                <label className="ml-auto flex items-center gap-2 text-[11px] text-fg-muted">
                  <span>
                    {t(selected.enabled ? 'rules.enabled' : 'rules.disabled')}
                  </span>
                  <Toggle
                    checked={selected.enabled}
                    onChange={enabled => toggleRuleEnabled(selected, enabled)}
                  />
                </label>
              </div>
              <label className="mt-2.5 flex items-center gap-2.5">
                <span className="w-11 shrink-0 text-2xs text-fg-faint">
                  {t('rules.basic.note')}
                </span>
                <TextInput
                  value={selected.note}
                  onChange={event =>
                    patchRule(selected, { note: event.target.value })
                  }
                  placeholder={t('rules.basic.notePlaceholder')}
                  className="rules-input w-full"
                />
              </label>
              <div className="mt-2.5 flex items-center gap-2.5">
                <span className="w-11 shrink-0 text-2xs text-fg-faint">
                  {t('rules.tags.label')}
                </span>
                <TagField
                  tags={selected.tags ?? []}
                  onChange={tags => patchRule(selected, { tags })}
                />
              </div>
              <section aria-label={t('rules.cond.title')} className="mt-7">
                <header className="mb-4 flex flex-wrap items-center gap-2">
                  <Filter className="h-3.5 w-3.5 text-fg-muted" />
                  <h2 className="text-[12px] font-medium">
                    {t('rules.cond.title')}
                  </h2>
                  <span className="rounded border border-line px-1 font-mono text-[11px] text-fg-faint">
                    {selected.conditions.length}
                  </span>
                  <div
                    role="group"
                    aria-label={t('rules.cond.logic')}
                    className="ml-auto flex gap-0.5 rounded-control border border-line bg-inset p-0.5"
                  >
                    {(['and', 'or'] as const).map(logic => (
                      <button
                        key={logic}
                        type="button"
                        aria-pressed={selected.logic === logic}
                        title={t(`rules.logic.${logic}`)}
                        onClick={() => patchRule(selected, { logic })}
                        className={cx(
                          'flex h-6 items-center gap-1 rounded px-2 text-[11px] outline-none focus-visible:shadow-focus',
                          selected.logic === logic
                            ? 'bg-elevated text-fg'
                            : 'text-fg-faint hover:text-fg'
                        )}
                      >
                        {selected.logic === logic && (
                          <Check className="h-3 w-3 text-accent" />
                        )}
                        {t(`rules.logic.${logic}Short`)}
                      </button>
                    ))}
                  </div>
                </header>
                {!!selected.conditions.length && (
                  <div
                    className="rules-condition-grid mb-2 text-[11px] text-fg-faint"
                    aria-hidden="true"
                  >
                    <span />
                    <span>{t('rules.cond.field')}</span>
                    <span>{t('rules.cond.operator')}</span>
                    <span>{t('rules.cond.matchValue')}</span>
                    <span />
                  </div>
                )}
                <div className="space-y-2">
                  {selected.conditions.map((condition, index) => (
                    <div key={condition.id} className="rules-condition-grid">
                      <span className="font-mono text-[11px] text-fg-faint">
                        {index + 1}
                      </span>
                      <SelectMenu
                        label={t('rules.cond.field')}
                        value={condition.type}
                        onChange={type =>
                          updateCondition(selected, condition.id, { type })
                        }
                        options={conditionTypeOpts}
                        className="w-full min-w-0"
                      />
                      <SelectMenu
                        label={t('rules.cond.operator')}
                        value={condition.op}
                        onChange={op =>
                          updateCondition(selected, condition.id, { op })
                        }
                        options={conditionOpOpts}
                        className="w-full min-w-0"
                      />
                      <TextInput
                        aria-label={t('rules.cond.matchValue')}
                        aria-describedby={
                          condition.op === 'regex'
                            ? `${moreId}-${condition.id}-regex-hint`
                            : undefined
                        }
                        value={condition.value}
                        onChange={event =>
                          updateCondition(selected, condition.id, {
                            value: event.target.value,
                          })
                        }
                        placeholder={t(
                          condition.op === 'regex'
                            ? 'rules.param.regexPlaceholder'
                            : 'rules.cond.matchValue'
                        )}
                        className="rules-input w-full font-mono"
                      />
                      <IconButton
                        size="sm"
                        tone="danger"
                        title={t('rules.cond.delete')}
                        aria-label={t('rules.cond.delete')}
                        onClick={() =>
                          patchRule(selected, {
                            conditions: selected.conditions.filter(
                              item => item.id !== condition.id
                            ),
                          })
                        }
                      >
                        <X className="h-3 w-3" />
                      </IconButton>
                      {condition.type === 'reqHeader' && (
                        <label className="col-start-2 col-end-5 flex items-center gap-2 text-2xs text-fg-muted">
                          <span className="shrink-0">
                            {t('rules.param.headerName')}
                          </span>
                          <TextInput
                            value={condition.name ?? ''}
                            onChange={event =>
                              updateCondition(selected, condition.id, {
                                name: event.target.value,
                              })
                            }
                            placeholder={t('rules.param.headerName')}
                            className="rules-input w-full font-mono"
                          />
                        </label>
                      )}
                      {condition.op === 'regex' && (
                        <>
                          <p
                            id={`${moreId}-${condition.id}-regex-hint`}
                            className="col-start-2 col-end-5 text-2xs leading-relaxed text-fg-faint"
                          >
                            {t('rules.param.regexHint')}
                          </p>
                          <RegexPreview
                            engine="rule"
                            pattern={condition.value}
                            caseSensitive={condition.raw?.caseSensitive}
                            negate={condition.raw?.negate}
                            panelClassName="col-start-2 col-end-6"
                          />
                        </>
                      )}
                    </div>
                  ))}
                  {!selected.conditions.length && (
                    <p className="py-3 text-2xs text-fg-faint">
                      {t('rules.cond.empty')}
                    </p>
                  )}
                </div>
                <Button
                  variant="ghost"
                  size="sm"
                  icon={<Plus className="h-3 w-3" />}
                  onClick={() =>
                    patchRule(selected, {
                      conditions: [
                        ...selected.conditions,
                        {
                          id: nextId('c'),
                          type: 'url',
                          op: 'contains',
                          value: '',
                        },
                      ],
                    })
                  }
                  className="mt-2 ml-5"
                >
                  {t('rules.cond.add')}
                </Button>
              </section>
              <RuleActions
                key={selected.id}
                actions={selected.actions}
                onChange={actions => patchRule(selected, { actions })}
              />
            </div>
          </div>
        </>
      )}
      {ctxMenu && ctxItems.length > 0 && (
        <ContextMenu
          x={ctxMenu.x}
          y={ctxMenu.y}
          items={ctxItems}
          trigger={ctxMenu.trigger}
          onClose={() => setCtxMenu(null)}
        />
      )}
      {listMenu && (
        <ContextMenu
          x={listMenu.x}
          y={listMenu.y}
          items={listItems}
          trigger={listMenu.trigger}
          onClose={() => setListMenu(null)}
        />
      )}
      {importOpen && (
        <RuleImportDialog
          summarize={rule => summarize(toLocalRule(rule), t)}
          onImported={onImported}
          onClose={() => setImportOpen(false)}
        />
      )}
      {exportTarget && (
        <RuleExportDialog
          ids={exportTarget.ids}
          defaultName={exportTarget.name}
          onClose={() => setExportTarget(null)}
        />
      )}
      {deleteGroup && (
        <ConfirmDialog
          title={t('rules.tags.deleteTitle', { tag })}
          message={t('rules.tags.deleteMessage', { count: deleteGroup.length })}
          confirmLabel={t('rules.tags.deleteConfirm')}
          cancelLabel={t('rules.share.cancel')}
          onConfirm={() => {
            deleteGroup.forEach(r => deleteRule(r.id))
            setDeleteGroup(null)
          }}
          onClose={() => setDeleteGroup(null)}
        />
      )}
    </SplitView>
  )
}

/** 编辑区标题栏里规则的来源与到期时刻，界面创建的长期规则不显示。 */
function RuleOrigin({ rule }: { rule: Rule }) {
  const { t } = useTranslation()
  const client = agentSource(rule)
  const bundle = importSource(rule)
  const expires = rule.expiresAt ? new Date(rule.expiresAt) : null
  const parts = [
    client !== null && t('rules.source.by', { client }),
    bundle !== null &&
      (bundle
        ? t('rules.source.importedFrom', { name: bundle })
        : t('rules.source.imported')),
    expires &&
      !Number.isNaN(expires.getTime()) &&
      t('rules.expires', { time: expires.toLocaleString() }),
  ].filter(Boolean)
  if (!parts.length) return null
  return (
    <span className="min-w-0 truncate text-[11px] text-fg-faint">
      {parts.join(' · ')}
    </span>
  )
}
