/**
 * 会话推送的合批与容量淘汰。
 *
 * 每条请求会推好几个事件，每次写 store 都会让流量表把所有会话重新过滤、排序一遍。
 * 推送先按 id 合并在这里，约一帧后一次写进 store：同一会话在这段时间内的开始、更新、完成只写一次。
 * 写入靠定时器而不是动画帧：窗口隐藏时动画帧停发，推送会一直积在队列里。
 *
 * 后端超出容量淘汰最旧的会话，这里记着每类会话见过的最大序号下限（见 SessionFloors），
 * 序号低于它的会话一律不写进、并从 store 删掉；推送丢失或乱序都不影响结果。
 * 单条删除不动下限，另记删除时的序号，见 forgetSession。
 */
import { useAppStore } from '@/store'
import type { HttpSession, StreamSession, WebSocketSession } from '@/types'

interface SessionOf {
  sessions: HttpSession
  webSocketSessions: WebSocketSession
  streamSessions: StreamSession
}
type Kind = keyof SessionOf

interface Queue<T> {
  upserts: Map<string, T>
  /** 本批抬高过的下限；没变时不必扫一遍 store 里的会话。 */
  floor?: number
}
type Queues = { [K in Kind]: Queue<SessionOf[K]> }

const KINDS: readonly Kind[] = ['sessions', 'webSocketSessions', 'streamSessions']

const emptyQueues = (): Queues => ({
  sessions: { upserts: new Map() },
  webSocketSessions: { upserts: new Map() },
  streamSessions: { upserts: new Map() },
})

const noFloors = (): Record<Kind, number> => ({ sessions: 0, webSocketSessions: 0, streamSessions: 0 })

const noRemoved = (): Record<Kind, Map<string, number>> => ({
  sessions: new Map(),
  webSocketSessions: new Map(),
  streamSessions: new Map(),
})

let queues = emptyQueues()
let floors = noFloors()
let removed = noRemoved()
let timer: ReturnType<typeof setTimeout> | undefined

function isEvicted(kind: Kind, session: { id: string; seq: number }): boolean {
  const removedAt = removed[kind].get(session.id)
  return session.seq < floors[kind] || (removedAt !== undefined && session.seq <= removedAt)
}

/** 抬高下限；比已知的低时忽略。 */
export function raiseFloor(kind: Kind, floor: number) {
  if (floor <= floors[kind]) return
  floors[kind] = floor
  for (const [id, seq] of removed[kind]) if (seq < floor) removed[kind].delete(id)
  queues[kind].floor = floor
  schedule()
}

/** 回填取回的一页会话：记下页里带的下限，滤掉取页期间已被淘汰的会话。 */
export function acceptPage<K extends Kind>(kind: K, page: { data: SessionOf[K][]; floor: number }): SessionOf[K][] {
  raiseFloor(kind, page.floor)
  return page.data.filter((s) => !isEvicted(kind, s))
}

/**
 * 本地删掉一条会话（store 由调用方删）：队列里的推送一并丢掉，删除前发出、之后才到的推送序号不比删除时新，
 * 也不再写回。后端重新存入的会话序号更大，照常写入。
 */
export function forgetSession(kind: Kind, id: string) {
  const seq = peekSession(kind, id)?.seq
  queues[kind].upserts.delete(id)
  if (seq !== undefined) removed[kind].set(id, seq)
}

/** 同一会话一批内的多次推送按到达先后叠加；Map 保留首次到达的位置，新会话按到达顺序插入。 */
export function queueUpsert<K extends Kind>(kind: K, session: SessionOf[K]) {
  const { upserts } = queues[kind] as Queue<SessionOf[K]>
  upserts.set(session.id, { ...upserts.get(session.id), ...session })
  schedule()
}

/**
 * 会话的最新状态，还没写进 store 的推送优先。长连接增量要以它为底合并，
 * 否则同一批里的第二条增量会把第一条盖掉。
 */
export function peekSession<K extends Kind>(kind: K, id: string): SessionOf[K] | undefined {
  const queued = (queues[kind] as Queue<SessionOf[K]>).upserts.get(id)
  if (queued) return queued
  return (useAppStore.getState()[kind] as SessionOf[K][]).find((s) => s.id === id)
}

/** 立即把积攒的变更写进 store。 */
export function flushSessions() {
  clearTimeout(timer)
  timer = undefined
  const batch = queues
  queues = emptyQueues()
  for (const kind of KINDS) {
    const { upserts } = batch[kind]
    for (const [id, session] of upserts) if (isEvicted(kind, session)) upserts.delete(id)
  }
  if (KINDS.some((k) => batch[k].upserts.size > 0 || batch[k].floor !== undefined)) {
    useAppStore.getState().applySessionBatch(batch)
  }
}

/** 丢掉还没写进 store 的变更：清空列表时，清空前到达的推送不能在下一批又写回来。 */
export function discardPendingSessions() {
  clearTimeout(timer)
  timer = undefined
  queues = emptyQueues()
  removed = noRemoved()
}

/** 断开后端时连同已知的下限一起丢掉，重新连上时由回填结果重新给出。 */
export function resetSessionSync() {
  discardPendingSessions()
  floors = noFloors()
}

function schedule() {
  timer ??= setTimeout(flushSessions, 16)
}
