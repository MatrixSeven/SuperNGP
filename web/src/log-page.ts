import { useEffect, useRef, useState } from 'react'
import { message, request } from './api'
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
  more?: boolean
  gap?: boolean
  scanLimited?: boolean
  scannedUntil?: string
  scannedBytes?: number
  earliest?: string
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
  stats?: LogStats
}

export function useLogPages(query: LogQuery | undefined, minutes?: number, follow = false) {
  const key = JSON.stringify([query, minutes, follow])
  const pending = useRef<AbortController>()
  const followState = useRef<{ key: string; position?: Positions; count: number; rows: LogRow[] }>({ key, count: 0, rows: [] })
  const [selection, setSelection] = useState<Selection>()
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const current = selection?.key === key ? selection : undefined

  async function load(boundQuery: string, index: number, cursors: Positions[], existingStats?: LogStats) {
    if (!query) return
    pending.current?.abort()
    const controller = new AbortController()
    pending.current = controller
    setError('')
    setLoading(true)
    try {
      let start = cursors[index]
      let page: Page
      let initial: LogStats | undefined
      let scannedBytes = 0
      const read = (cursor?: Positions, wantStats = false) => request<Page>('/logs/query', 'POST', {
        ...JSON.parse(boundQuery), positions: cursor, stats: wantStats, follow,
      }, controller.signal)
      for (let scan = 0; ; scan++) {
        page = await read(start, !start && index === 0 && !follow)
        if (controller.signal.aborted) return
        initial ||= page.stats
        scannedBytes += page.scannedBytes || 0
        const next = page.more ? page.positions : undefined
        // Each automated request retains the Worker read budget. Keep the
        // browser responsive even when the requested rows are very sparse.
        if (follow || page.entries.length || page.partial || !page.scanLimited || !next || scan === 2) break
        start = next
      }
      const positions = cursors.slice(0, index + 1)
      if (start) positions[index] = start
      const next = page.more ? page.positions : undefined
      if (next) positions[index + 1] = next
      if (follow) {
        const state = followState.current
        state.position = page.positions
        state.count += page.entries.length
        state.rows = [...state.rows, ...page.entries].slice(-(query.limit))
        page.entries = state.rows
      }
      setSelection({ key, query: boundQuery, index, cursors: positions,
        page: { ...page, scannedBytes }, stats: initial || existingStats })
    } catch (e) {
      if (!controller.signal.aborted) setError(message(e))
    } finally {
      if (pending.current === controller) {
        pending.current = undefined
        setLoading(false)
      }
    }
  }

  function start() {
    if (!query) return Promise.resolve()
    const since = minutes ? new Date(Date.now() - minutes * 60000).toISOString() : undefined
    const state = followState.current
    return load(JSON.stringify({ ...query, since: query.since || since }), 0,
      follow && state.position ? [state.position] : [])
  }

  useEffect(() => {
    setLoading(false)
    setError('')
    if (followState.current.key !== key) followState.current = { key, count: 0, rows: [] }
    let closed = false
    let timer: number | undefined
    async function run() {
      if (!follow || !document.hidden) await start()
      if (follow && query && !closed) timer = window.setTimeout(run, 5000)
    }
    void run()
    return () => {
      closed = true
      window.clearTimeout(timer)
      pending.current?.abort()
      pending.current = undefined
    }
  }, [key])

  return {
    loading: loading || !!(query && !current && !error),
    error,
    data: (current || selection)?.page.entries.map((entry, rowId) => ({ ...entry, rowId })),
    index: current?.index || 0,
    gap: current?.page.gap,
    scanLimited: current?.page.scanLimited,
    scannedUntil: current?.page.scannedUntil,
    scannedBytes: current?.page.scannedBytes,
    earliest: current?.page.earliest,
    missing: current?.page.missing,
    stats: current?.stats,
    more: !!current?.page.more,
    added: follow ? followState.current.count : 0,
    start,
    turn(index: number) {
      if (current && (index === 0 || current.cursors[index]) && !loading) {
        void load(current.query, index, current.cursors, current.stats)
      }
    },
  }
}
