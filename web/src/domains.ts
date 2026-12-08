import { getDomain } from 'tldts'
import type { Site } from './models'

export function rootDomain(domain: string) {
  const host = domain.replace(/^\*\./, '')
  return getDomain(host, { allowPrivateDomains: true }) || host
}

export const hostReportKey = (siteId: string, domain: string) => siteId + '|' + domain

export type RouteKindFilter = 'all' | 'static' | 'proxy'

export function matchesRouteKind(site: Site, kind: RouteKindFilter) {
  if (kind === 'all') return true
  return site.routeKinds?.includes(kind) ?? site.routes.some((route) => (route.type === 'static') === (kind === 'static'))
}

export function domainEnabled(site: Pick<Site, 'enabled' | 'disabledDomains'>, domain: string) {
  return site.enabled && !site.disabledDomains?.includes(domain)
}

export function domainEntries(sites: Site[]) {
  return sites.flatMap((site) => [...new Set(site.domains)].map((domain) => ({
    id: hostReportKey(site.id, domain),
    site,
    domain,
    root: rootDomain(domain),
  })))
}

export function domainURL(site: Site, domain: string) {
  if (!domainEnabled(site, domain) || !/^[a-z\d.-]+$/i.test(domain)) return
  const port = site.httpsPort || site.httpPort
  if (!port) return
  const secure = !!site.httpsPort
  return (secure ? 'https://' : 'http://') + domain + (port === (secure ? 443 : 80) ? '' : ':' + port) + '/'
}
