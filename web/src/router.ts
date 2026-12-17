import { useMemo, useSyncExternalStore } from 'react'

type Params = Record<string, string | number | undefined>

const aliases: Record<string, { page: string; tab?: string }> = {
  migrations: { page: 'nodes', tab: 'migrations' },
  releases: { page: 'nodes', tab: 'releases' },
  'ssl-monitors': { page: 'certificates', tab: 'monitors' },
  settings: { page: 'alerts' },
  blocklist: { page: 'security', tab: 'blacklist' },
  geoip: { page: 'alerts', tab: 'settings' },
  system: { page: 'alerts', tab: 'settings' },
  '/monitors': { page: 'monitors' },
}

function read(hash: string) {
  const [id, query] = hash.slice(1).split('?', 2)
  const params = new URLSearchParams(query)
  const alias = aliases[id]
  let page = alias?.page || id || 'overview'
  if (alias?.tab) params.set('tab', alias.tab)
  if (id === 'geoip') params.set('section', 'logs')
  const tab = params.get('tab')
  if (page === 'security' && tab === 'blacklist') {
    if (params.get('blacklistTab') === 'auto') params.set('tab', 'auto')
    if (params.get('blacklistTab') === 'audit') params.set('tab', 'events')
  }
  if (page === 'services') {
    if (tab === 'access') { page = 'security'; params.set('tab', 'policies') }
    else if (tab === 'publish') page = 'nodes'
    else if (tab === 'domains' || tab === 'upstreams') { page = tab; params.delete('tab') }
    else if (tab === 'sites') params.delete('tab')
  }
  if (page === 'overview/service' || (page === 'services' && params.has('site'))) {
    const site = params.get('site') || ''
    const detail = params.get('serviceTab')
    page = params.has('host') ? 'domains/detail' : 'services/detail'
    if (page === 'services/detail') {
      params.set('id', site)
      params.delete('site')
      if (detail === 'edit') params.set('edit', '1')
      if (detail) params.set('tab', detail === 'edit' ? 'routing' : detail === 'routes' ? 'security' : detail)
    }
    params.delete('serviceTab')
    if (!params.has('from')) params.set('from', id === 'overview/service' ? '#overview' : '#services')
  }
  if (page === 'domains') {
    page = 'services'
    params.set('view', 'domains')
  }
  if (page === 'services' && params.get('view') === 'domains') {
    if (!params.has('q') && params.has('domain')) params.set('q', params.get('domain')!)
    if (!params.has('state') && params.has('mode')) params.set('state', params.get('mode')!)
    params.delete('domain')
    params.delete('mode')
  }
  if ((page === 'nodes' && params.has('focus')) || page === 'overview/node') {
    const node = params.get(page === 'overview/node' ? 'node' : 'focus') || ''
    params.set('id', node)
    if (params.has('nodeTab')) params.set('tab', params.get('nodeTab')!)
    else params.delete('tab')
    if (!params.has('from')) params.set('from', page === 'overview/node' ? '#overview' : '#nodes')
    page = 'nodes/detail'
    params.delete('focus')
    params.delete('node')
    params.delete('nodeTab')
  }
  return { page, params }
}

export function normalizeRoute() {
  if (!location.hash) return
  const { page, params } = read(location.hash)
  const canonical = routeURL(page, params)
  if (canonical !== location.hash) history.replaceState(history.state, '', canonical)
}

export function returnURL(from: string | null | undefined, fallback: string) {
  if (!from || !/^#(?:\/monitors|[a-z-]+(?:\/[a-z-]+)?)(?:\?|$)/.test(from)) return fallback
  const { page, params } = read(from)
  return routeURL(page, params)
}

export function routeURL(page: string, params?: Params | URLSearchParams) {
  const query = params instanceof URLSearchParams ? params.toString()
    : new URLSearchParams(Object.entries(params || {}).filter(([, value]) => value !== undefined && value !== '')
      .map(([key, value]) => [key, String(value)])).toString()
  return '#' + (page === 'monitors' ? '/monitors' : page) + (query ? '?' + query : '')
}

export function navigate(page: string, params?: Params | URLSearchParams, replace = false) {
  const next = routeURL(page, params)
  if (location.hash === next) return
  if (replace) {
    history.replaceState(null, '', next)
    window.dispatchEvent(new Event('hashchange'))
  } else location.hash = next
}

function subscribe(notify: () => void) {
  window.addEventListener('hashchange', notify)
  return () => window.removeEventListener('hashchange', notify)
}

export function useHashRoute() {
  const hash = useSyncExternalStore(subscribe, () => location.hash)
  return useMemo(() => {
    const { page, params } = read(hash)
    return {
      page, params, navigate,
      setParams(patch: Params, options?: { replace?: boolean }) {
        const current = read(location.hash)
        if (current.page !== page) return
        for (const [key, value] of Object.entries(patch)) {
          if (value === undefined || value === '') current.params.delete(key)
          else current.params.set(key, String(value))
        }
        navigate(page, current.params, options?.replace)
      },
    }
  }, [hash])
}

export const useHashParams = () => useHashRoute().params
