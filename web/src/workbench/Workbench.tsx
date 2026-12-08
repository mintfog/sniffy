import {
  type MouseEvent as ReactMouseEvent,
  type PointerEvent as ReactPointerEvent,
  useCallback,
  useDeferredValue,
  useEffect,
  useMemo,
  useRef,
  useState,
} from 'react'
import {
  Ban,
  Binary,
  Braces,
  CircleDot,
  Code2,
  Copy,
  Download,
  Eye,
  EyeOff,
  FileDown,
  FileKey2,
  FilePlus2,
  Fingerprint,
  Highlighter,
  Info,
  ListChecks,
  Pause,
  PenSquare,
  Play,
  Plug,
  Puzzle,
  QrCode,
  RefreshCw,
  Send,
  ShieldCheck,
  Shuffle,
  Smartphone,
  Trash2,
  Upload,
  Wand2,
} from 'lucide-react'
import { Events } from '@wailsio/runtime'
import { useTranslation } from 'react-i18next'
import { useAppStore, useGlobalBreak, usePausedCount, useSystemStatus } from '@/store'
import { Bridge, type LANAddr } from '@/lib/bridge'
import './theme/tokens.css'
import { useTheme } from './theme/useTheme'
import { MAX_THROTTLE_KIBPS, MIN_THROTTLE_KIBPS, toSanitizeOptions, usePrefs, type ExportSanitizePrefs } from './prefs'
import { useTraffic } from './data/useTraffic'
import { backfillImported, useBackendSync } from './data/useBackendSync'
import { discardPendingSessions } from './data/sessionBatch'
import { useBreakpointSync } from './data/useBreakpointSync'
import { fetchSessionBodies, type SessionBodies } from './data/sessionBodies'
import { useBodySearch } from './data/useBodySearch'
import { isTunClosing, isTunOn, toggleTun, useTun, useTunPhase, useTunSync } from './lib/tun'
import type { MarkColor, TrafficRow } from './lib/types'
import { localizeInstallError } from './lib/backendError'
import { buildCurl, copyText, headersToText, type CurlShell } from './lib/clipboard'
import { BIZ_FAILED_CHIP, FILTER_CHIPS, isFilterEmpty, matchFilter, toggleFilterChip, type FilterSelection } from './lib/trafficFilter'
import { hasBizRules } from './lib/bizStatus'
import { BIZ_FIELDS, compileSearch, isConditionEffective, newCondition, type SearchCondition, type SearchLogic } from './lib/searchFilter'
import { docsUrl, openExternal } from './lib/links'
import {
  openAboutWindow,
  openComposeWindow,
  openPluginsWindow,
  openRulesWindow,
  openSettingsWindow,
  openToolboxWindow,
} from './lib/windows'
import { TitleBar } from './shell/TitleBar'
import { useNativeMenu } from './shell/nativeMenu'
import { IconRail, type WorkbenchView } from './shell/IconRail'
import { ProxyBar } from './shell/ProxyBar'
import { Toolbar, type FilterChip } from './shell/Toolbar'
import { SearchConditions, type SearchFocusHandle } from './shell/SearchConditions'
import { SavedFilters } from './shell/SavedFilters'
import type { FilterState } from './lib/savedFilters'
import { StatusBar } from './shell/StatusBar'
import { TrafficTable, type TrafficListProps } from './views/TrafficTable'
import { applySort, type SortState } from './lib/sortRows'
import { ImageGallery } from './views/ImageGallery'
import { FindScope } from './views/FindScope'
import { DetailPanel } from './views/DetailPanel'
import { WsDetailPanel } from './views/WsDetailPanel'
import { StreamDetailPanel } from './views/StreamDetailPanel'
import { SettingsView } from './views/SettingsView'
import { BreakpointsView } from './views/BreakpointsView'
import { McpView } from './views/McpView'
import { BreakpointEditorHost } from './views/breakpoints/BreakpointEditorHost'
import { useBreakpointActions } from './views/breakpoints/actions'
import { useFlowRuleMenu } from './views/flowRuleMenu'
import { useCaptureAppMenu } from './views/captureAppMenu'
import { CertGuideDialog } from './views/certs/CertGuideDialog'
import { TunDialogs } from './views/tun/TunDialogs'
import { hostCertPlatform, type CertPlatform } from './views/certs/platform'
import { ContextMenu, type MenuNode, type TopMenu } from './ui/Menu'
import { ConfirmDialog } from './ui/ConfirmDialog'
import { ResizeHandle } from './ui/ResizeHandle'
import { InfoDialog } from './ui/InfoDialog'
import { ProgressToast } from './ui/ProgressToast'
import { formatSize } from './lib/format'
import { PasswordDialog } from './ui/PasswordDialog'
import { ThrottleDialog } from './ui/ThrottleDialog'
import { ExportDialog } from './ui/ExportDialog'

/** 代理监听地址未知内网 IP 时的回退主机 */
const FALLBACK_HOST = '127.0.0.1'

/** 内容一致时复用旧引用，保持依赖 lanIPs 的界面状态稳定。 */
function sameLanIPs(a: LANAddr[], b: LANAddr[]) {
  return (
    a.length === b.length &&
    a.every((x, i) => {
      const y = b[i]
      return x.ip === y.ip && x.interface === y.interface && x.label === y.label && x.private === y.private && x.preferred === y.preferred
    })
  )
}

// 没有标记色条件时传入固定的空表，标记变化就不会触发整表重新过滤。
const NO_MARKS: Partial<Record<string, MarkColor>> = {}

const DETAIL_MIN = 380

/** 详情面板宽度上限：随窗口收缩，给左侧流量表留出最小空间。 */
function maxDetailWidth(): number {
  return Math.max(DETAIL_MIN, window.innerWidth - 420)
}
function clampDetail(w: number): number {
  return Math.min(maxDetailWidth(), Math.max(DETAIL_MIN, w))
}

/** 高亮标记的菜单选项（颜色 + 快捷键，参考竞品）；labelKey 在组件内经 t() 解析以随语言更新。 */
const MARK_OPTIONS: { color: MarkColor; labelKey: string; swatch: string; shortcut: string }[] = [
  { color: 'red', labelKey: 'workbench.mark.red', swatch: 'bg-mark-red', shortcut: 'Alt+1' },
  { color: 'yellow', labelKey: 'workbench.mark.yellow', swatch: 'bg-mark-yellow', shortcut: 'Alt+2' },
  { color: 'green', labelKey: 'workbench.mark.green', swatch: 'bg-mark-green', shortcut: 'Alt+3' },
  { color: 'blue', labelKey: 'workbench.mark.blue', swatch: 'bg-mark-blue', shortcut: 'Alt+4' },
  { color: 'cyan', labelKey: 'workbench.mark.cyan', swatch: 'bg-mark-cyan', shortcut: 'Alt+5' },
]

// 使用 e.code 的物理键值匹配，兼容 macOS Option+数字产生的特殊 e.key。
const MARK_BY_CODE: Record<string, MarkColor> = {
  Digit1: 'red',
  Digit2: 'yellow',
  Digit3: 'green',
  Digit4: 'blue',
  Digit5: 'cyan',
}

/** 键盘重发超过该条数时先显示确认对话框。 */
const RESEND_CONFIRM_THRESHOLD = 10

/** 覆盖确认框与断点编辑器的模态弹窗，用于暂停主界面快捷键。 */
const MODAL_SELECTOR = '[role="alertdialog"][aria-modal="true"],[role="dialog"][aria-modal="true"]'

/** Alt+字母 的导航目标。用 e.code（物理键）：macOS 上 Option+字母的 e.key 是特殊字符。 */
const ALT_NAV: Record<string, WorkbenchView> = {
  KeyK: 'rules',
  KeyB: 'breakpoints',
  KeyP: 'plugins',
}

/** 返回焦点是否位于输入控件。 */
function isTypingTarget(): boolean {
  const el = document.activeElement as HTMLElement | null
  return !!el && (el.tagName === 'INPUT' || el.tagName === 'TEXTAREA' || el.isContentEditable)
}

// 插件与重写规则使用独立窗口，主窗导航列表仅包含可切换的视图。
const NAV_VIEWS: WorkbenchView[] = ['traffic', 'breakpoints', 'mcp', 'settings']

async function copyCurl(row: TrafficRow, shell: CurlShell = 'bash') {
  const body = row.kind === 'http' ? await fetchSessionBodies(row).then((b) => b.req, () => undefined) : undefined
  await copyText(buildCurl(row, shell, body))
}

