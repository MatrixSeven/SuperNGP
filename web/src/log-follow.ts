import { useEffect, useRef, useState } from 'react'
import { message, request } from './api'
import type { LogRow } from './models'

type DisplayRow = LogRow & { rowId: number }

interface LogPage {
  entries: LogRow[]
  cursor?: string
  more?: boolean
  gap?: boolean
}

interface LogCheckpoint {
  key: string
  cursor: string
  rows?: DisplayRow[]
  gap: boolean
  nextRowId: number
}

export function useLogRows(
  path: string,
  filters: string,
  minutes: number,
  limit: number,
  online: boolean,
  follow: boolean,
) {
  const key = JSON.stringify([path, filters, minutes, limit])
  const checkpoint = useRef<LogCheckpoint>()
  const [refresh, setRefresh] = useState(0)
  const [view, setView] = useState<{
    key: string
    loading: boolean
    error: string
    data?: DisplayRow[]
    gap?: boolean
  }>({ key, loading: true, error: '' })

  useEffect(() => {
    if (checkpoint.current?.key !== key) {
      checkpoint.current = { key, cursor: '', nextRowId: 0, gap: false }
    }
    const log = checkpoint.current
    const update = (loading: boolean, error = '') =>
      setView({ key, loading, error, data: log.rows, gap: log.gap })
    if (!path || !online) {
      update(false)
      return
    }

    const controller = new AbortController()
    const { signal } = controller
    let timer: number | undefined
    async function pull() {
      update(true)
      const query = new URLSearchParams(filters)
      if (!query.has('since')) query.set('since', new Date(Date.now() - minutes * 60000).toISOString())
      query.set('limit', String(limit))
      let delay = 5000
      try {
        if (follow) {
          const initial = !log.cursor
          const page = await request<LogPage>(
            path + '/follow?' + query,
            'POST',
            { cursor: log.cursor },
            signal,
          )
          if (signal.aborted) return
          if (initial || page.entries.length) {
            const added = page.entries.map((entry) => ({ ...entry, rowId: log.nextRowId++ }))
            log.rows = [...(initial ? [] : log.rows || []), ...added].slice(-limit)
          }
          log.cursor = page.cursor || log.cursor
          log.gap ||= !!page.gap
          if (page.more) delay = 1000
        } else {
          const rows = await request<LogRow[]>(path + '?' + query, 'GET', undefined, signal)
          if (signal.aborted) return
          log.rows = rows.map((entry) => ({ ...entry, rowId: log.nextRowId++ }))
          log.cursor = ''
          log.gap = false
        }
        update(false)
      } catch (e) {
        if (!signal.aborted) update(false, message(e))
      } finally {
        if (follow && !signal.aborted) schedule(delay)
      }
    }
    function schedule(delay: number) {
      timer = window.setTimeout(() => {
        if (document.hidden) schedule(5000)
        else void pull()
      }, delay)
    }

    void pull()
    return () => {
      controller.abort()
      window.clearTimeout(timer)
    }
  }, [key, online, follow, refresh])

  const current = view.key === key ? view : { key, loading: true, error: '' }
  return { ...current, reload: () => setRefresh((value) => value + 1) }
}
export function serviceLogsLink(siteId: string, nodeId?: string, errorsOnly = false, minutes?: number) {
  const query = new URLSearchParams({ scope: 'service:' + siteId })
  if (nodeId) query.set('node', nodeId)
  if (errorsOnly) query.set('status', '5xx')
  if (minutes) query.set('minutes', String(minutes))
  return '#logs?' + query
}
