import { useEffect, useState } from 'react'
import { Button, Message, Switch } from '@arco-design/web-react'
import { IconCodeBlock, IconEdit } from '@arco-design/web-react/icon'
import { fmt, ident, request } from './api'
import { domainEnabled, domainEntries, domainURL, hostReportKey, matchesRouteKind } from './domains'
import type { RouteKindFilter } from './domains'
import type { Cert, HostReport, NodeRow, Site, Upstream } from './models'
import { certificateHealth, deploymentState, siteStatus } from './service-health'
import { useDeploymentSummaries } from './ServiceDeployments'
import { publicationAction, sitePublication, type PublicationPlan } from './Publishing'
import { Chip, DomainActions, Field, FilterBar, FormDialog, Grid, LinkButton, Panel, RowMenu, Segments } from './ui'

import { routeURL, useHashRoute } from './router'
const pageSize = 20
type Mode = 'all' | 'issues' | 'expiring' | 'http'

function AddDomain({ sites, close, create, saved }: {
  sites: Site[]
  close: () => void
  create: (domain: string) => void
  saved: (site: Site, domain: string) => void
}) {
  const [domain, setDomain] = useState('')
  const [mode, setMode] = useState<'append' | 'new'>(sites.length ? 'append' : 'new')
  const [site, setSite] = useState(sites[0]?.id || '')
  return <FormDialog title="快速添加域名" close={close} ok={mode === 'new' ? '继续新建服务' : '追加到服务草稿'}
    submit={async () => {
      const name = domain.toLowerCase().trim()
      if (!/^(?:\*\.)?(?:[a-z0-9](?:[a-z0-9-]*[a-z0-9])?\.)+[a-z0-9](?:[a-z0-9-]*[a-z0-9])?$/.test(name))
        throw Error('请输入一个域名，例如 app.example.com')
      if (mode === 'new') { create(name); close(); return }
      const latest = await request<Site>('/services/' + ident(site))
      if (latest.domains.includes(name)) throw Error('此域名已在所选服务中')
      const updated = await request<Site>('/services/' + ident(site), 'PUT', { ...latest, domains: [...latest.domains, name] })
      Message.success('域名已追加到服务草稿')
      saved(updated, name)
      close()
    }}>
    <Field label="域名"><input required value={domain} onChange={(e) => setDomain(e.target.value)} placeholder="app.example.com" /></Field>
    <Segments value={mode} onChange={setMode} items={sites.length
      ? [['append', '追加到已有服务'], ['new', '新建独立服务']]
      : [['new', '新建独立服务']]} />
    {mode === 'append' && <Field label="所属服务"><select value={site} onChange={(e) => setSite(e.target.value)}>
      {sites.map((row) => <option key={row.id} value={row.id}>{row.name}</option>)}
    </select></Field>}
  </FormDialog>
}