export default function Workbench() {
  const { t, i18n } = useTranslation()
  useBackendSync() // 连接 Wails v3 后端：回填会话 + 订阅实时事件 + 录制状态
  useBreakpointSync() // 断点命中/解除的常驻订阅：挂在根组件上，切走视图也不会漏掉命中
  useTunSync()
  const tunPhase = useTunPhase()
  const tunPrompt = useTun((s) => s.untrustedPrompt)
  const { isDark, toggle: toggleTheme } = useTheme()
  const { rows, removeRows } = useTraffic()
  const pausedCount = usePausedCount()
  const globalBreak = useGlobalBreak()
  const breakpoints = useBreakpointActions()
  const { isConnected } = useSystemStatus()
  const storeRecording = useAppStore((s) => s.isRecording)
  const setStoreRecording = useAppStore((s) => s.setRecording)
  const clearAllData = useAppStore((s) => s.clearAllData)

  // —— 持久化偏好 ——
  const follow = usePrefs((s) => s.follow)
  const systemProxy = usePrefs((s) => s.systemProxy)
  const autoSystemProxy = usePrefs((s) => s.autoSystemProxy)
  const throttle = usePrefs((s) => s.throttle)
  const throttleKiBps = usePrefs((s) => s.throttleKiBps)
  const searchVisible = usePrefs((s) => s.searchVisible)
  const prefDetailWidth = usePrefs((s) => s.detailWidth)
  const imageGrid = usePrefs((s) => s.imageGrid)
  const exportSanitize = usePrefs((s) => s.exportSanitize)
  const port = usePrefs((s) => s.port)
  const setPref = usePrefs((s) => s.set)

  // 代理监听地址从后端获取本机内网 IP；多网卡时展示全部候选供 ProxyBar 选择。
  // 浏览器预览或无可用地址时使用回环地址，端口跟随偏好实时更新。
  const selectedLanIP = usePrefs((s) => s.lanIP)
  const [lanIPs, setLanIPs] = useState<LANAddr[]>([])
  // 浏览器预览环境使用纯文本地址展示，Wails 环境使用地址选择菜单。
  const [lanBridgeOk, setLanBridgeOk] = useState(true)
  const lanRefreshAt = useRef(0)
  // 首次成功后保持地址选择入口，刷新错误期间继续显示既有地址。
  const lanEverOk = useRef(false)
  // 挂载、窗口聚焦、菜单打开与手动刷新共用入口，自动触发在 1 秒内合并。
  // force 用于用户显式刷新，直接执行请求。
  const refreshLanIPs = useCallback((force = false) => {
    const now = Date.now()
    if (!force && now - lanRefreshAt.current < 1000) return Promise.resolve()
    lanRefreshAt.current = now
    return Bridge.getLanIPs()
      .then((list) => {
        lanEverOk.current = true
        setLanBridgeOk(true)
        setLanIPs((prev) => {
          const next = Array.isArray(list) ? list : []
          return sameLanIPs(prev, next) ? prev : next
        })
      })
      .catch(() => {
        if (!lanEverOk.current) setLanBridgeOk(false)
      })
  }, [])
  useEffect(() => { void refreshLanIPs() }, [refreshLanIPs])
  // 窗口重新聚焦时刷新地址，适配 Wails WebView2 的可见性模型。
  useEffect(() => {
    const onFocus = () => void refreshLanIPs()
    window.addEventListener('focus', onFocus)
    return () => window.removeEventListener('focus', onFocus)
  }, [refreshLanIPs])

  // 生效地址依次取用户选择、后端推荐项和回环地址。
  const effectiveLanIP =
    (selectedLanIP && lanIPs.some((c) => c.ip === selectedLanIP) && selectedLanIP) ||
    lanIPs[0]?.ip ||
    FALLBACK_HOST
  const proxyAddr = `${effectiveLanIP}:${port}`

  const [view, setView] = useState<WorkbenchView>(() => {
    const v = new URLSearchParams(window.location.search).get('view')
    return (NAV_VIEWS.includes((v ?? '') as WorkbenchView) ? v : 'traffic') as WorkbenchView
  })
  const [certPlatform, setCertPlatform] = useState<CertPlatform>(hostCertPlatform)
  const [certGuideOpen, setCertGuideOpen] = useState(false)
  const [filterSel, setFilterSel] = useState<FilterSelection>({})
  const [conditions, setConditions] = useState<SearchCondition[]>(() => [newCondition()])
  const bizEnabled = usePrefs((s) => hasBizRules(s.bizStatusRules))
  // 规则清空后业务芯片与搜索字段随之消失，留着的选中项会变成界面上关不掉的筛选。
  useEffect(() => {
    if (bizEnabled) return
    setFilterSel((sel) => (sel.biz ? { ...sel, biz: undefined } : sel))
    setConditions((cs) =>
      cs.some((c) => BIZ_FIELDS.has(c.field))
        ? cs.map((c) => (BIZ_FIELDS.has(c.field) ? { ...c, field: 'all', op: 'contains', value: '' } : c))
        : cs,
    )
  }, [bizEnabled])
  const [logic, setLogic] = useState<SearchLogic>('and')
  /* 选择模型：focusedId = 详情面板展示的焦点行；selectedIds = 多选集合（含焦点行） */
  const [focusedId, setFocusedId] = useState<string>()
  const [selectedIds, setSelectedIds] = useState<ReadonlySet<string>>(() => new Set())
  /** Shift 范围选择的锚点行 */
  const anchorRef = useRef<string>()
  /** 已查看（已阅）的行，列表中置灰 */
  const [readIds, setReadIds] = useState<ReadonlySet<string>>(() => new Set())
  /** 行高亮标记（右键 → 高亮） */
  const [marks, setMarks] = useState<Partial<Record<string, MarkColor>>>({})
  /** 右键菜单：屏幕坐标 + 触发行 */
  const [ctxMenu, setCtxMenu] = useState<{ x: number; y: number; rowId: string } | null>(null)
  const { menuFor: flowRuleItems, notice: flowRuleNotice, clearNotice: clearFlowRuleNotice } = useFlowRuleMenu(ctxMenu !== null)
  const { menuFor: captureAppItems, notice: captureAppNotice, clearNotice: clearCaptureAppNotice } = useCaptureAppMenu()
  /** 详情面板宽度：默认窗口一半；持久化于偏好（0 表示尚未自定义）。 */
  const [detailWidth, setDetailWidth] = useState(() =>
    clampDetail(prefDetailWidth > 0 ? prefDetailWidth : Math.round(window.innerWidth * 0.5)),
  )

  const searchRef = useRef<SearchFocusHandle>(null)
  const imageFilter = filterSel.content === 'image'
  const gridMode = imageFilter && imageGrid
  const galleryColsRef = useRef(1)
  const capturing = storeRecording

  // 打开设置：优先独立系统窗口；非 Wails（浏览器预览）回退到主窗内嵌视图。
  const openSettings = useCallback(() => {
    openSettingsWindow().catch(() => setView('settings'))
  }, [])

  // 插件与重写规则通过独立系统窗口打开。
  const openPlugins = useCallback(() => {
    openPluginsWindow().catch(() => {})
  }, [])

  const openRules = useCallback(() => {
    openRulesWindow().catch(() => {})
  }, [])

  const openAbout = useCallback(() => {
    void openAboutWindow().catch(() => {})
  }, [])

  const openCertGuide = useCallback((platform?: CertPlatform) => {
    if (platform) setCertPlatform(platform)
    setCertGuideOpen(true)
  }, [])

  // 统一导航：设置 / 插件 / 重写规则走独立窗口，证书打开安装引导弹窗，其余切换主窗视图。
  const handleNav = useCallback(
    (v: WorkbenchView) => {
      if (v === 'settings') openSettings()
      else if (v === 'plugins') openPlugins()
      else if (v === 'rules') openRules()
      else if (v === 'certs') openCertGuide()
      else setView(v)
    },
    [openSettings, openPlugins, openRules, openCertGuide],
  )

  const openServerCerts = useCallback(() => {
    openSettingsWindow('decrypt').catch(() => setView('settings'))
  }, [])

  /* ── 过滤 ── */

  // 改条件后要整表重算，延后过滤让输入框先响应。
  const deferredConditions = useDeferredValue(conditions)
  const deferredLogic = useDeferredValue(logic)
  const search = useMemo(() => compileSearch(deferredConditions, deferredLogic), [deferredConditions, deferredLogic])
  const searchActive = search.filter !== null
  const searchMarks = search.usesMarks ? marks : NO_MARKS
  const bodyHits = useBodySearch(search.bodyQueries, rows)

  const filtered = useMemo(() => {
    const base = rows.filter((r) => matchFilter(r, filterSel))
    return search.filter ? search.filter(base, searchMarks, bodyHits) : base
  }, [rows, filterSel, search, searchMarks, bodyHits])

  // 列排序状态（提升到 Workbench，让键盘导航/选择与表格视觉顺序对齐）
  const [sort, setSort] = useState<SortState>(null)
  const displayRows = useMemo(() => applySort(filtered, sort), [filtered, sort])

  const focusedRow = useMemo(() => rows.find((r) => r.id === focusedId), [rows, focusedId])
  // 流式 Flow（SSE / gRPC / 分块流）以普通 HTTP 行展示；关联流会话时详情面板显示消息时间线。
  const focusedHasStream = useAppStore((s) => !!focusedId && s.streamSessions.some((x) => x.id === focusedId))
  const selectedRows = useMemo(() => rows.filter((r) => selectedIds.has(r.id)), [rows, selectedIds])

  // 菜单与快捷键通过 ref 读取最新数据，相关回调保持稳定引用。
  const rowsRef = useRef(rows)
  rowsRef.current = rows
  const filteredRef = useRef(displayRows)
  filteredRef.current = displayRows
  const selectedIdsRef = useRef(selectedIds)
  selectedIdsRef.current = selectedIds
  const focusedIdRef = useRef(focusedId)
  focusedIdRef.current = focusedId
  const removeRowsRef = useRef(removeRows)
  removeRowsRef.current = removeRows

  /* ── 选择 ── */
  const selectSingle = useCallback((id: string) => {
    setSelectedIds(new Set([id]))
    setFocusedId(id)
    anchorRef.current = id
  }, [])

  const clearSelection = useCallback(() => {
    setSelectedIds(new Set())
    setFocusedId(undefined)
    anchorRef.current = undefined
  }, [])

  // 拖拽框选更新多选集合与范围锚点，焦点行保持不变。
  const handleMarqueeSelect = useCallback((ids: ReadonlySet<string>, anchorId?: string) => {
    setSelectedIds(ids)
    if (anchorId) anchorRef.current = anchorId
  }, [])

  // 框选结束时，焦点行不在选中集合则关闭详情面板。
  const handleMarqueeEnd = useCallback(() => {
    setFocusedId((f) => (f && selectedIdsRef.current.has(f) ? f : undefined))
  }, [])

  const selectAll = useCallback(() => {
    setSelectedIds(new Set(filteredRef.current.map((r) => r.id)))
  }, [])

  const invertSelection = useCallback(() => {
    const f = filteredRef.current
    const sel = selectedIdsRef.current
    const next = new Set(f.filter((r) => !sel.has(r.id)).map((r) => r.id))
    setSelectedIds(next)
    // 反选后同步更新焦点行与范围锚点，保持选择状态一致。
    setFocusedId((cur) => (cur && next.has(cur) ? cur : undefined))
    if (anchorRef.current && !next.has(anchorRef.current)) anchorRef.current = undefined
  }, [])

  // 过滤或搜索变化后，选择集收敛到当前可见行。
  useEffect(() => {
    if (selectedIds.size === 0 && !focusedId && !anchorRef.current) return
    const visible = new Set(displayRows.map((r) => r.id))
    setSelectedIds((prev) => {
      let changed = false
      const next = new Set<string>()
      for (const id of prev) {
        if (visible.has(id)) next.add(id)
        else changed = true
      }
      return changed ? next : prev
    })
    setFocusedId((f) => (f && !visible.has(f) ? undefined : f))
    if (anchorRef.current && !visible.has(anchorRef.current)) anchorRef.current = undefined
  }, [displayRows, selectedIds, focusedId])

  // 已阅与标记按存活行回收；筛选变化保留这些状态。
  useEffect(() => {
    if (readIds.size === 0 && Object.keys(marks).length === 0) return
    const alive = new Set(rows.map((r) => r.id))
    setReadIds((prev) => {
      let changed = false
      const next = new Set<string>()
      for (const id of prev) {
        if (alive.has(id)) next.add(id)
        else changed = true
      }
      return changed ? next : prev
    })
    setMarks((prev) => {
      const keys = Object.keys(prev)
      if (keys.every((k) => alive.has(k))) return prev
      const next: Partial<Record<string, MarkColor>> = {}
      for (const k of keys) if (alive.has(k)) next[k] = prev[k]
      return next
    })
  }, [rows, readIds, marks])

  const handleRowClick = useCallback(
    (row: TrafficRow, e: ReactMouseEvent) => {
      if (e.shiftKey && anchorRef.current) {
        const ai = displayRows.findIndex((r) => r.id === anchorRef.current)
        const bi = displayRows.findIndex((r) => r.id === row.id)
        if (ai >= 0 && bi >= 0) {
          const [lo, hi] = ai < bi ? [ai, bi] : [bi, ai]
          setSelectedIds(new Set(displayRows.slice(lo, hi + 1).map((r) => r.id)))
          setFocusedId(row.id)
          return
        }
        selectSingle(row.id)
      } else if (e.ctrlKey || e.metaKey) {
        const willDeselect = selectedIds.has(row.id)
        setSelectedIds((prev) => {
          const next = new Set(prev)
          if (next.has(row.id)) next.delete(row.id)
          else next.add(row.id)
          return next
        })
        if (willDeselect) {
          // 取消焦点行的选择时同步关闭详情面板。
          setFocusedId((f) => (f === row.id ? undefined : f))
        } else {
          setFocusedId(row.id)
          anchorRef.current = row.id
        }
      } else {
        selectSingle(row.id)
      }
    },
    [displayRows, selectedIds, selectSingle],
  )

  // 焦点行（详情面板已展示）自动标记为已阅
  useEffect(() => {
    if (!focusedId) return
    setReadIds((prev) => {
      if (prev.has(focusedId)) return prev
      const next = new Set(prev)
      next.add(focusedId)
      return next
    })
  }, [focusedId])

  /* ── 标记 / 已阅 ── */
/** 返回批量操作目标：多选集合优先，其次为焦点行。 */
  const targetIds = useCallback((): string[] => {
    const sel = selectedIdsRef.current
    if (sel.size > 0) return [...sel]
    return focusedIdRef.current ? [focusedIdRef.current] : []
  }, [])

  const setMarkFor = useCallback(
    (color?: MarkColor) => {
      const ids = targetIds()
      if (!ids.length) return
      setMarks((prev) => {
        const next = { ...prev }
        for (const id of ids) {
          if (color) next[id] = color
          else delete next[id]
        }
        return next
      })
    },
    [targetIds],
  )

  const setReadFor = useCallback(
    (read: boolean) => {
      const ids = targetIds()
      if (!ids.length) return
      setReadIds((prev) => {
        const next = new Set(prev)
        for (const id of ids) {
          if (read) next.add(id)
          else next.delete(id)
        }
        return next
      })
    },
    [targetIds],
  )

  /* ── 删除 ── */
  const deleteSelected = useCallback(() => {
    const ids = new Set(targetIds())
    if (!ids.size) return
    removeRowsRef.current(ids)
    setSelectedIds(new Set())
    setFocusedId(undefined)
    anchorRef.current = undefined
    setCtxMenu(null)
    setReadIds((prev) => {
      const next = new Set(prev)
      for (const id of ids) next.delete(id)
      return next
    })
    setMarks((prev) => {
      const next = { ...prev }
      for (const id of ids) delete next[id]
      return next
    })
  }, [targetIds])

  /* ── 重发（快捷键入口；右键菜单已在标签上明示条数，不走确认） ── */
  const [confirmResend, setConfirmResend] = useState<string[] | null>(null)
  const resendSelected = useCallback(() => {
    const ids = targetIds()
    if (ids.length > RESEND_CONFIRM_THRESHOLD) setConfirmResend(ids)
    else for (const id of ids) void Bridge.resendFlow(id).catch(() => {})
  }, [targetIds])

  /* ── 复制 ── */
  const copyFromRows = useCallback(
    (pick: (r: TrafficRow) => string | undefined) => {
      const list = selectedRows.length > 0 ? selectedRows : focusedRow ? [focusedRow] : []
      const text = list.map(pick).filter(Boolean).join('\n')
      if (text) void copyText(text)
    },
    [selectedRows, focusedRow],
  )

  // 正文不在行里，逐条取完再一次写进剪贴板。
  const copyBodiesFromRows = useCallback(
    async (side: keyof SessionBodies) => {
      const list = selectedRows.length > 0 ? selectedRows : focusedRow ? [focusedRow] : []
      const texts: string[] = []
      for (const r of list) {
        if (r.kind !== 'http') continue
        const text = await fetchSessionBodies(r).then((b) => b[side], () => undefined)
        if (text) texts.push(text)
      }
      if (texts.length > 0) await copyText(texts.join('\n'))
    },
    [selectedRows, focusedRow],
  )

  const filterEmpty = isFilterEmpty(filterSel)
  const chips: FilterChip[] = [
    { key: 'all', group: 'all', label: t('workbench.filter.all'), active: filterEmpty },
    ...FILTER_CHIPS.filter((c) => bizEnabled || c.key !== BIZ_FAILED_CHIP).map((c) => ({
      key: c.key,
      group: c.group,
      label: c.labelKey ? t(c.labelKey) : (c.label ?? c.key),
      active: filterSel[c.group] === c.key,
    })),
  ]

  /* ── 动作 ── */
  // 暂停/继续「捕获」：端口始终监听，这里只控制是否把新流量记入表格。
  const toggleCapture = useCallback(() => {
    const next = !storeRecording
    setStoreRecording(next) // 乐观更新；后端无录制状态推送
    void (next ? Bridge.startRecording() : Bridge.stopRecording()).catch(() => {})
  }, [setStoreRecording, storeRecording])

  // 清空时递增，供导入后的异步回填判断快照是否已过期。
  const clearGenRef = useRef(0)
  const clear = useCallback(() => {
    setSelectedIds(new Set())
    setFocusedId(undefined)
    anchorRef.current = undefined
    setReadIds(new Set())
    setMarks({})
    setCtxMenu(null)
    clearGenRef.current++
    discardPendingSessions()
    clearAllData()
    void Bridge.clearSessions().catch(() => {})
  }, [clearAllData])

  /** 仅清空本窗口的本地状态（响应子窗口「清空」事件，后端已由发起方清过） */
  const clearLocal = useCallback(() => {
    setSelectedIds(new Set())
    setFocusedId(undefined)
    anchorRef.current = undefined
    setReadIds(new Set())
    setMarks({})
    setCtxMenu(null)
    clearGenRef.current++
    discardPendingSessions()
    clearAllData()
  }, [clearAllData])

  const setFollow = useCallback((v: boolean) => setPref({ follow: v }), [setPref])
  const setSystemProxy = useCallback((v: boolean) => setPref({ systemProxy: v }), [setPref])
  const setAutoSystemProxy = useCallback((v: boolean) => setPref({ autoSystemProxy: v }), [setPref])
  const [throttleDialogOpen, setThrottleDialogOpen] = useState(false)
  const toggleThrottle = useCallback(() => {
    if (throttle) {
      setPref({ throttle: false })
      return
    }
    setThrottleDialogOpen(true)
  }, [setPref, throttle])
  const enableThrottle = useCallback(
    (rateKiBps: number) => {
      setPref({ throttleKiBps: String(rateKiBps), throttle: true })
      setThrottleDialogOpen(false)
    },
    [setPref],
  )

  const toggleSearch = useCallback(() => setPref({ searchVisible: !searchVisible }), [setPref, searchVisible])

  const focusSearch = useCallback(() => {
    setPref({ searchVisible: true })
    requestAnimationFrame(() => searchRef.current?.focus())
  }, [setPref])

  const clearFilter = useCallback(() => {
    setFilterSel({})
    setConditions([newCondition()])
    setLogic('and')
  }, [])

  /* ── MCP 页的跳转：修改记录里的会话在主窗口里看 ── */
  // 要定位的会话等它出现在列表里再选中：被筛选挡住时先清掉筛选，而搜索条件经 useDeferredValue 延后生效，
  // 立即选中会被「选择集收敛到可见行」当成不可见清掉。
  const [revealId, setRevealId] = useState<string>()
  const [goneSession, setGoneSession] = useState<string>()
  const mcpNav = useMemo(
    () => ({
      onSession: (id: string) => {
        if (!rowsRef.current.some((r) => r.id === id)) {
          setGoneSession(id)
          return
        }
        if (!filteredRef.current.some((r) => r.id === id)) clearFilter()
        setView('traffic')
        setRevealId(id)
      },
    }),
    [clearFilter],
  )
  useEffect(() => {
    if (!revealId || !filtered.some((r) => r.id === revealId)) return
    selectSingle(revealId)
    setRevealId(undefined)
  }, [filtered, revealId, selectSingle])

  const currentFilter = useMemo<FilterState>(
    () => ({ chips: filterSel, conditions, logic }),
    [filterSel, conditions, logic],
  )
  const applySavedFilter = useCallback(
    (next: FilterState) => {
      setFilterSel(next.chips)
      setConditions(next.conditions)
      setLogic(next.logic)
      // 搜索行收起时看不到套用进来的条件
      if (next.conditions.some(isConditionEffective)) setPref({ searchVisible: true })
    },
    [setPref],
  )

  const [archiveBusy, setArchiveBusy] = useState(false)
  const [archiveResult, setArchiveResult] = useState<{
    tone: 'success' | 'error'
    title: string
    message: string
  } | null>(null)
  const archiveBusyRef = useRef(false)
  const [importProgress, setImportProgress] = useState<{ read: number; total: number } | null>(null)
  const importingRef = useRef(false)
  const [exportDialogOpen, setExportDialogOpen] = useState(false)
  const openExport = useCallback(() => {
    if (isConnected && !archiveBusyRef.current) setExportDialogOpen(true)
  }, [isConnected])
  const doExport = useCallback(async (sanitize: ExportSanitizePrefs) => {
    if (archiveBusyRef.current) return
    setExportDialogOpen(false)
    setPref({ exportSanitize: sanitize })
    archiveBusyRef.current = true
    setArchiveBusy(true)
    try {
      const stats = await Bridge.exportSessions(
        filteredRef.current.map((row) => row.id),
        toSanitizeOptions(sanitize),
      )
      if (stats && sanitize.redact) {
        const message = [t('workbench.archive.exportRedacted', { count: stats.redacted })]
        if (stats.unparsed > 0) message.push(t('workbench.archive.exportUnparsed', { count: stats.unparsed }))
        setArchiveResult({ tone: 'success', title: t('workbench.archive.exportSuccess'), message: message.join('\n') })
      }
    } catch (err) {
      setArchiveResult({ tone: 'error', title: t('workbench.archive.exportFailed'), message: String(err) })
    } finally {
      archiveBusyRef.current = false
      setArchiveBusy(false)
    }
  }, [t, setPref])
  const doImportSessions = useCallback(async () => {
    if (archiveBusyRef.current) return
    archiveBusyRef.current = true
    setArchiveBusy(true)
    importingRef.current = true
    try {
      const result = await Bridge.importSessions()
      if (!result) return
      const gen = clearGenRef.current
      // 回填失败时已到达的事件仍在列表里，不影响导入结果。
      void backfillImported(result.ids, () => gen !== clearGenRef.current).catch(() => {})
      const message = [t('workbench.archive.importCount', { count: result.imported })]
      if (result.dropped) message.push(t('workbench.archive.importDropped', { count: result.dropped }))
      setArchiveResult({
        tone: 'success',
        title: t('workbench.archive.importSuccess'),
        message: message.join('\n'),
      })
    } catch (err) {
      setArchiveResult({ tone: 'error', title: t('workbench.archive.importFailed'), message: String(err) })
    } finally {
      importingRef.current = false
      setImportProgress(null)
      archiveBusyRef.current = false
      setArchiveBusy(false)
    }
  }, [t])

  const [confirmInstall, setConfirmInstall] = useState<'startup' | 'manual' | null>(null)
  const manualInstallRequestedRef = useRef(false)
  const [installing, setInstalling] = useState(false)
  const [installResult, setInstallResult] = useState<{
    tone: 'success' | 'error'
    title: string
    message: string
  } | null>(null)
  const openInstallCert = useCallback(() => {
    manualInstallRequestedRef.current = true
    setConfirmInstall('manual')
  }, [])
  useEffect(() => {
    if (usePrefs.getState().skipCertificatePrompt) return
    let alive = true
    Bridge.isCATrusted()
      .then((trusted) => {
        // 手动安装流程一旦开始，启动检测的迟到结果就不再触发提示。
        if (!alive || trusted !== false || manualInstallRequestedRef.current) return
        setConfirmInstall('startup')
      })
      .catch((err: unknown) => {
        console.warn('检测根证书信任状态失败', err)
      })
    return () => {
      alive = false
    }
  }, [])
  const runInstallCert = useCallback(async () => {
    setInstalling(true)
    try {
      await Bridge.installCAToSystem()
      setInstallResult({
        tone: 'success',
        title: t('certs.installSuccessTitle'),
        message: t('certs.installSuccess'),
      })
    } catch (e: unknown) {
      const msg = e instanceof Error ? e.message : String(e)
      setInstallResult({
        tone: 'error',
        title: t('certs.installFailedTitle'),
        message: t('certs.installFailed', { error: localizeInstallError(msg) }),
      })
    } finally {
      setConfirmInstall(null)
      setInstalling(false)
    }
  }, [t])

  // ─── 根证书管理:重新生成 / 导出多格式 / 导入 p12 ───
  const [confirmRegen, setConfirmRegen] = useState(false)
  const [regenerating, setRegenerating] = useState(false)
  const [exportP12Pending, setExportP12Pending] = useState(false)
  // 导入 p12 流程先记录文件路径，再显示口令弹窗。
  const [importP12Path, setImportP12Path] = useState<string | null>(null)
  const [importing, setImporting] = useState(false)
  const [caResult, setCaResult] = useState<{
    tone: 'success' | 'error'
    title: string
    message: string
  } | null>(null)

  const runExportAs = useCallback(
    async (format: 'pem' | 'crt' | 'der' | 'p12' | 'bundle', password: string) => {
      try {
        const saved = await Bridge.exportCACertAs(format, password)
        // saved=false 表示用户取消保存，保留当前页面状态。
        if (saved) {
          setCaResult({
            tone: 'success',
            title: t('certs.exportSuccessTitle'),
            message: t('certs.exportSuccess', { format: format.toUpperCase() }),
          })
        }
      } catch (e: unknown) {
        const msg = e instanceof Error ? e.message : String(e)
        setCaResult({
          tone: 'error',
          title: t('certs.exportFailedTitle'),
          message: t('certs.exportFailed', { error: msg }),
        })
      }
    },
    [t],
  )

  const openExportP12 = useCallback(() => setExportP12Pending(true), [])

  // 广播根 CA 变更事件，供证书页刷新指纹。
  const emitCaChanged = useCallback(() => {
    try {
      void Events.Emit('ca_changed', null)
    } catch {
      /* 浏览器预览环境没有 Wails 事件通道。 */
    }
  }, [])

  const runRegenerate = useCallback(async () => {
    setRegenerating(true)
    try {
      const p = await Bridge.regenerateCA()
      setConfirmRegen(false)
      setCaResult({
        tone: p ? 'success' : 'error',
        title: t('certs.regenerateResultTitle'),
        message: p ? t('certs.regenerateSuccess') : t('certs.regenerateFailed'),
      })
      emitCaChanged()
    } catch (e: unknown) {
      const msg = e instanceof Error ? e.message : String(e)
      setConfirmRegen(false)
      setCaResult({
        tone: 'error',
        title: t('certs.regenerateResultTitle'),
        message: t('certs.regenerateFailedReason', { error: msg }),
      })
    } finally {
      setRegenerating(false)
    }
  }, [t, emitCaChanged])

  const openImportP12 = useCallback(async () => {
    try {
      const path = await Bridge.pickImportCAFile()
      if (!path) return
      setImportP12Path(path)
    } catch {
      /* 浏览器预览环境没有原生文件对话框。 */
    }
  }, [])

  const runImportP12 = useCallback(
    async (password: string) => {
      if (!importP12Path) return
      setImporting(true)
      try {
        await Bridge.importCAFromFile(importP12Path, password)
        setCaResult({
          tone: 'success',
          title: t('certs.importSuccessTitle'),
          message: t('certs.importSuccess'),
        })
        emitCaChanged()
      } catch (e: unknown) {
        const msg = e instanceof Error ? e.message : String(e)
        setCaResult({
          tone: 'error',
          title: t('certs.importFailedTitle'),
          message: t('certs.importFailed', { error: msg }),
        })
      } finally {
        // 导入流程结束后清理路径并关闭进行中状态。
        setImportP12Path(null)
        setImporting(false)
      }
    },
    [importP12Path, t, emitCaChanged],
  )

  /* ── 深链：?select=json|<idx> 自动选中一行 ── */
  useEffect(() => {
    const sel = new URLSearchParams(window.location.search).get('select')
    if (sel) {
      const target =
        sel === 'json'
          ? [...rows].reverse().find((r) => r.contentKind === 'json' && r.resText) ?? rows[rows.length - 1]
          : rows[Number(sel) || 0]
      if (target) selectSingle(target.id)
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  /* ── 子窗口 → 主窗口 的跨窗事件：导航 / 清空 ── */
  useEffect(() => {
    const offs: Array<() => void> = []
    try {
      offs.push(
        Events.On('main_nav', (e: { data?: string }) => {
          const v = e?.data
          if (v === 'certs') openCertGuide()
          else if (typeof v === 'string' && NAV_VIEWS.includes(v as WorkbenchView)) setView(v as WorkbenchView)
        }),
      )
      offs.push(Events.On('data_cleared', () => clearLocal()))
      offs.push(Events.On('certificate_install_requested', openInstallCert))
      offs.push(
        Events.On('session_import_progress', (e: { data?: { read: number; total: number } }) => {
          // 事件与调用返回走不同通道，导入结束后才到达的进度不再显示。
          if (importingRef.current && e?.data) setImportProgress(e.data)
        }),
      )
    } catch {
      /* 非 Wails 环境：忽略 */
    }
    return () => {
      for (const off of offs) {
        try {
          off()
        } catch {
          /* ignore */
        }
      }
    }
  }, [clearLocal, openInstallCert, openCertGuide])

  /* ── 窗口缩放：按可用空间重新夹紧详情宽度 ── */
  useEffect(() => {
    const onResize = () => setDetailWidth((w) => clampDetail(w))
    window.addEventListener('resize', onResize)
    return () => window.removeEventListener('resize', onResize)
  }, [])

  /* ── 全局快捷键 ── */
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      const mod = e.ctrlKey || e.metaKey
      if (mod && !e.shiftKey && e.key.toLowerCase() === 'f') {
        e.preventDefault()
        focusSearch()
        return
      }
      if (mod && !e.shiftKey && e.key.toLowerCase() === 'j' && !isTypingTarget()) {
        e.preventDefault()
        toggleTheme()
        return
      }
      // Ctrl/Cmd+R：暂停/继续捕获，并接管 WebView 默认刷新快捷键。
      if (mod && !e.shiftKey && e.key.toLowerCase() === 'r') {
        e.preventDefault()
        toggleCapture()
        return
      }
      // Ctrl/Cmd+E：导出 HAR
      if (mod && !e.shiftKey && e.key.toLowerCase() === 'e') {
        e.preventDefault()
        openExport()
        return
      }
      // Ctrl/Cmd+N：打开空白构造器窗口，带修饰键时输入控件仍可触发。
      if (mod && !e.shiftKey && e.key.toLowerCase() === 'n') {
        e.preventDefault()
        void openComposeWindow().catch(() => {})
        return
      }
      // Alt+K / Alt+B / Alt+P：顶部菜单在规则 / 断点 / 插件三项上标着的快捷键。
      if (e.altKey && !mod && !e.shiftKey && !isTypingTarget()) {
        const target = ALT_NAV[e.code]
        if (target) {
          e.preventDefault()
          handleNav(target)
          return
        }
      }
      if (e.key === 'Escape') {
        // 模态对话框优先处理 Esc，主界面选择与右键菜单保持不变。
        if (document.querySelector(MODAL_SELECTOR)) return
        // 优先关闭右键菜单；输入框聚焦时把 Esc 留给输入框自己（清空/失焦）
        if (ctxMenu) setCtxMenu(null)
        else if (isTypingTarget()) return
        else if (focusedId || selectedIds.size) clearSelection()
        return
      }

      // 以下快捷键仅在流量视图、焦点不在输入框且没有模态弹窗时生效。
      if (view !== 'traffic' || isTypingTarget()) return
      if (document.querySelector(MODAL_SELECTOR)) return

      if (mod && e.key.toLowerCase() === 'a') {
        e.preventDefault()
        selectAll()
      } else if (mod && e.key === 'Delete') {
        // 与「文件 → 清空流量 Ctrl+Del」一致
        e.preventDefault()
        clear()
      } else if (e.key === 'Delete' || e.key === 'Backspace') {
        e.preventDefault()
        deleteSelected()
      } else if (mod && e.shiftKey && e.key.toLowerCase() === 'c') {
        e.preventDefault()
        if (focusedRow) void copyCurl(focusedRow)
      } else if (!e.altKey && !e.shiftKey && !e.repeat && e.key.toLowerCase() === 'r') {
        // 裸 R 重发选中行；Ctrl/Cmd+R 已在上方处理为暂停/继续。
        e.preventDefault()
        resendSelected()
      } else if (!e.altKey && e.shiftKey && !e.repeat && e.key.toLowerCase() === 'r') {
        // Shift+R 将焦点行送入构造器编辑并重发。
        e.preventDefault()
        if (focusedId) void openComposeWindow(focusedId).catch(() => {})
      } else if (
        e.key === 'ArrowDown' ||
        e.key === 'ArrowUp' ||
        (gridMode && (e.key === 'ArrowLeft' || e.key === 'ArrowRight'))
      ) {
        e.preventDefault()
        if (!displayRows.length) return
        const vertical = e.key === 'ArrowDown' || e.key === 'ArrowUp'
        const step = gridMode && vertical ? galleryColsRef.current : 1
        const forward = e.key === 'ArrowDown' || e.key === 'ArrowRight'
        const last = displayRows.length - 1
        const current = displayRows.findIndex((r) => r.id === focusedId)
        let next = current < 0 ? (forward ? 0 : last) : current + (forward ? step : -step)
        if (next < 0 || next > last) {
          // 越界时停在原处；网格里下方还有一行但同列为空时落到末张，避免最后一行不满时 ↓ 失效。
          const hasRowBelow = Math.floor(current / step) < Math.floor(last / step)
          next = forward && hasRowBelow ? last : current
        }
        selectSingle(displayRows[next].id)
      } else if (e.altKey && MARK_BY_CODE[e.code]) {
        e.preventDefault()
        setMarkFor(MARK_BY_CODE[e.code])
      } else if (e.altKey && e.code === 'Digit0') {
        e.preventDefault()
        setMarkFor(undefined)
      }
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [
    focusSearch,
    toggleTheme,
    toggleCapture,
    handleNav,
    openExport,
    ctxMenu,
    focusedId,
    focusedRow,
    selectedIds,
    clearSelection,
    selectAll,
    deleteSelected,
    resendSelected,
    clear,
    selectSingle,
    setMarkFor,
    displayRows,
    view,
    gridMode,
  ])

  /* ── 详情面板宽度拖拽 ── */
  const startResize = useCallback(
    (e: ReactPointerEvent) => {
      e.preventDefault()
      const startX = e.clientX
      const startW = detailWidth
      let lastW = startW
      const onMove = (ev: PointerEvent) => {
        lastW = clampDetail(startW + (startX - ev.clientX))
        setDetailWidth(lastW)
      }
      const onUp = () => {
        window.removeEventListener('pointermove', onMove)
        window.removeEventListener('pointerup', onUp)
        document.body.style.cursor = ''
        document.body.style.userSelect = ''
        // 拖拽结束时写回持久化偏好。
        setPref({ detailWidth: lastW })
      }
      document.body.style.cursor = 'col-resize'
      document.body.style.userSelect = 'none'
      window.addEventListener('pointermove', onMove)
      window.addEventListener('pointerup', onUp)
    },
    [detailWidth, setPref],
  )

  /* ── 右键菜单 ── */
  /**
   * 被断点按住的行在当前工作台打开改包编辑器。
   * 断点页提供批量处置与规则管理，详情焦点行直接进入编辑器。
   */
  const editBreakpoint = useCallback((id: string) => {
    useAppStore.getState().setEditingBreakpoint(id)
  }, [])

  const handleRowDoubleClick = useCallback(
    (row: TrafficRow) => {
      if (row.paused) editBreakpoint(row.id)
    },
    [editBreakpoint],
  )

  const handleRowContextMenu = useCallback(
    (row: TrafficRow, e: ReactMouseEvent) => {
      e.preventDefault()
    // 右键未选中行时切换为单选；已选中行保持多选并移动焦点。
      if (!selectedIds.has(row.id)) {
        selectSingle(row.id)
      } else {
        setFocusedId(row.id)
        anchorRef.current = row.id
      }
      setCtxMenu({ x: e.clientX, y: e.clientY, rowId: row.id })
    },
    [selectedIds, selectSingle],
  )

  const ctxItems = useMemo<MenuNode[]>(() => {
    if (!ctxMenu) return []
    const row = rows.find((r) => r.id === ctxMenu.rowId)
    if (!row) return []
    const ids = selectedIds.size ? [...selectedIds] : [row.id]
    const many = ids.length > 1
    // 复制类操作的目标行集（与 copyFromRows 的取行逻辑一致），disabled 判据基于整个目标集
    const targets = selectedRows.length > 0 ? selectedRows : [row]
    // 右键行立即视为已读，保持菜单标签与焦点状态一致。
    const allRead = ids.every((id) => readIds.has(id) || id === row.id)
    const anyMarked = ids.some((id) => marks[id])
    const curMark = marks[row.id]
    return [
      // 断点处置项置于菜单首位。
      ...(row.paused
        ? ([
            { label: t('breakpoints.paused.edit'), icon: PenSquare, onSelect: () => editBreakpoint(row.id) },
            {
              label: t('breakpoints.paused.resumeAsIs'),
              icon: Play,
              onSelect: () => void breakpoints.resume(row.id, null).catch(() => {}),
            },
            { label: t('breakpoints.paused.abort'), icon: Ban, onSelect: () => void breakpoints.abort(row.id).catch(() => {}) },
            { type: 'separator' },
          ] as MenuNode[])
        : []),
      {
        label: t('workbench.ctx.copy'),
        icon: Copy,
        submenu: [
          {
            label: t('workbench.ctx.copyCurlBash'),
            shortcut: 'Ctrl+Shift+C',
            onSelect: () => void copyCurl(row, 'bash'),
          },
          { label: t('workbench.ctx.copyCurlCmd'), onSelect: () => void copyCurl(row, 'cmd') },
          { type: 'separator' },
          { label: many ? t('workbench.ctx.copyUrlN', { count: ids.length }) : 'URL', onSelect: () => copyFromRows((r) => r.url) },
          { label: 'Host', onSelect: () => copyFromRows((r) => r.host) },
          { label: t('workbench.ctx.copyPath'), onSelect: () => copyFromRows((r) => r.path) },
          { type: 'separator' },
          {
            label: t('workbench.ctx.copyReqHeaders'),
            disabled: !targets.some((r) => r.reqHeaders),
            onSelect: () => copyFromRows((r) => (r.reqHeaders ? headersToText(r.reqHeaders, r.reqHeadersB64) : undefined)),
          },
          {
            label: t('workbench.ctx.copyResHeaders'),
            disabled: !targets.some((r) => r.resHeaders),
            onSelect: () => copyFromRows((r) => (r.resHeaders ? headersToText(r.resHeaders, r.resHeadersB64) : undefined)),
          },
          {
            label: t('workbench.ctx.copyReqBody'),
            disabled: !targets.some((r) => r.reqText),
            onSelect: () => void copyBodiesFromRows('req'),
          },
          {
            label: t('workbench.ctx.copyResBody'),
            disabled: !targets.some((r) => r.resText),
            onSelect: () => void copyBodiesFromRows('res'),
          },
        ],
      },
      {
        label: t('workbench.ctx.select'),
        icon: ListChecks,
        submenu: [
          { label: t('workbench.ctx.selectAll'), shortcut: 'Ctrl+A', onSelect: selectAll },
          { label: t('workbench.ctx.deselect'), shortcut: 'Esc', onSelect: clearSelection },
          { label: t('workbench.ctx.invertSelection'), onSelect: invertSelection },
        ],
      },
      { type: 'separator' },
      {
        label: many ? t('workbench.ctx.resendN', { count: ids.length }) : t('workbench.ctx.resend'),
        shortcut: 'R',
        icon: Send,
        onSelect: () => ids.forEach((id) => void Bridge.resendFlow(id).catch(() => {})),
      },
      {
        // 构造器一次编辑一份请求，使用右键行作为编辑来源。
        label: t('workbench.ctx.editResend'),
        shortcut: 'Shift+R',
        icon: PenSquare,
        onSelect: () => void openComposeWindow(row.id).catch(() => {}),
      },
      { type: 'separator' },
      ...flowRuleItems(row),
      ...(row.kind === 'http' ? ([{ type: 'separator' }] as MenuNode[]) : []),
      ...captureAppItems(row),
      {
        label: t('workbench.ctx.highlight'),
        icon: Highlighter,
        submenu: [
          ...MARK_OPTIONS.map((m) => ({
            label: t(m.labelKey),
            swatch: m.swatch,
            shortcut: m.shortcut,
            checked: curMark === m.color,
            onSelect: () => setMarkFor(m.color),
          })),
          { type: 'separator' as const },
          { label: t('workbench.ctx.markReset'), shortcut: 'Alt+0', disabled: !anyMarked, onSelect: () => setMarkFor(undefined) },
        ],
      },
      allRead
        ? { label: many ? t('workbench.ctx.markUnreadN', { count: ids.length }) : t('workbench.ctx.markUnread'), icon: EyeOff, onSelect: () => setReadFor(false) }
        : { label: many ? t('workbench.ctx.markReadN', { count: ids.length }) : t('workbench.ctx.markRead'), icon: Eye, onSelect: () => setReadFor(true) },
      { type: 'separator' },
      {
        label: many ? t('workbench.ctx.deleteN', { count: ids.length }) : t('workbench.ctx.delete'),
        shortcut: 'Del',
        icon: Trash2,
        danger: true,
        onSelect: deleteSelected,
      },
      { label: t('workbench.ctx.clearAll'), icon: Trash2, danger: true, onSelect: clear },
    ]
  }, [
    ctxMenu,
    rows,
    selectedIds,
    selectedRows,
    readIds,
    breakpoints,
    editBreakpoint,
    marks,
    copyFromRows,
    copyBodiesFromRows,
    selectAll,
    clearSelection,
    invertSelection,
    setMarkFor,
    setReadFor,
    deleteSelected,
    clear,
    flowRuleItems,
    captureAppItems,
    t,
  ])

  /* ── 菜单 ── */
  const menus: TopMenu[] = useMemo(
    () => [
      {
        id: 'traffic',
        label: t('workbench.menu.traffic'),
        items: [
          {
            label: capturing ? t('workbench.menu.pauseCapture') : t('workbench.menu.resumeCapture'),
            shortcut: 'Ctrl+R',
            icon: capturing ? Pause : Play,
            onSelect: toggleCapture,
          },
          {
            label: t('workbench.ctx.resend'),
            shortcut: 'R',
            icon: Send,
            disabled: selectedIds.size === 0 && !focusedId,
            onSelect: resendSelected,
          },
          {
            label: t('workbench.ctx.editResend'),
            shortcut: 'Shift+R',
            icon: PenSquare,
            disabled: !focusedId,
            onSelect: () => {
              if (focusedId) void openComposeWindow(focusedId).catch(() => {})
            },
          },
          {
            label: t('workbench.menu.newRequest'),
            shortcut: 'Ctrl+N',
            icon: FilePlus2,
            onSelect: () => void openComposeWindow().catch(() => {}),
          },
          {
            label: t('workbench.menu.deleteSelected'),
            shortcut: 'Del',
            icon: Trash2,
            disabled: selectedIds.size === 0 && !focusedId,
            danger: true,
            onSelect: deleteSelected,
          },
          { type: 'separator' },
          { label: t('workbench.menu.importSessions'), icon: Upload, disabled: archiveBusy || !isConnected, onSelect: () => void doImportSessions() },
          { label: t('workbench.menu.exportHar'), disabled: archiveBusy || !isConnected, shortcut: 'Ctrl+E', icon: FileDown, onSelect: openExport },
          { type: 'separator' },
          { label: t('workbench.menu.clearTraffic'), shortcut: 'Ctrl+Del', icon: Trash2, danger: true, onSelect: clear },
        ],
      },
      {
        id: 'tools',
        label: t('workbench.menu.tools'),
        items: [
          { label: t('workbench.menu.rules'), shortcut: 'Alt+K', icon: Shuffle, onSelect: openRules },
          { label: t('workbench.menu.breakpoints'), shortcut: 'Alt+B', icon: CircleDot, onSelect: () => setView('breakpoints') },
          { label: t('workbench.menu.scriptsPlugins'), shortcut: 'Alt+P', icon: Puzzle, onSelect: openPlugins },
          { label: t('workbench.menu.mcp'), icon: Plug, onSelect: () => setView('mcp') },
          { type: 'separator' },
          {
            label: t('workbench.menu.decode'),
            icon: Code2,
            submenu: [
              { label: t('workbench.menu.base64Decode'), onSelect: () => void openToolboxWindow('base64dec').catch(() => {}) },
              { label: t('workbench.menu.urlDecode'), onSelect: () => void openToolboxWindow('urldec').catch(() => {}) },
              { label: t('workbench.menu.jwtDecode'), onSelect: () => void openToolboxWindow('jwt').catch(() => {}) },
            ],
          },
          {
            label: t('workbench.menu.encode'),
            icon: Braces,
            submenu: [
              { label: t('workbench.menu.base64Encode'), onSelect: () => void openToolboxWindow('base64enc').catch(() => {}) },
              { label: t('workbench.menu.urlEncode'), onSelect: () => void openToolboxWindow('urlenc').catch(() => {}) },
            ],
          },
          {
            label: t('workbench.menu.digest'),
            icon: Fingerprint,
            submenu: [
              { label: 'MD5', onSelect: () => void openToolboxWindow('md5').catch(() => {}) },
              { label: 'SHA-1', onSelect: () => void openToolboxWindow('sha1').catch(() => {}) },
              { label: 'SHA-256', onSelect: () => void openToolboxWindow('sha256').catch(() => {}) },
            ],
          },
          {
            label: t('workbench.menu.generate'),
            icon: Wand2,
            submenu: [
              { label: t('workbench.menu.timestamp'), onSelect: () => void openToolboxWindow('timestamp').catch(() => {}) },
              { label: 'UUID', onSelect: () => void openToolboxWindow('uuid').catch(() => {}) },
              { label: t('workbench.menu.qrCode'), icon: QrCode, onSelect: () => void openToolboxWindow('qr').catch(() => {}) },
            ],
          },
        ],
      },
      {
        id: 'proxy',
        label: t('workbench.menu.proxy'),
        items: [
          { label: t('workbench.menu.systemProxy'), checked: systemProxy, onSelect: () => setSystemProxy(!systemProxy) },
          { label: t('workbench.menu.autoSystemProxy'), checked: autoSystemProxy, onSelect: () => setAutoSystemProxy(!autoSystemProxy) },
          {
            label: t('workbench.menu.tun'),
            checked: isTunOn(tunPhase),
            // 询问是否仍然开启期间不能再点。macOS 原生勾选项被点击时会先自行翻转勾选，而阶段没变时菜单不会
            // 重推；提示框开、关带来的变化让菜单重推，原生勾选随之恢复为实际状态。
            disabled: isTunClosing(tunPhase) || tunPrompt,
            onSelect: toggleTun,
          },
          { type: 'separator' },
          { label: t('workbench.menu.throttle'), checked: throttle, onSelect: toggleThrottle },
          { label: t('workbench.menu.upstreamProxy'), onSelect: openSettings },
        ],
      },
      {
        id: 'certs',
        label: t('workbench.menu.certs'),
        items: [
          { label: t('workbench.menu.certGuide'), icon: ShieldCheck, onSelect: () => openCertGuide() },
          { label: t('workbench.menu.importServerCert'), icon: FileKey2, onSelect: openServerCerts },
          { label: t('workbench.menu.installCertToSystem'), icon: ShieldCheck, onSelect: openInstallCert },
          {
            label: t('workbench.menu.installIOSDevice'),
            icon: Smartphone,
            onSelect: () => openCertGuide('ios'),
          },
          {
            label: t('workbench.menu.installAndroidDevice'),
            icon: Smartphone,
            onSelect: () => openCertGuide('android'),
          },
          { type: 'separator' },
          { label: t('workbench.menu.importP12'), icon: Upload, onSelect: () => void openImportP12() },
          { label: t('workbench.menu.regenerateCa'), icon: RefreshCw, danger: true, onSelect: () => setConfirmRegen(true) },
          { type: 'separator' },
          {
            label: t('workbench.menu.exportCertificate'),
            icon: Download,
            submenu: [
              { label: t('workbench.menu.exportFormatPem'), onSelect: () => void runExportAs('pem', '') },
              { label: t('workbench.menu.exportFormatCrt'), onSelect: () => void runExportAs('crt', '') },
              { label: t('workbench.menu.exportFormatDer'), onSelect: () => void runExportAs('der', '') },
              { label: t('workbench.menu.exportFormatP12'), onSelect: openExportP12 },
              { label: t('workbench.menu.exportFormatBundle'), onSelect: () => void runExportAs('bundle', '') },
            ],
          },
        ],
      },
      {
        id: 'edit',
        label: t('workbench.menu.edit'),
        items: [
          { label: t('workbench.menu.find'), shortcut: 'Ctrl+F', onSelect: focusSearch },
          { label: t('workbench.menu.clearFilter'), onSelect: clearFilter },
          { type: 'separator' },
          { label: t('workbench.menu.selectAll'), shortcut: 'Ctrl+A', onSelect: selectAll },
          { label: t('workbench.menu.deselect'), shortcut: 'Esc', onSelect: clearSelection },
          { label: t('workbench.menu.invertSelection'), onSelect: invertSelection },
          { type: 'separator' },
          { label: t('workbench.menu.deleteSelected'), shortcut: 'Del', icon: Trash2, danger: true, onSelect: deleteSelected },
        ],
      },
      {
        id: 'view',
        label: t('workbench.menu.view'),
        items: [
          { label: isDark ? t('workbench.menu.switchToLight') : t('workbench.menu.switchToDark'), shortcut: 'Ctrl+J', onSelect: toggleTheme },
          { label: t('workbench.menu.followLatest'), checked: follow, onSelect: () => setFollow(!follow) },
          { label: searchVisible ? t('workbench.menu.hideSearch') : t('workbench.menu.showSearch'), onSelect: toggleSearch },
          { type: 'separator' },
          { label: t('workbench.menu.traffic'), checked: view === 'traffic', onSelect: () => setView('traffic') },
          { label: t('workbench.menu.rules'), onSelect: openRules },
          { label: t('workbench.menu.breakpoints'), checked: view === 'breakpoints', onSelect: () => setView('breakpoints') },
          { label: t('workbench.menu.plugins'), onSelect: openPlugins },
          { label: t('workbench.menu.mcp'), checked: view === 'mcp', onSelect: () => setView('mcp') },
          { label: t('workbench.menu.certs'), onSelect: () => openCertGuide() },
          { label: t('workbench.menu.settings'), onSelect: openSettings },
        ],
      },
      {
        id: 'help',
        label: t('workbench.menu.help'),
        items: [
          { label: t('workbench.menu.docs'), icon: Info, onSelect: () => openExternal(docsUrl(i18n.language)) },
          { label: t('workbench.menu.about'), icon: Binary, onSelect: openAbout },
        ],
      },
    ],
    [
      t,
      i18n.language,
      isDark,
      follow,
      searchVisible,
      view,
      capturing,
      systemProxy,
      autoSystemProxy,
      tunPhase,
      tunPrompt,
      throttle,
      selectedIds,
      focusedId,
      clear,
      focusSearch,
      clearFilter,
      toggleTheme,
      toggleCapture,
      toggleSearch,
      openSettings,
      openPlugins,
      openRules,
      openAbout,
      openExport,
      doImportSessions,
      archiveBusy,
      isConnected,
      openInstallCert,
      openServerCerts,
      openCertGuide,
      openImportP12,
      openExportP12,
      runExportAs,
      selectAll,
      clearSelection,
      invertSelection,
      deleteSelected,
      resendSelected,
      setFollow,
      setSystemProxy,
      setAutoSystemProxy,
      toggleThrottle,
    ],
  )

  useNativeMenu(menus, { openSettings, openAbout })

  const trafficListProps: TrafficListProps = {
    rows: displayRows,
    focusedId,
    selectedIds,
    readIds,
    marks,
    onRowClick: handleRowClick,
    onRowDoubleClick: handleRowDoubleClick,
    onRowContextMenu: handleRowContextMenu,
    follow,
  }

  return (
    <div className="wb-root flex h-screen w-screen flex-col overflow-hidden">
      <TitleBar menus={menus} isDark={isDark} onToggleTheme={toggleTheme} connected={isConnected} />

      <div className="flex min-h-0 flex-1">
        <IconRail view={view} onChange={handleNav} badges={{ breakpoints: pausedCount }} />

        <div className="flex min-h-0 min-w-0 flex-1 flex-col">
          {view === 'traffic' ? (
            <>
              <ProxyBar
                proxyAddr={proxyAddr}
                lanIPs={lanIPs}
                selectedLanIP={effectiveLanIP}
                onSelectLanIP={(ip) => setPref({ lanIP: ip === lanIPs[0]?.ip ? '' : ip })}
                onRefreshLanIPs={lanBridgeOk ? refreshLanIPs : undefined}
                capturing={capturing}
                onToggleCapture={toggleCapture}
                onClear={clear}
                onNav={handleNav}
                onEditProxy={openSettings}
                systemProxy={systemProxy}
                onToggleSystemProxy={() => setSystemProxy(!systemProxy)}
                throttle={throttle}
                onToggleThrottle={toggleThrottle}
                breakpointsArmed={globalBreak.onRequest || globalBreak.onResponse}
                pausedCount={pausedCount}
              />
              <Toolbar
                chips={chips}
                onChip={(k) => setFilterSel((prev) => toggleFilterChip(prev, k))}
                follow={follow}
                onToggleFollow={() => setFollow(!follow)}
                searchVisible={searchVisible}
                onToggleSearch={toggleSearch}
                searchRow={
                  <SearchConditions
                    conditions={conditions}
                    logic={logic}
                    invalid={search.invalid}
                    bizEnabled={bizEnabled}
                    onConditions={setConditions}
                    onLogic={setLogic}
                    onCollapse={toggleSearch}
                    focusRef={searchRef}
                  />
                }
                searchActive={searchActive}
                filterActive={!filterEmpty || searchActive}
                onClearFilter={clearFilter}
                savedFilters={<SavedFilters current={currentFilter} bizEnabled={bizEnabled} onApply={applySavedFilter} />}
                layout={imageFilter ? { grid: imageGrid, onChange: (grid) => setPref({ imageGrid: grid }) } : undefined}
              />

              <div className="flex min-h-0 flex-1">
                {gridMode ? (
                  <ImageGallery {...trafficListProps} colsRef={galleryColsRef} />
                ) : (
                  <TrafficTable
                    {...trafficListProps}
                    onMarqueeSelect={handleMarqueeSelect}
                    onMarqueeEnd={handleMarqueeEnd}
                    sort={sort}
                    onSortChange={setSort}
                  />
                )}

                {focusedRow && (
                  <>
                    <ResizeHandle orientation="col" grip onPointerDown={startResize} />
                    <div className="shrink-0" style={{ width: detailWidth }}>
                      {/* key 含面板类型：同一行切换 http、流或 ws 时重挂载，确保 portal 查找使用当前面板区域 */}
                      <FindScope key={`${focusedRow.id}:${focusedRow.kind === 'ws' ? 'ws' : focusedHasStream ? 'stream' : 'http'}`}>
                        {focusedRow.kind === 'ws' ? (
                          <WsDetailPanel row={focusedRow} onClose={clearSelection} />
                        ) : focusedHasStream ? (
                          <StreamDetailPanel row={focusedRow} onClose={clearSelection} />
                        ) : (
                          <DetailPanel
                            row={focusedRow}
                            onClose={clearSelection}
                            onEditBreakpoint={() => editBreakpoint(focusedRow.id)}
                            onResumeBreakpoint={() => void breakpoints.resume(focusedRow.id, null).catch(() => {})}
                            onAbortBreakpoint={() => void breakpoints.abort(focusedRow.id).catch(() => {})}
                          />
                        )}
                      </FindScope>
                    </div>
                  </>
                )}
              </div>

              {ctxMenu && ctxItems.length > 0 && (
                <ContextMenu x={ctxMenu.x} y={ctxMenu.y} items={ctxItems} onClose={() => setCtxMenu(null)} />
              )}
            </>
          ) : view === 'breakpoints' ? (
            <BreakpointsView />
          ) : view === 'mcp' ? (
            <McpView nav={mcpNav} />
          ) : (
            <SettingsView />
          )}
        </div>
      </div>

      <StatusBar
        proxyAddr={proxyAddr}
        capturing={capturing}
        total={rows.length}
        filtered={filtered.length}
        selectedSeq={focusedRow?.seq}
        selectedCount={selectedIds.size}
        connected={isConnected}
        pausedCount={pausedCount}
        onGoBreakpoints={() => handleNav('breakpoints')}
        onGoMcp={() => setView('mcp')}
        onInstallCert={openInstallCert}
      />

      {/* 改包编辑器只挂这一份:流量表右键/双击、详情横幅、断点页的编辑按钮都指向它。 */}
      <BreakpointEditorHost />

      {certGuideOpen && (
        <CertGuideDialog
          platform={certPlatform}
          onPlatformChange={setCertPlatform}
          onClose={() => setCertGuideOpen(false)}
          onInstall={openInstallCert}
          installing={installing}
          covered={!!confirmInstall || !!installResult}
          proxyHost={effectiveLanIP}
          proxyPort={port}
        />
      )}

      <TunDialogs onInstallCert={openInstallCert} />

      {confirmInstall && (
        <ConfirmDialog
          title={t('certs.installTitle')}
          message={t(
            confirmInstall === 'startup'
              ? 'certs.startupInstallConfirm'
              : 'certs.installConfirm',
          )}
          confirmLabel={t('certs.installToSystem')}
          cancelLabel={t('certs.cancel')}
          tone="primary"
          busy={installing}
          secondaryAction={
            confirmInstall === 'startup'
              ? {
                  label: t('certs.dontRemindAgain'),
                  onClick: () => {
                    setPref({ skipCertificatePrompt: true })
                    setConfirmInstall(null)
                  },
                }
              : undefined
          }
          onConfirm={runInstallCert}
          onClose={() => setConfirmInstall(null)}
        />
      )}

      {throttleDialogOpen && (
        <ThrottleDialog
          initialValue={throttleKiBps}
          title={t('settings.proxy.throttleDialogTitle')}
          message={t('settings.proxy.throttleDialogMessage')}
          rateLabel={t('settings.proxy.throttleRate')}
          rangeLabel={t('settings.proxy.throttleRange', {
            min: MIN_THROTTLE_KIBPS,
            max: MAX_THROTTLE_KIBPS,
          })}
          invalidLabel={t('settings.proxy.throttleInvalid', {
            min: MIN_THROTTLE_KIBPS,
            max: MAX_THROTTLE_KIBPS,
          })}
          confirmLabel={t('settings.proxy.throttleEnable')}
          cancelLabel={t('settings.proxy.throttleCancel')}
          onSubmit={enableThrottle}
          onClose={() => setThrottleDialogOpen(false)}
        />
      )}

      {flowRuleNotice && (
        <InfoDialog
          title={flowRuleNotice.title}
          message={flowRuleNotice.message}
          tone="error"
          okLabel={t('certs.close')}
          onClose={clearFlowRuleNotice}
        />
      )}

      {goneSession && (
        <InfoDialog
          title={t('mcp.activity.locateSession', { id: goneSession })}
          message={t('mcp.activity.sessionGone')}
          okLabel={t('certs.close')}
          onClose={() => setGoneSession(undefined)}
        />
      )}

      {captureAppNotice && (
        <InfoDialog
          title={captureAppNotice.title}
          message={captureAppNotice.message}
          tone={captureAppNotice.tone}
          okLabel={t('certs.close')}
          onClose={clearCaptureAppNotice}
        />
      )}

      {exportDialogOpen && (
        <ExportDialog
          count={filtered.length}
          initial={exportSanitize}
          onSubmit={(sanitize) => void doExport(sanitize)}
          onClose={() => setExportDialogOpen(false)}
        />
      )}

      {importProgress && (
        <ProgressToast
          title={t('workbench.archive.importing')}
          percent={importProgress.total > 0 ? Math.min(100, Math.floor((importProgress.read / importProgress.total) * 100)) : 0}
          detail={`${formatSize(importProgress.read)} / ${formatSize(importProgress.total)}`}
        />
      )}

      {archiveResult && (
        <InfoDialog
          title={archiveResult.title}
          message={archiveResult.message}
          tone={archiveResult.tone}
          okLabel={t('certs.close')}
          onClose={() => setArchiveResult(null)}
        />
      )}

      {installResult && (
        <InfoDialog
          title={installResult.title}
          message={installResult.message}
          tone={installResult.tone}
          okLabel={t('certs.close')}
          onClose={() => setInstallResult(null)}
        />
      )}

      {confirmRegen && (
        <ConfirmDialog
          title={t('certs.regenerateTitle')}
          message={t('certs.regenerateConfirm')}
          confirmLabel={t('certs.regenerate')}
          cancelLabel={t('certs.cancel')}
          tone="danger"
          busy={regenerating}
          onConfirm={runRegenerate}
          onClose={() => !regenerating && setConfirmRegen(false)}
        />
      )}

      {confirmResend && (
        <ConfirmDialog
          title={t('workbench.resendConfirm.title')}
          message={t('workbench.resendConfirm.message', { count: confirmResend.length })}
          confirmLabel={t('workbench.ctx.resendN', { count: confirmResend.length })}
          cancelLabel={t('workbench.resendConfirm.cancel')}
          tone="primary"
          onConfirm={() => {
            for (const id of confirmResend) void Bridge.resendFlow(id).catch(() => {})
            setConfirmResend(null)
          }}
          onClose={() => setConfirmResend(null)}
        />
      )}

      {exportP12Pending && (
        <PasswordDialog
          title={t('certs.exportP12Title')}
          message={t('certs.exportP12Message')}
          confirmLabel={t('certs.exportP12Confirm')}
          cancelLabel={t('certs.cancel')}
          requireConfirm
          confirmMismatchLabel={t('certs.passwordMismatch')}
          onSubmit={(pw) => {
            setExportP12Pending(false)
            void runExportAs('p12', pw)
          }}
          onClose={() => setExportP12Pending(false)}
        />
      )}

      {importP12Path && (
        <PasswordDialog
          title={t('certs.importP12Title')}
          message={t('certs.importP12Message', { path: importP12Path })}
          confirmLabel={t('certs.importP12Confirm')}
          cancelLabel={t('certs.cancel')}
          allowEmpty
          busy={importing}
          onSubmit={runImportP12}
          onClose={() => !importing && setImportP12Path(null)}
        />
      )}

      {caResult && (
        <InfoDialog
          title={caResult.title}
          message={caResult.message}
          tone={caResult.tone}
          okLabel={t('certs.close')}
          onClose={() => setCaResult(null)}
        />
      )}
    </div>
  )
}
