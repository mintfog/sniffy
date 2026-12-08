import type { HttpSession, WebSocketSession } from '@/types'
import type { PausedFlow } from '@/workbench/views/breakpoints/model'
import { toRowFromHttp, toRowFromWs } from '../lib/format'
import type { TrafficRow } from '../lib/types'

/**
 * 把 store 里的会话转成流量表的行（oldest-first）。
 *
 * 推送每批只替换少数会话对象，其余对象引用不变，直接复用上次转好的行；
 * 转行要解析 URL 和时间，是整表重算里最贵的一步。
 */
export class TrafficRows {
  private http = new WeakMap<HttpSession, TrafficRow>()
  private ws = new WeakMap<WebSocketSession, TrafficRow>()

  build(httpSessions: readonly HttpSession[], wsSessions: readonly WebSocketSession[], paused: readonly PausedFlow[]): TrafficRow[] {
    if (httpSessions.length === 0 && wsSessions.length === 0) return []
    // 暂停态在前端 join 而不是让后端在命中时补发一条会话更新：那条更新会把该行翻成
    // 一条已完成的记录（暂停期间 flow 还没有响应），也会打乱「进行中」的语义。
    const pausedById = new Map(paused.map((p) => [p.id, p]))
    const rows: TrafficRow[] = []
    for (let i = httpSessions.length - 1; i >= 0; i--) {
      const s = httpSessions[i]
      let row = this.http.get(s)
      if (!row) {
        row = toRowFromHttp(s, s.seq)
        this.http.set(s, row)
      }
      const breakpoint = pausedById.get(s.id)
      rows.push(breakpoint ? { ...row, paused: true, executions: breakpoint.executions ?? row.executions } : row)
    }
    for (let i = wsSessions.length - 1; i >= 0; i--) {
      const s = wsSessions[i]
      let row = this.ws.get(s)
      if (!row) {
        row = toRowFromWs(s, s.seq)
        this.ws.set(s, row)
      }
      rows.push(row)
    }
    // store 是 newest-first，倒着走得到的两段各自基本按时间有序，稳定排序只需合并，近乎线性。
    return rows.sort((a, b) => a.startedAt - b.startedAt)
  }
}