export default function DomainEntries({ sites, nodes, upstreams, reports, certs, edit, inspect, inspectNode, create, saved, publication, publish, open, loading, range }: {
  sites: Site[]
  nodes: NodeRow[]
  upstreams: Upstream[]
  reports: HostReport[]
  certs: Map<string, Cert>
  edit: (site: Site) => void
  inspectNode: (id: string) => void
  publication: PublicationPlan[]
  publish: (site: Site, nodeIds?: string[]) => void
  open: (site: Site, host: string, added?: boolean) => void
  loading: boolean
  range: '1h' | '24h'
  inspect: (id: string) => void
  create: (domain: string) => void
  saved: () => void
}) {
  const { params, setParams } = useHashRoute()
  const root = params.get('root') || '', search = params.get('domain') || '', worker = params.get('worker') || ''
  const mode = (params.get('mode') || 'all') as Mode
  const kind = (params.get('kind') || 'all') as RouteKindFilter
  const [page, setPage] = useState(0)
  const [adding, setAdding] = useState(false)
  const [confirm, setConfirm] = useState<{ site: Site; domain: string; enabled: boolean }>()
  useEffect(() => setPage(0), [root, search, worker, mode, kind])
  const entries = domainEntries(sites)
  const rootCounts = new Map<string, number>()
  for (const entry of entries) rootCounts.set(entry.root, (rootCounts.get(entry.root) || 0) + 1)
  const roots = [...rootCounts].sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0]))
  const reportMap = new Map(reports.map((report) => [hostReportKey(report.siteId, report.host), report]))
  const siteNodes = (site: Site) => nodes.filter((node) => site.nodeIds?.includes(node.id))
  const matching = entries.filter(({ site, domain, root: zone }) => {
    const cert = certificateHealth(site, certs.get(site.certificateId || ''))
    const expires = Date.parse(certs.get(site.certificateId || '')?.expiresAt || '')
    const status = siteStatus(site, siteNodes(site))
    if (root && root !== zone) return false
    if (worker && !site.nodeIds?.includes(worker)) return false
    if (!matchesRouteKind(site, kind)) return false
    if (!domain.toLowerCase().includes(search.trim().toLowerCase())) return false
    if (mode === 'http') return !site.httpsPort
    if (mode === 'expiring') return expires > Date.now() && expires <= Date.now() + 30 * 86400000
    if (mode === 'issues') return sitePublication(publication, site).length > 0 || status.tone === 'bad' || status.tone === 'warn' || cert.tone === 'bad' ||
      cert.tone === 'warn' || !!reportMap.get(hostReportKey(site.id, domain))?.errors5xx
    return true
  })
  const lastPage = Math.max(0, Math.ceil(matching.length / pageSize) - 1)
  const active = Math.min(page, lastPage)
  const rows = matching.slice(active * pageSize, (active + 1) * pageSize)
  const { data, reload, error } = useDeploymentSummaries(rows.map((row) => row.site.id))
  const available = (site: Site) => sitePublication(publication, site, data?.get(site.id)?.map((row) => row.nodeId))
  const applied = (site: Site, domain: string) => data?.get(site.id)
    ?.filter((row) => row.appliedPresent && row.appliedSite?.domains.includes(domain) && domainEnabled(row.appliedSite, domain)) || []

  return <>
    <Panel title="域名入口" tools={<Button type="primary" onClick={() => setAdding(true)}>快速添加域名</Button>} flush>
      {error && <p className="panel-toolbar danger-text">{error}</p>}
      <FilterBar className="panel-toolbar domain-filters" reset={root || search || worker || mode !== 'all' || kind !== 'all'
        ? () => setParams({ root: undefined, domain: undefined, worker: undefined, mode: undefined, kind: undefined }) : undefined}>
        <div className="actions domain-filters-row">
          {roots.length > 5 ? <select className="compact-select" aria-label="根域名" value={root}
            onChange={(e) => setParams({ root: e.target.value })}>
            <option value="">全部根域名 ({entries.length})</option>
            {roots.map(([zone, count]) => <option key={zone} value={zone}>{zone} ({count})</option>)}
          </select> : <div className="filter-pills" aria-label="根域名">
            <button type="button" className={'pill ' + (!root ? 'active' : '')} onClick={() => setParams({ root: undefined })}>全部 ({entries.length})</button>
            {roots.map(([zone, count]) => <button key={zone} type="button" className={'pill ' + (root === zone ? 'active' : '')}
              aria-pressed={zone === root} onClick={() => setParams({ root: zone })}>{zone} ({count})</button>)}
          </div>}
          <Segments value={mode} onChange={(value) => setParams({ mode: value })} items={[
            ['all', '全部'], ['issues', '异常或待同步'], ['expiring', '证书即将到期'], ['http', '仅 HTTP'],
          ]} />
          <select className="compact-select" aria-label="筛选入口机器" value={worker} onChange={(e) => setParams({ worker: e.target.value })}>
            <option value="">全部机器</option>
            {nodes.map((node) => <option key={node.id} value={node.id}>{node.name}</option>)}
          </select>
          <select className="compact-select" aria-label="入口类型筛选" value={kind} onChange={(e) => setParams({ kind: e.target.value })}>
            <option value="all">全部类型</option>
            <option value="static">静态资源</option>
            <option value="proxy">反向代理</option>
          </select>
          <select className="compact-select" aria-label="域名流量时间范围" value={range} onChange={(e) => setParams({ range: e.target.value })}>
            <option value="1h">近 1 小时</option>
            <option value="24h">近 24 小时</option>
          </select>
          <input type="search" className="compact-select" aria-label="搜索域名入口" placeholder="搜索具体域名" value={search}
            onChange={(e) => setParams({ domain: e.target.value }, { replace: true })} />
        </div>
      </FilterBar>
      <Grid className="domain-inventory" loading={loading} paginate={false} rows={rows} rowKey={(row) => row.id} empty="暂无匹配的域名入口" columns={[
        { title: '域名 / 服务', width: '24%', cell: ({ site, domain }) => {
          const enabled = domainEnabled(site, domain)
          const changed = data?.get(site.id)?.filter((row) => row.desiredSite?.domains.includes(domain) &&
            (!row.appliedSite?.domains.includes(domain) || domainEnabled(row.appliedSite, domain) !== enabled)) || []
          const states = changed.map(deploymentState)
          const state = states.find((item) => item.failure) || states[0]
          const draft = available(site).some((plan) => plan.action === 'publish')
          return <div className="entry-cell entry-domain">
            <strong className="mono" title={domain}><DomainActions domain={domain} href={domainURL(site, domain)}
              detailHref={routeURL('domains/detail', { site: site.id, host: domain, from: location.hash })} /></strong>
            <a className="link-button entry-clip" title={site.name} href={routeURL('services/detail', { id: site.id, from: location.hash })}>{site.name}</a>
            {(draft || state) && <small className={state?.failure ? 'danger-text' : 'hint'} title={state?.failure}>
              {draft ? '所属服务有草稿变更' : state?.label}
            </small>}
          </div>
        } },
        { title: '启用', width: 64, cell: ({ site, domain }) =>
          <Switch size="small" aria-label={domain + ' 入口'} checked={domainEnabled(site, domain)}
            disabled={!site.enabled} onChange={(enabled) => setConfirm({ site, domain, enabled })} /> },
        { title: '协议与端口', width: '14%', cell: ({ site }) => {
          const ports = [
            site.httpsPort && site.httpPort ? (site.redirectHttps ? `${site.httpPort} → ${site.httpsPort}` : `HTTP ${site.httpPort}`) : '',
            site.http2 && site.httpsPort ? 'H2' : '',
            site.ipv6 ? '双栈' : '',
          ].filter(Boolean).join(' · ')
          const redirectHint = site.httpsPort && site.httpPort && site.redirectHttps
            ? `HTTP ${site.httpPort} 跳转 HTTPS ${site.httpsPort}` : ports
          return <div className="entry-cell">
            <span className="entry-cell-label">协议与端口</span>
            <span className="entry-port">
              {site.httpsPort ? <Chip tone="blue">HTTPS {site.httpsPort}</Chip> : site.httpPort ? <Chip>HTTP {site.httpPort}</Chip> : '—'}
            </span>
            {ports && <small className="entry-secondary" title={redirectHint}>{ports}</small>}
          </div>
        } },
        { title: '证书健康', width: '12%', cell: ({ site }) => {
          const cert = certs.get(site.certificateId || '')
          const health = certificateHealth(site, cert)
          const badge = <Chip tone={health.tone}>{health.label}</Chip>
          return <div className="entry-cell">
            <span className="entry-cell-label">证书健康</span>
            <span>{cert ? <button type="button" className="link-button entry-certificate" title={cert.name}
              aria-label={`查看证书 ${cert.name}，${health.label}`} onClick={() => inspect(cert.id)}>{badge}</button> : badge}</span>
          </div>
        } },
        { title: '生效机器 / 目标', width: '20%', cell: ({ site, domain }) => {
          const list = applied(site, domain)
          const node = list.find((row) => row.nodeStatus === 'online') || list[0]
          const workerNames = list.map((row) => row.nodeName + (row.nodeStatus === 'online' ? '（在线）' : '（离线回报）')).join('、')
          const route = site.routes.find((item) => item.path === '/' && item.match !== 'exact') || site.routes[0]
          const paths = route?.type === 'static' ? [...new Set(Object.values(route.staticPaths || {}))].filter(Boolean) : []
          const upstream = upstreams.find((item) => item.id === route?.upstreamId)
          const target = route?.type === 'static'
            ? ((node && route.staticPaths?.[node.nodeId]) || paths[0] || route.staticPath || '本地静态目录') +
              (paths.length > 1 ? ` +${paths.length - 1}` : '')
            : upstream?.name || route?.target
          return <div className="entry-cell">
            <span className="entry-cell-label">机器 / 目标</span>
            {node ? <div className="entry-workers" title={workerNames}>
              <button type="button" className="entry-worker link-button" onClick={() => inspectNode(node.nodeId)}><i className={'status-pin ' + (node.nodeStatus === 'online' ? 'good' : 'bad')} />
                <span className="entry-clip">{node.nodeName}</span>
              </button>
              {list.length > 1 && <RowMenu items={list.filter((row) => row.nodeId !== node.nodeId).map((row) => ({ label: row.nodeName, run: () => inspectNode(row.nodeId) }))} />}
            </div> : <span className="entry-secondary">{!domainEnabled(site, domain) ? '已关闭' : data?.get(site.id) ? '待生效' : '暂无回报'}</span>}
            {upstream ? <a className="entry-secondary entry-clip link-button" href={routeURL('upstreams', { q: upstream.name })}>{upstream.name}</a>
              : target && <small className="entry-secondary entry-clip" title={paths.join('、') || target}>{target}</small>}
          </div>
        } },
        { title: range === '24h' ? '近 24 小时流量' : '近 1 小时流量', width: '14%', cell: ({ id }) => {
          const report = reportMap.get(id)
          return <div className="entry-cell entry-traffic">
            <span className="entry-cell-label">{range === '24h' ? '近 24 小时流量' : '近 1 小时流量'}</span>
            {report?.requests ? <>
              <div className="entry-requests"><strong>{fmt(report.requests)}</strong><small>请求</small></div>
              <div className="entry-error-rate">
                <span title="4xx 与 5xx 的总错误率"><Chip tone={report.errors5xx ? 'bad' : report.errors4xx ? 'warn' : 'good'}>
                  {fmt((report.errors4xx + report.errors5xx) * 100 / report.requests, 2)}%
                </Chip></span>
                {!!report.errors5xx && <small>5xx {fmt(report.errors5xx)}</small>}
              </div>
            </> : <span className="entry-secondary">暂无流量</span>}
          </div>
        } },
        { title: '操作', width: 150, cell: ({ site, domain }) => {
          const target = applied(site, domain).find((row) => row.nodeStatus === 'online')?.nodeId ||
            siteNodes(site).find((node) => node.status === 'online')?.id
          const params = new URLSearchParams({ service: site.id, host: domain })
          const plans = available(site)
          if (target) params.set('node', target)
          return <div className="entry-actions">
            <button type="button" className="link-button" title="编辑服务" onClick={() => edit(site)}><IconEdit aria-hidden="true" />编辑</button>
            <a href={'#logs?' + params} className="link-button" title="查看域名日志"><IconCodeBlock aria-hidden="true" />日志</a>
            {plans.length > 0 && <LinkButton onClick={() => publish(site, plans.map((plan) => plan.nodeId))}>
              {plans.length === 1 ? publicationAction(plans[0]) : '待发布项'}
            </LinkButton>}
          </div>
        } },
      ]} />
      {lastPage > 0 && <div className="panel-toolbar"><span>{matching.length} 个入口 · 第 {active + 1} / {lastPage + 1} 页</span>
        <Button disabled={!active} onClick={() => setPage(active - 1)}>上一页</Button>
        <Button disabled={active === lastPage} onClick={() => setPage(active + 1)}>下一页</Button>
      </div>}
    </Panel>
    {confirm && <DomainStateDialog {...confirm}
      machines={data?.get(confirm.site.id)?.filter((row) => row.desiredSite?.domains.includes(confirm.domain)).map((row) => row.nodeName)}
      close={() => setConfirm(undefined)} saved={() => { saved(); reload() }} />}
    {adding && <AddDomain sites={sites} close={() => setAdding(false)} create={create} saved={(site, domain) => { saved(); open(site, domain, true) }} />}
  </>
}

export function DomainStateDialog({ site, domain, enabled, machines, close, saved }: {
  site: Site
  domain: string
  enabled: boolean
  machines?: string[]
  close: () => void
  saved: (revisions: Record<string, number>) => void
}) {
  const action = enabled ? '开启' : '关闭'
  return <FormDialog title={action + '域名入口'} ok="确认并下发" close={close} submit={async () => {
    const endpoint = '/services/' + ident(site.id)
    const result = await request<{ revisions: Record<string, number> }>(endpoint + '/domain-state', 'PUT', { domain, enabled })
    const entries = Object.entries(result.revisions)
    saved(result.revisions)
    close()
    Message.success(entries.length ? '入口状态已下发，正在等待机器生效' : '入口状态已保存')
  }}>
    <p>{action} {domain}。{machines ? (machines.length ? `将下发到 ${machines.length} 台机器（${machines.join('、')}）。` : '当前没有已发布此域名的机器。')
      : '有已发布此域名的机器时将同步更新。'}{!enabled && '关闭期间此域名的访问会中断，可重新开启。'}</p>
  </FormDialog>
}
