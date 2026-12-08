import { useEffect, useRef, useState } from 'react'
import { message, request } from './api'
import type { LogRow } from './models'

interface Page {
  entries: LogRow[]
  pageStart?: string
  cursor?: string
  gap?: boolean
  scanLimited?: boolean
}

interface Selection {
  key: string
  query: string
  index: number
  cursors: string[]
  page: Page
}

export function useLogPages(path: string, key: string, online: boolean) {
  const pending = useRef<AbortController>()
  const [selection, setSelection] = useState<Selection>()
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const current = selection?.key === key ? selection : undefined

  useEffect(() => {
    setLoading(false)
    setError('')
    return () => {
      pending.current?.abort()
      pending.current = undefined
    }
  }, [path, key, online])

  async function load(query: string, index: number, cursors: string[]) {
    if (!path || !online) return
    pending.current?.abort()
    const controller = new AbortController()
    pending.current = controller
    setError('')
    setLoading(true)
    try {
      const page = await request<Page>(path + '/page?' + query, 'POST', { cursor: cursors[index] || '' }, controller.signal)
      if (controller.signal.aborted) return
      const positions = cursors.slice(0, index + 1)
      if (page.pageStart) positions[index] = page.pageStart
      if (page.cursor) positions[index + 1] = page.cursor
      setSelection({ key, query, index, cursors: positions, page })
    } catch (e) {
      if (!controller.signal.aborted) setError(message(e))
    } finally {
      if (pending.current === controller) {
        pending.current = undefined
        setLoading(false)
      }
    }
  }

  return {
    loading, error,
    data: current?.page.entries.map((entry, rowId) => ({ ...entry, rowId })),
    index: current?.index || 0,
    gap: current?.page.gap,
    scanLimited: current?.page.scanLimited,
    more: !!current?.page.cursor,
    start(query: string) {
      setSelection(undefined)
      void load(query, 0, [])
    },
    turn(index: number) {
      if (current && current.cursors[index] && !loading) {
        void load(current.query, index, current.cursors)
      }
    },
  }
}
