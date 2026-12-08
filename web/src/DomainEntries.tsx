import { useEffect, useState } from 'react'
import { Button, Message } from '@arco-design/web-react'
import { fmt, ident, request, useResource } from './api'
import { domainEntries, domainURL, hostReportKey } from './domains'
import type { Cert, HostReport, NodeRow, Site, Upstream } from './models'
import { certificateHealth, siteStatus } from './service-health'
import type { Deployment } from './ServiceDeployments'
import { Chip, DomainActions, Field, FormDialog, Grid, LinkButton, Panel, Segments } from './ui'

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
      const latest = (await request<Site[]>('/services')).find((row) => row.id === site)
      if (!latest) throw Error('所选服务已不存在')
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
  const [page, setPage] = useState(0)
  const [adding, setAdding] = useState(false)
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
  const { data } = useResource(async (signal) => {
    const pairs = await Promise.all(scope.split(',').filter(Boolean).map(async (id) => {
      try {
        const response = await request<{ deployments: Deployment[] }>('/services/' + ident(id) + '/deployments', 'GET', undefined, signal)
        return [id, response.deployments] as const
      } catch {
        return [id, undefined] as const
      }
    }))
    return new Map(pairs)
  }, [scope], scope ? 30000 : 0)
  const applied = (site: Site, domain: string) => data?.get(site.id)
    ?.filter((row) => row.appliedPresent && row.appliedSite?.domains.includes(domain)) || []

  return <>
    <Panel title="域名入口" tools={<Button type="primary" onClick={() => setAdding(true)}>快速添加域名</Button>} flush>
      <div className="panel-toolbar domain-filters">
        <div className="filter-pills" aria-label="根域名">
          <button type="button" className={'pill ' + (!root ? 'active' : '')} onClick={() => { setRoot(''); setPage(0) }}>全部 ({entries.length})</button>
          {roots.slice(0, 8).map(([zone, count]) => <button key={zone} type="button" className={'pill ' + (root === zone ? 'active' : '')}
            onClick={() => { setRoot(zone); setPage(0) }}>{zone} ({count})</button>)}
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
          <input type="search" className="compact-select" aria-label="搜索域名入口" placeholder="搜索具体域名" value={search}
            onChange={(e) => { setSearch(e.target.value); setPage(0) }} />
        </div>
      </div>
      <Grid className="service-inventory domain-inventory" paginate={false} rows={rows} rowKey={(row) => row.id} empty="暂无匹配的域名入口" columns={[
        { title: '域名入口', cell: ({ site, domain }) => <div className="entry-domain">
          <strong className="mono"><DomainActions domain={domain} href={domainURL(site, domain)} /></strong>
          {domain.startsWith('*.') && <Chip tone="blue">泛域名</Chip>}
        </div> },
        { title: '所属服务', cell: ({ site }) => <LinkButton onClick={() => edit(site)}>{site.name}</LinkButton> },
        { title: '协议与端口', cell: ({ site }) => <div className="inline-badges">
          {!!site.httpPort && <Chip>HTTP {site.httpPort}</Chip>}
          {!!site.httpsPort && <Chip tone="blue">HTTPS {site.httpsPort}</Chip>}
          {site.http2 && <Chip tone="blue">H2</Chip>}
          {site.redirectHttps && <Chip tone="blue">强制 HTTPS</Chip>}
          {site.ipv6 && <Chip tone="blue">双栈</Chip>}
        </div> },
        { title: '证书健康', cell: ({ site }) => {
          const cert = certs.get(site.certificateId || '')
          const health = certificateHealth(site, cert)
          const badge = <Chip tone={health.tone}>{health.label}</Chip>
          return cert ? <LinkButton onClick={() => inspect(cert.id)}>{badge}</LinkButton> : badge
        } },
        { title: '生效 Worker', cell: ({ site, domain }) => {
          const list = applied(site, domain)
          return list.length ? <div className="inventory-targets">{list.slice(0, 2).map((row) =>
            <span key={row.nodeId} className="target-worker" title={row.nodeStatus === 'online' ? '在线' : '非在线 · 最近生效回报'}>
              <i className={'status-pin ' + (row.nodeStatus === 'online' ? 'good' : 'bad')} />{row.nodeName}
            </span>)}{list.length > 2 && <span>+{list.length - 2}</span>}</div>
            : <span className="hint">{data?.get(site.id) ? '待生效' : '暂无回报'}</span>
        } },
        { title: '指向目标', cell: ({ site }) => {
          const route = site.routes.find((item) => item.path === '/' && item.match !== 'exact') || site.routes[0]
          if (!route) return '—'
          if (route.type === 'static') {
            const paths = [...new Set(Object.values(route.staticPaths || {}))].filter(Boolean)
            return <span title={paths.join('、')}>{paths[0] || route.staticPath || '本地静态目录'}{paths.length > 1 ? ' +' + (paths.length - 1) : ''}</span>
          }
          return upstreams.find((item) => item.id === route.upstreamId)?.name || route.target || '—'
        } },
        { title: '近 1 小时流量', cell: ({ id }) => {
          const report = reportMap.get(id)
          if (!report?.requests) return <span className="hint">暂无流量</span>
          return <div className="inventory-traffic"><strong className="mono">{fmt(report.requests)} req</strong>
            <div><Chip tone={report.errors5xx ? 'bad' : report.errors4xx ? 'warn' : 'good'}>
              {fmt((report.errors4xx + report.errors5xx) * 100 / report.requests, 2)}%{report.errors5xx ? ' · 5xx: ' + fmt(report.errors5xx) : ''}
            </Chip></div></div>
        } },
        { title: '快捷操作', cell: ({ site, domain }) => {
          const target = applied(site, domain).find((row) => row.nodeStatus === 'online')?.nodeId ||
            siteNodes(site).find((node) => node.status === 'online')?.id
          const params = new URLSearchParams({ service: site.id, q: domain })
          if (target) params.set('node', target)
          return <div className="actions inventory-actions">
            <LinkButton onClick={() => edit(site)}>编辑服务</LinkButton>
            <a href={'#logs?' + params} className="link-button">查日志</a>
            {site.certificateId && <LinkButton onClick={() => inspect(site.certificateId!)}>证书</LinkButton>}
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
