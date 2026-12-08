import { useEffect, useState } from 'react'
import { Button, Message, Switch } from '@arco-design/web-react'
import '@arco-design/web-react/es/Switch/style/css.js'
import { IconCodeBlock, IconEdit } from '@arco-design/web-react/icon'
import { fmt, ident, message, request, useResource } from './api'
import { domainEnabled, domainEntries, domainURL, hostReportKey, matchesRouteKind } from './domains'
import type { RouteKindFilter } from './domains'
import type { Cert, HostReport, NodeRow, Site, Upstream } from './models'
import { certificateHealth, siteStatus } from './service-health'
import type { Deployment } from './ServiceDeployments'
import { Chip, DomainActions, Field, FormDialog, Grid, Panel, Segments } from './ui'

const query = () => new URLSearchParams(location.hash.split('?')[1])
const pageSize = 20
type Mode = 'all' | 'issues' | 'expiring' | 'http'

function AddDomain({ sites, close, create, saved }: {
  sites: Site[]
  close: () => void
  create: (domain: string) => void
  saved: () => void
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
      await request('/services/' + ident(site), 'PUT', { ...latest, domains: [...latest.domains, name] })
      Message.success('域名已追加到服务草稿')
      saved()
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

export default function DomainEntries({ sites, nodes, upstreams, reports, certs, edit, inspect, create, saved }: {
  sites: Site[]
  nodes: NodeRow[]
  upstreams: Upstream[]
  reports: HostReport[]
  certs: Map<string, Cert>
  edit: (site: Site) => void
  inspect: (id: string) => void
  create: (domain: string) => void
  saved: () => void
}) {
  const [root, setRoot] = useState(() => query().get('root') || '')
  const [search, setSearch] = useState(() => query().get('domain') || '')
  const [worker, setWorker] = useState(() => query().get('worker') || '')
  const [mode, setMode] = useState<Mode>('all')
  const [kind, setKind] = useState<RouteKindFilter>('all')
  const [page, setPage] = useState(0)
  const [adding, setAdding] = useState(false)
  const [changing, setChanging] = useState('')
  useEffect(() => {
    const sync = () => {
      setRoot(query().get('root') || '')
      setSearch(query().get('domain') || '')
      setWorker(query().get('worker') || '')
      setPage(0)
    }
    window.addEventListener('hashchange', sync)
    return () => window.removeEventListener('hashchange', sync)
  }, [])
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
    if (mode === 'issues') return status.tone === 'bad' || status.tone === 'warn' || cert.tone === 'bad' ||
      cert.tone === 'warn' || !!reportMap.get(hostReportKey(site.id, domain))?.errors5xx
    return true
  })
  const lastPage = Math.max(0, Math.ceil(matching.length / pageSize) - 1)
  const active = Math.min(page, lastPage)
  const rows = matching.slice(active * pageSize, (active + 1) * pageSize)
  const scope = [...new Set(rows.map((row) => row.site.id))].join(',')
  const { data, reload } = useResource(async (signal) => {
    const pairs = await Promise.all(scope.split(',').filter(Boolean).map(async (id) => {
      try {
        const response = await request<{ deployments: Deployment[] }>('/services/' + ident(id) + '/deployments?view=summary', 'GET', undefined, signal)
        return [id, response.deployments] as const
      } catch {
        return [id, undefined] as const
      }
    }))
    return new Map(pairs)
  }, [scope], scope ? 15000 : 0)
  const applied = (site: Site, domain: string) => data?.get(site.id)
    ?.filter((row) => row.appliedPresent && row.appliedSite?.domains.includes(domain) && domainEnabled(row.appliedSite, domain)) || []

  async function toggleDomain(site: Site, domain: string, enabled: boolean) {
    setChanging(hostReportKey(site.id, domain))
    try {
      const endpoint = '/services/' + ident(site.id)
      const result = await request<{ revisions: Record<string, number> }>(endpoint + '/domain-state', 'PUT', { domain, enabled })
      const entries = Object.entries(result.revisions)
      saved()
      reload()
      if (!entries.length) {
        Message.success('入口状态已保存')
        return
      }
      for (let i = 0; i < 6; i++) {
        const { deployments } = await request<{ deployments: Deployment[] }>(endpoint + '/deployments?view=summary')
        if (entries.every(([id, revision]) => deployments.some((row) => row.nodeId === id &&
          row.appliedRevision >= revision && row.appliedSite && domainEnabled(row.appliedSite, domain) === enabled))) {
          Message.success(enabled ? '入口已开启' : '入口已关闭')
          reload()
          return
        }
        const failed = deployments.find((row) => row.applyError && entries.some(([id, rev]) => id === row.nodeId && row.attemptedRevision === rev))
        if (failed) throw Error(failed.nodeName + ' · ' + failed.applyError)
        await new Promise((resolve) => window.setTimeout(resolve, 1000))
      }
      Message.info('入口状态已下发，等待 Worker 生效')
      reload()
    } catch (err) {
      Message.error(message(err))
    } finally {
      setChanging('')
    }
  }

  return <>
    <Panel title="域名入口" tools={<Button type="primary" onClick={() => setAdding(true)}>快速添加域名</Button>} flush>
      <div className="panel-toolbar domain-filters">
        <div className="filter-pills" aria-label="根域名">
          <button type="button" aria-pressed={!root} className={'pill ' + (!root ? 'active' : '')} onClick={() => { setRoot(''); setPage(0) }}>全部 ({entries.length})</button>
          {roots.slice(0, 8).map(([zone, count]) => <button key={zone} type="button" className={'pill ' + (root === zone ? 'active' : '')}
            title={zone} aria-pressed={zone === root} onClick={() => { setRoot(zone); setPage(0) }}>{zone} ({count})</button>)}
          {roots.length > 8 && <select className="compact-select" aria-label="其他根域名" value={roots.slice(8).some(([zone]) => zone === root) ? root : ''}
            onChange={(e) => { setRoot(e.target.value); setPage(0) }}>
            <option value="">其他根域名 ({roots.length - 8})</option>
            {roots.slice(8).map(([zone,count]) => <option key={zone} value={zone}>{zone} ({count})</option>)}
          </select>}
        </div>
        <div className="actions domain-filters-row">
          <Segments value={mode} onChange={(value) => { setMode(value); setPage(0) }} items={[
            ['all', '全部'], ['issues', '异常或待同步'], ['expiring', '证书即将到期'], ['http', '仅 HTTP'],
          ]} />
          <select className="compact-select" aria-label="筛选入口 Worker" value={worker} onChange={(e) => { setWorker(e.target.value); setPage(0) }}>
            <option value="">全部 Worker</option>
            {nodes.map((node) => <option key={node.id} value={node.id}>{node.name}</option>)}
          </select>
          <select className="compact-select" aria-label="入口类型筛选" value={kind} onChange={(e) => { setKind(e.target.value as RouteKindFilter); setPage(0) }}>
            <option value="all">全部类型</option>
            <option value="static">静态资源</option>
            <option value="proxy">反向代理</option>
          </select>
          <input type="search" className="compact-select" aria-label="搜索域名入口" placeholder="搜索具体域名" value={search}
            onChange={(e) => { setSearch(e.target.value); setPage(0) }} />
        </div>
      </div>
      <Grid className="domain-inventory" paginate={false} rows={rows} rowKey={(row) => row.id} empty="暂无匹配的域名入口" columns={[
        { title: '域名 / 服务', cell: ({ id, site, domain }) => {
          const enabled = domainEnabled(site, domain)
          const changed = data?.get(site.id)?.filter((row) => row.desiredSite?.domains.includes(domain) &&
            (!row.appliedSite?.domains.includes(domain) || domainEnabled(row.appliedSite, domain) !== enabled))
          const failure = changed?.find((row) => row.applyError && row.attemptedRevision === row.desiredRevision)
          return <div className="entry-cell entry-domain">
            <div className="entry-domain-head">
              <strong className="mono" title={domain}><DomainActions domain={domain} href={domainURL(site, domain)} /></strong>
              <Switch size="small" aria-label={domain + ' 入口'} checked={enabled} loading={changing === id}
                disabled={!site.enabled || !!changing} onChange={(value) => void toggleDomain(site, domain, value)} />
            </div>
            <button type="button" className="link-button entry-clip" title={site.name} onClick={() => edit(site)}>{site.name}</button>
            {site.enabled && !!changed?.length && <small className="entry-secondary" title={failure?.applyError}>{failure ? '入口同步失败' : '等待 Worker 生效'}</small>}
          </div>
        } },
        { title: '协议与端口', width: 158, cell: ({ site }) => {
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
        { title: '证书健康', width: 126, cell: ({ site }) => {
          const cert = certs.get(site.certificateId || '')
          const health = certificateHealth(site, cert)
          const badge = <Chip tone={health.tone}>{health.label}</Chip>
          return <div className="entry-cell">
            <span className="entry-cell-label">证书健康</span>
            <span>{cert ? <button type="button" className="link-button entry-certificate" title={cert.name}
              aria-label={`查看证书 ${cert.name}，${health.label}`} onClick={() => inspect(cert.id)}>{badge}</button> : badge}</span>
          </div>
        } },
        { title: '生效 Worker / 目标', width: 196, cell: ({ site, domain }) => {
          const list = applied(site, domain)
          const node = list.find((row) => row.nodeStatus === 'online') || list[0]
          const workerNames = list.map((row) => row.nodeName + (row.nodeStatus === 'online' ? '（在线）' : '（离线回报）')).join('、')
          const route = site.routes.find((item) => item.path === '/' && item.match !== 'exact') || site.routes[0]
          const paths = route?.type === 'static' ? [...new Set(Object.values(route.staticPaths || {}))].filter(Boolean) : []
          const target = route?.type === 'static'
            ? ((node && route.staticPaths?.[node.nodeId]) || paths[0] || route.staticPath || '本地静态目录') +
              (paths.length > 1 ? ` +${paths.length - 1}` : '')
            : upstreams.find((item) => item.id === route?.upstreamId)?.name || route?.target
          return <div className="entry-cell">
            <span className="entry-cell-label">Worker / 目标</span>
            {node ? <div className="entry-workers" title={workerNames}>
              <span className="entry-worker"><i className={'status-pin ' + (node.nodeStatus === 'online' ? 'good' : 'bad')} />
                <span className="entry-clip">{node.nodeName}</span>
              </span>
              {list.length > 1 && <small aria-label={workerNames}>+{list.length - 1}</small>}
            </div> : <span className="entry-secondary">{!domainEnabled(site, domain) ? '已关闭' : data?.get(site.id) ? '待生效' : '暂无回报'}</span>}
            {target && <small className="entry-secondary entry-clip" title={paths.join('、') || target}>{target}</small>}
          </div>
        } },
        { title: '近 1 小时流量', width: 143, cell: ({ id }) => {
          const report = reportMap.get(id)
          return <div className="entry-cell entry-traffic">
            <span className="entry-cell-label">近 1 小时流量</span>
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
        { title: '操作', width: 116, cell: ({ site, domain }) => {
          const target = applied(site, domain).find((row) => row.nodeStatus === 'online')?.nodeId ||
            siteNodes(site).find((node) => node.status === 'online')?.id
          const params = new URLSearchParams({ service: site.id, q: domain })
          if (target) params.set('node', target)
          return <div className="entry-actions">
            <button type="button" className="link-button" title="编辑服务" onClick={() => edit(site)}><IconEdit aria-hidden="true" />编辑</button>
            <a href={'#logs?' + params} className="link-button" title="查看域名日志"><IconCodeBlock aria-hidden="true" />日志</a>
          </div>
        } },
      ]} />
      {lastPage > 0 && <div className="panel-toolbar"><span>{matching.length} 个入口 · 第 {active + 1} / {lastPage + 1} 页</span>
        <Button disabled={!active} onClick={() => setPage(active - 1)}>上一页</Button>
        <Button disabled={active === lastPage} onClick={() => setPage(active + 1)}>下一页</Button>
      </div>}
    </Panel>
    {adding && <AddDomain sites={sites} close={() => setAdding(false)} create={create} saved={saved} />}
  </>
}
