import { useCallback, useEffect, useState } from 'react'
import type { Site } from './models'

export class ApiError extends Error {
  constructor(
    public status: number,
    message: string,
  ) {
    super(message)
  }
}

const validators = new Map<string, { tag: string; data: unknown }>()
let sessionGeneration = 0

function resetValidators() {
  validators.clear()
  sessionGeneration++
}

// Older snapshots and custom ingress drafts can omit the ordinary routes.
function normalizeRoutes(site?: Site) {
  if (site) site.routes ??= []
}

export async function request<T>(
  path: string,
  method = 'GET',
  body?: unknown,
  signal?: AbortSignal,
): Promise<T> {
  const signIn = path === '/login' || path === '/auth/passkey/login/finish' || path.startsWith('/auth/wechat/finish?')
  if (signIn || path === '/logout') resetValidators()
  const generation = sessionGeneration
  const previous = method === 'GET' ? validators.get(path) : undefined
  const multipart = body instanceof FormData
  const headers = new Headers()
  if (body !== undefined && !multipart) headers.set('Content-Type', 'application/json')
  if (previous) headers.set('If-None-Match', previous.tag)
  const response = await fetch('/api' + path, {
    method,
    signal,
    credentials: 'same-origin',
    headers,
    body: body === undefined ? undefined : multipart ? body : JSON.stringify(body),
  })
  if (response.status === 304 && previous && generation === sessionGeneration) return previous.data as T
  const raw = await response.text()
  let result
  try {
    result = raw ? JSON.parse(raw) : null
  } catch {
    throw new ApiError(response.status, 'Master 返回了无法读取的响应（HTTP ' + response.status + '）')
  }
  if (!response.ok) {
    if (response.status === 401 && generation === sessionGeneration) {
      resetValidators()
      if (!signIn && path !== '/session') window.dispatchEvent(new Event('session-ended'))
    }
    throw new ApiError(response.status, result?.error || response.statusText)
  }
  if (/^\/services(?:\?|$)/.test(path) && Array.isArray(result)) {
    result.forEach(normalizeRoutes)
  } else if (/^\/services\/[^/?]+\/deployments(?:\?|$)/.test(path)) {
    for (const row of result?.deployments || []) {
      normalizeRoutes(row.appliedSite)
      normalizeRoutes(row.desiredSite)
    }
  } else if (/^\/services(?:\/[^/?]+)?$/.test(path) && result?.domains) {
    normalizeRoutes(result)
  }
  if (method === 'GET' && generation === sessionGeneration && !signal?.aborted) {
    const tag = response.headers.get('ETag')
    if (tag && response.headers.get('Cache-Control') === 'private, no-store') {
      validators.delete(path)
      validators.set(path, { tag, data: result })
      if (validators.size > 64) {
        const oldest = validators.keys().next().value
        if (oldest !== undefined) validators.delete(oldest)
      }
    } else {
      validators.delete(path)
    }
  }
  if (method !== 'GET' && path !== '/upstreams/probe' && /^(?:\/(?:services|upstreams|streams|geo-rules|access-policies|blacklist|log-policy|publish)(?:\/|$)|\/nodes\/[^/]+\/(?:publish|rollback|reapply)$)/.test(path)) {
    window.dispatchEvent(new Event('publication-changed'))
  }
  return result as T
}

export function useResource<T>(
  loader: (signal: AbortSignal) => Promise<T>,
  dependencies: readonly unknown[],
  interval = 0,
) {
  const [data, setData] = useState<T>()
  const [error, setError] = useState('')
  const [loading, setLoading] = useState(true)
  const [refreshing, setRefreshing] = useState(false)
  const [updatedAt, setUpdatedAt] = useState<number>()
  const [version, setVersion] = useState(0)
  const reload = useCallback(() => setVersion((v) => v + 1), [])
  const reset = () => {
    setData(undefined)
    setError('')
    setLoading(true)
    setUpdatedAt(undefined)
  }
  useEffect(reset, dependencies)
  useEffect(() => {
    const controller = new AbortController()
    let busy = false
    async function run() {
      if (busy) return
      busy = true
      setRefreshing(true)
      try {
        const result = await loader(controller.signal)
        if (!controller.signal.aborted) {
          setData(result)
          setUpdatedAt(Date.now())
          setError('')
        }
      } catch (e) {
        if (!controller.signal.aborted) setError(message(e))
      } finally {
        busy = false
        if (!controller.signal.aborted) {
          setLoading(false)
          setRefreshing(false)
        }
      }
    }
    void run()
    const timer = interval
      ? window.setInterval(() => {
          if (!document.hidden) void run()
        }, interval)
      : undefined
    return () => {
      controller.abort()
      window.clearInterval(timer)
    }
  }, [...dependencies, interval, version])
  return { data, setData, error, loading, refreshing: !loading && refreshing, updatedAt, reload,
    invalidate() { reset(); reload() },
  }
}

export const message = (e: unknown) => (e instanceof Error ? e.message : String(e))
export const ident = (id: string) => encodeURIComponent(id)
export function time(value?: string | number) {
  if (!value || String(value).startsWith('0001-')) return '—'
  const date = new Date(typeof value === 'number' && value < 1e12 ? value * 1000 : value)
  return Number.isNaN(date.getTime()) ? '—' : date.toLocaleString('zh-CN', { hour12: false })
}
export function ago(value?: string) {
  const stamp = Date.parse(value || '')
  if (!Number.isFinite(stamp) || stamp <= 0) return '—'
  const seconds = Math.max(0, Math.floor((Date.now() - stamp) / 1000))
  if (seconds < 5) return '刚刚'
  if (seconds < 60) return seconds + ' 秒前'
  if (seconds < 3600) return Math.floor(seconds / 60) + ' 分钟前'
  if (seconds < 86400) return Math.floor(seconds / 3600) + ' 小时前'
  return Math.floor(seconds / 86400) + ' 天前'
}
export const fmt = (value?: number | null, digits = 0) =>
  value == null || !Number.isFinite(value)
    ? '—'
    : value.toLocaleString('zh-CN', { maximumFractionDigits: digits })
