import { useEffect, useMemo, useRef, useState } from 'react'
import { message, request, useResource } from './api'
import type { LogRow } from './models'

type Position = { cursor?: string; offset?: number; done?: boolean }
type Positions = Record<string, Position>
export type LogQuery = {
  nodeIds: string[]
  kind: string
  limit: number
  siteId?: string
  search?: string
  preset?: string
  status?: number
  since?: string
  until?: string
  currentFile?: boolean
  hosts?: string[]
  methods?: string[]
  statusClasses?: number[]
  client?: string
  pathPrefix?: string
  requestId?: string
  upstream?: string
  upstreamId?: string
  minDurationMs?: number
  blocked?: boolean
}
interface LogStats {
  total: number
  '2xx': number
  '3xx': number
  '4xx': number
  '5xx': number
  slow: number
  avg: number
  p95: number
  scannedBytes: number
  first?: string
  last?: string
  partial: boolean
}
interface Page {
  entries: LogRow[]
  positions?: Positions
  starts?: Positions
  more?: boolean
  gap?: boolean
  scanLimited?: boolean
  scannedUntil?: string
  scannedBytes?: number
  missing?: { nodeId: string; error: string }[]
  partial?: boolean
  stats?: LogStats
}
interface Selection {
  key: string
  query: string
  index: number
  cursors: Positions[]
  page: Page
}

export function useLogPages(query: LogQuery | undefined, minutes?: number, follow = false, online = true) {
  const [restart, setRestart] = useState(0)
  const key = JSON.stringify([query, minutes, follow, restart])
  const pending = useRef<AbortController>()
  const followState = useRef<{ key: string; position?: Positions; count: number; rows: LogRow[] }>({ key, count: 0, rows: [] })
  const [selection, setSelection] = useState<Selection>()
  const [loading, setLoading] = useState(false)
  const [progress, setProgress] = useState<{ index: number; count: number; bytes: number; until?: string }>()
  const [notice, setNotice] = useState('')
  const [error, setError] = useState('')
  const current = selection?.key === key ? selection : undefined

  const [statsFor, setStatsFor] = useState('')
  const statsQuery = current?.query === statsFor && !follow ? statsFor : ''
  const statistics = useResource((signal) => statsQuery
    ? request<Page>('/logs/query', 'POST', { ...JSON.parse(statsQuery), statsOnly: true }, signal)
    : Promise.resolve(undefined), [statsQuery])

  async function load(boundQuery: string, index: number, cursors: Positions[]) {
    if (!online || !query || pending.current) return false
    const controller = new AbortController()
    pending.current = controller
    setError('')
    setNotice('')
    setLoading(true)
    if (!follow) setProgress({ index, count: 0, bytes: 0 })
    try {
      const filters = JSON.parse(boundQuery)
      const read = (positions: Positions | undefined, limit: number) => request<Page>('/logs/query', 'POST', {
        ...filters, positions, limit, follow,
      }, controller.signal)
      let page = await read(cursors[index], query.limit)
      if (controller.signal.aborted) return false
      const positions = cursors.slice(0, index + 1)
      if (!follow && page.starts) positions[index] = { ...positions[index], ...page.starts }
      // A machine's scan budget can end long before a page of matches.
      // Keep the original page start for Back and advance only the read cursor.
      while (!follow && page.more && page.positions && page.entries.length < query.limit) {
        setProgress({ index, count: page.entries.length, bytes: page.scannedBytes || 0, until: page.scannedUntil })
        if (page.scanLimited) await new Promise(resolve => window.setTimeout(resolve, 100))
        if (controller.signal.aborted) return false
        const next = await read(page.positions, query.limit - page.entries.length)
        if (controller.signal.aborted) return false
        page = {
          ...next, entries: [...page.entries, ...next.entries], gap: page.gap || next.gap,
          missing: next.missing || page.missing,
          scannedBytes: (page.scannedBytes || 0) + (next.scannedBytes || 0),
          scannedUntil: next.scannedUntil || page.scannedUntil,
        }
      }
      if (!follow && current && index > current.index && !page.entries.length) {
        // More indicates unread bytes. The remaining range may contain no matches.
        setSelection({ ...current, page: { ...current.page, more: !!page.missing?.length,
          gap: current.page.gap || page.gap, missing: page.missing || current.page.missing } })
        if (!page.missing?.length) setNotice('已到最后一页')
        return false
      }
      if (page.more && page.positions) positions[index + 1] = page.positions
      if (follow) {
        const state = followState.current
        state.position = page.positions
        state.count += page.entries.length
        if (page.entries.length) {
          state.rows = [...state.rows, ...page.entries]
            .sort((a, b) => Date.parse(a.time) - Date.parse(b.time)).slice(-query.limit)
        }
        page.entries = state.rows
      }
      setSelection({ key, query: boundQuery, index, cursors: positions, page })
      return !!page.more
    } catch (e) {
      if (!controller.signal.aborted) setError(message(e))
      return false
    } finally {
      if (pending.current === controller) {
        pending.current = undefined
        setProgress(undefined)
        setLoading(false)
      }
    }
  }

  function start() {
    if (!query) return Promise.resolve(false)
    const since = minutes ? new Date(Date.now() - minutes * 60000).toISOString() : undefined
    const state = followState.current
    return load(JSON.stringify({ ...query, since: query.since || since }), 0,
      follow && state.position ? [state.position] : [])
  }

  useEffect(() => {
    setLoading(false)
    setProgress(undefined)
    setNotice('')
    setError('')
    setSelection(undefined)
    setStatsFor('')
    if (followState.current.key !== key) followState.current = { key, count: 0, rows: [] }
  }, [key])

  // A temporarily offline machine retains its selection and cursor. Resume
  // following from that cursor, but never refresh pinned history implicitly.
  useEffect(() => {
    if (!online || !query) return
    let closed = false
    let timer: number | undefined
    async function run() {
      const more = (!follow || !document.hidden) && await start()
      if (follow && query && !closed) timer = window.setTimeout(run, more ? 1000 : 5000)
    }
    if (follow || !current) void run()
    return () => {
      closed = true
      window.clearTimeout(timer)
      pending.current?.abort()
      pending.current = undefined
      setProgress(undefined)
      setLoading(false)
    }
  }, [key, online])

  const entries = current?.page.entries
  const data = useMemo(() => entries?.map((entry, rowId) => ({ ...entry, rowId })), [entries])
  return {
    key,
    ready: !!current,
    loading,
    progress,
    notice,
    stop() {
      pending.current?.abort()
      setNotice('已停止查询')
    },
    error,
    data,
    index: current?.index || 0,
    gap: current?.page.gap,
    scannedUntil: progress ? progress.until : current?.page.scannedUntil,
    scannedBytes: progress ? progress.bytes : current?.page.scannedBytes,
    missing: current?.page.missing,
    stats: statsQuery ? statistics.data?.stats : undefined,
    statsLoading: !!statsQuery && (statistics.loading || statistics.refreshing),
    statsError: statsQuery ? statistics.error : '',
    summarize() {
      if (!current || follow) return
      if (statsQuery) statistics.reload()
      else setStatsFor(current.query)
    },
    more: !!current?.page.more,
    added: follow ? followState.current.count : 0,
    start,
    jumpToLatest: () => setRestart((value) => value + 1),
    turn(index: number) {
      if (current && (index === 0 || current.cursors[index]) && !loading) {
        void load(current.query, index, current.cursors)
      }
    },
  }
}
