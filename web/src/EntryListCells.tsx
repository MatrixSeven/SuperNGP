import type { ReactNode } from 'react'
import { fmt } from './api'
import type { Cert, HostReport, Site, Upstream } from './models'
import { routeURL } from './router'
import { reportMinutes, type ReportRange } from './report-windows'
import { certificateDates, certificateHealth, routeFlags } from './service-health'
import { RowMenu } from './ui'

type Traffic = Pick<HostReport, 'firstSample' | 'incomplete' | 'requests' | 'errors4xx' | 'errors5xx'>

export function entryServiceName(site: Site) {
  const imported = /^[^·]+ · (?:\d+ · )?(.+?)(?: · \d+)?$/.exec(site.name)
  const domainList = imported?.[1].split(',').every((name) => /^(?:\*\.)?[\w-]+(?:\.[\w-]+)+$/.test(name.trim()))
  return domainList && site.domains[0] ? site.domains[0] : site.name
}

export function trafficSeverity(report?: Traffic) {
  if (!report?.requests) return 'neutral'
  if (report.errors5xx || (report.errors4xx + report.errors5xx) / report.requests >= 0.05) return 'bad'
  return report.errors4xx ? 'warn' : 'neutral'
}

export function entryLogURL(range: ReportRange, site: Site, domain?: string, node?: string, fiveXX = false) {
  return routeURL('logs', { minutes: reportMinutes[range], service: site.id, host: domain, node, status: fiveXX ? '5xx' : undefined })
}

export function EntryTraffic({ report, errorsURL }: { report?: Traffic; errorsURL: string }) {
  if (!report?.requests) return <span className="entry-list-secondary">{report?.firstSample ? report.incomplete ? '采样不完整' : '无流量' : '暂无采样'}</span>
  const rate = (report.errors4xx + report.errors5xx) * 100 / report.requests
  const tone = trafficSeverity(report)
  const label = fmt(rate, 2) + '%' + (report.errors5xx ? ' · 5xx ' + fmt(report.errors5xx) : '')
  const style = 'entry-list-signal ' + tone
  return <div className="entry-list-stack">
    <strong className="mono">{fmt(report.requests)} req</strong>
    {report.errors5xx
      ? <a className={style} href={errorsURL} title="查看 5xx 日志">{label}</a>
      : <span className={style} title="4xx 与 5xx 的总错误率">{label}</span>}
  </div>
}

export function EntryCertificate({ site, cert, inspect }: { site: Site; cert?: Cert; inspect: (id: string) => void }) {
  const health = certificateHealth(site, cert)
  const label = health.label.replace(/^剩余 /, health.tone === 'good' ? '' : '剩 ')
  const style = 'entry-list-signal ' + (health.tone === 'good' ? 'neutral' : health.tone)
  return cert
    ? <button type="button" className={style} title={certificateDates(cert)} aria-label={'查看证书 · ' + label}
      onClick={() => inspect(cert.id)}>{label}</button>
    : <span className={style}>{label}</span>
}

export const primaryRoute = (site: Site) => site.routes.find((route) => route.path === '/' && route.match !== 'exact') || site.routes[0]

export function EntryRoute({ site, groups, node, compact = false }: { site: Site; groups: Upstream[]; node?: string; compact?: boolean }) {
  const route = primaryRoute(site)
  const upstream = groups.find((item) => item.id === route?.upstreamId)
  const paths = route?.staticPaths || {}
  const target = route?.type === 'static'
    ? (node && paths[node]) || route.staticPath || Object.values(paths)[0] || '本地静态目录'
    : upstream?.name || route?.target || (site.routeKinds?.includes('static') ? '本地静态目录' : site.routeKinds?.includes('proxy') ? '自定义反代' : '—')
  const flags = route ? routeFlags(route) : site.routeKinds?.includes('static') ? ['静态'] : []
  const label = (compact || !route ? '' : route.path + ' → ') + target
  return <div className={'entry-list-inline ' + (compact ? 'entry-list-secondary' : 'entry-list-route')}>
    {upstream
      ? <a className="entry-list-clip" href={routeURL('upstreams', { upstream: upstream.id, q: upstream.name })} title={label}>{label}</a>
      : <span className="entry-list-clip" title={label}>{label}</span>}
    {!compact && flags.length > 0 && <small className="entry-list-mini">{flags.join(' · ')}</small>}
    {!compact && site.routes.length > 1 && <small className="entry-list-mini">+{site.routes.length - 1}</small>}
  </div>
}

export function EntryProtocol({ site, compact = false }: { site: Site; compact?: boolean }) {
  const lead = site.httpsPort ? 'HTTPS ' + site.httpsPort : site.httpPort ? (compact ? 'HTTP ' : '仅 HTTP ') + site.httpPort : '未配置监听'
  const rest = [
    site.httpsPort && site.httpPort ? (site.redirectHttps ? site.httpPort + '→' + site.httpsPort : 'HTTP ' + site.httpPort) : '',
    site.httpsPort && site.http2 ? 'H2' : '',
    listenerStack(site),
  ].filter(Boolean)
  if (!compact) return <span className="entry-list-secondary" title={[lead, ...rest].join(' · ')}>{[lead, ...rest].join(' · ')}</span>
  return <div className="entry-list-stack">
    <span>{lead}</span>
    {rest.length > 0 && <span className="entry-list-secondary" title={rest.join(' · ')}>{rest.join(' · ')}</span>}
  </div>
}

export function listenerStack(site: Site) {
  const http = !!(site.httpPort && (site.httpIpv6 ?? site.ipv6))
  const https = !!(site.httpsPort && site.ipv6)
  if (!http && !https) return ''
  if (!site.httpPort || !site.httpsPort || http && https) return '双栈'
  return http ? 'HTTP 双栈' : 'HTTPS 双栈'
}

export function EntryMachines({ machines, inspect, fallback }: {
  machines: { id: string; name: string; status: string }[]
  inspect: (id: string) => void
  fallback: ReactNode
}) {
  const [first, ...rest] = machines
  if (!first) return <span className="entry-list-secondary">{fallback}</span>
  const tone = first.status === 'online' ? 'good' : first.status === 'offline' ? 'bad' : 'warn'
  return <div className="entry-list-inline" title={machines.map((machine) => machine.name).join('、')}>
    <button type="button" className={'entry-list-machine ' + tone} onClick={() => inspect(first.id)}>
      <i className={'status-pin ' + tone} />
      <span className="entry-list-clip">{first.name}</span>
    </button>
    {rest.length > 0 && <RowMenu triggerLabel={'+' + rest.length}
      items={rest.map((machine) => ({ label: machine.name, run: () => inspect(machine.id) }))} />}
  </div>
}
