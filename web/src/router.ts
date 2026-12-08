import { useMemo, useSyncExternalStore } from 'react'

type Params = Record<string, string | number | undefined>

const aliases: Record<string, { page: string; tab?: string }> = {
  upstreams: { page: 'services', tab: 'upstreams' },
  migrations: { page: 'nodes', tab: 'migrations' },
  releases: { page: 'nodes', tab: 'releases' },
  'ssl-monitors': { page: 'certificates', tab: 'monitors' },
  settings: { page: 'alerts' },
}

function read(hash: string) {
  const [id, query] = hash.slice(1).split('?', 2)
  const params = new URLSearchParams(query)
  const alias = aliases[id]
  if (alias?.tab && !params.has('tab')) params.set('tab', alias.tab)
  return { page: alias?.page || id || 'overview', params }
}

export function routeURL(page: string, params?: Params | URLSearchParams) {
  const query = params instanceof URLSearchParams ? params.toString()
    : new URLSearchParams(Object.entries(params || {}).filter(([, value]) => value !== undefined && value !== '')
      .map(([key, value]) => [key, String(value)])).toString()
  return '#' + page + (query ? '?' + query : '')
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
