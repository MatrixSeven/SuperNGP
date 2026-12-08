import { IconLeft } from '@arco-design/web-react/icon'
import { ApiError, fmt, ident, request, useResource } from './api'
import { domainEnabled, domainURL } from './domains'
import type { Cert, HostReport, NodeRow, Report, Site, Upstream } from './models'
import { bytes } from './models'
import { routeURL, useHashRoute } from './router'
import { relevantDeployments, serviceDeploymentNames, useServiceDeployments } from './ServiceDeployments'
import type { Deployment } from './ServiceDeployments'
import { readReportRange, reportMinutes, reportWindows } from './report-windows'
import TrafficDetail, { RecentAccessLogs } from './TrafficDetail'
import { Chip, Details, ErrorBox, Grid, Heading, Panel, Refresh, Segments } from './ui'
import './service-traffic.css'

type View = 'statistics' | 'logs' | 'traffic' | 'resources'

export default function ServiceTrafficPage() {
  const route = useHashRoute()
  const group = route.page === 'overview/node' ? 'node' : 'service'
  const id = route.params.get(group === 'node' ? 'node' : 'site') || ''
  return <VisitDetail key={group + '/' + id} group={group} id={id} route={route} />
}

function VisitDetail({ group, id, route }: {
  group: 'node' | 'service'
  id: string
  route: ReturnType<typeof useHashRoute>
}) {
  const { params, setParams } = route
  const service = group === 'service' ? id : undefined
  const range = readReportRange(params.get('range'))
  const minutes = reportMinutes[range]
  const requestedHost = service ? params.get('host') || '' : ''
  const requestedView = params.get('view')
  const siteResource = useResource(async (signal) => {
    if (!service) return
    try {
      return await request<Site>('/services/' + ident(service), 'GET', undefined, signal)
    } catch (error) {
      if (error instanceof ApiError && error.status === 404) return null
      throw error
    }
  }, [service])
  const site = siteResource.data
  const domains = [...new Set(site?.domains)]
  const host = domains.find((domain) => domain.toLowerCase() === requestedHost.toLowerCase())
  const domainScope = host || (siteResource.loading ? requestedHost : '')
  const view = requestedView === 'logs' || requestedView === 'resources' || (requestedView === 'traffic' && !domainScope)
    ? requestedView : 'statistics'
  const reports = useResource((signal) => id
    ? request<Report[]>('/reports?' + new URLSearchParams({ range, group }), 'GET', undefined, signal)
    : Promise.resolve([]), [id, range, group])
  const needsHostReports = domains.length > 0 && view === 'statistics'
  const hostReports = useResource((signal) => needsHostReports
    ? request<HostReport[]>('/reports?' + new URLSearchParams({ range, group: 'host' }), 'GET', undefined, signal)
    : Promise.resolve([]), [range, needsHostReports])
  const needsNodes = !!id && (group === 'node' || view !== 'statistics')
  const workers = useResource((signal) => needsNodes
    ? request<NodeRow[]>('/nodes?view=summary', 'GET', undefined, signal) : Promise.resolve([]), [needsNodes])
  const deployments = useServiceDeployments(view === 'statistics' ? '' : site?.id || '', 0)
  const applied = relevantDeployments(deployments.data?.deployments)
  const nodes = workers.data || []
  const machine = group === 'node' ? nodes.find((node) => node.id === id) : undefined
  const candidates = group === 'node' ? (machine ? [machine] : []) : nodes.filter((node) => node.status !== 'retired')
  const logNode = group === 'node' ? machine : candidates.find((node) => node.id === params.get('node')) ||
    candidates.find((node) => node.status === 'online' && applied.some((row) => row.nodeId === node.id && row.appliedPresent)) ||
    candidates.find((node) => node.status === 'online' && site?.nodeIds?.includes(node.id)) ||
    candidates.find((node) => node.status === 'online') || candidates.find((node) => site?.nodeIds?.includes(node.id)) || candidates[0]
  const report = reports.data?.find((row) => row.id === id)
  const domainStats = new Map(hostReports.data?.filter((row) => row.siteId === id).map((row) => [row.host, row]))
  const title = site?.name || machine?.name || report?.name || id
  const reportHome = routeURL('overview', { range, group })
  const loading = reports.loading || (group === 'service' && siteResource.loading) || (view === 'statistics' && hostReports.loading)
  const logContextLoading = workers.loading || (!!service && siteResource.loading) ||
    (!!site && !deployments.data && !deployments.error)
  const refresh = () => {
    if (service) siteResource.reload()
    if (view === 'statistics') reports.reload()
    if (needsHostReports) hostReports.reload()
    if (needsNodes) workers.reload()
    if (site && view !== 'statistics') deployments.reload()
  }

  if (!id) return <><Heading title="访问统计详情"><a className="link-button" href={reportHome}>返回访问统计报表</a></Heading>
    <ErrorBox error={group === 'service' ? '未指定服务' : '未指定机器'} /></>

  return <div className="report-detail">
    <a className="link-button report-back" href={reportHome}><IconLeft /> 返回访问统计报表</a>
    <Heading title={host || title} description={host ? `${title} · 域名访问详情` : group === 'service' ? '服务访问详情' : '机器访问详情'}>
      {!!domains.length && <select className="compact-select" aria-label="访问统计域名" value={host || ''}
        onChange={(event) => setParams({ host: event.target.value, view: view === 'traffic' ? undefined : requestedView || undefined })}>
        <option value="">全部域名</option>
        {domains.map((domain) => <option key={domain} value={domain}>{domain}</option>)}
      </select>}
      <Segments value={range} items={reportWindows} onChange={(range) => setParams({ range })} />
      {(view === 'statistics' || view === 'resources' || !logNode || logNode.status !== 'online') &&
        <Refresh click={refresh} loading={view === 'statistics' ? loading : logContextLoading} />}
    </Heading>
    <div className="tabs-line">
      <Segments<View> value={view} onChange={(view) => setParams({ view: view === 'statistics' ? undefined : view })} items={[
        ['statistics', '统计'], ['logs', '访问日志'], ...(!domainScope ? [['traffic', '响应流量'] as const] : []),
        ['resources', '关联资源与操作'],
      ]} />
    </div>
    <ErrorBox error={siteResource.error || (view === 'statistics' ? reports.error || hostReports.error : workers.error || deployments.error)} />
    {site === null && <p className="note">当前服务配置已不存在，仍可查看保留的统计和日志。</p>}
    {site && requestedHost && !host && <p className="note">此域名已不在当前服务配置中，正在显示整个服务。</p>}
    {view === 'statistics' && <>
      <ReportTotals report={report} host={domainScope} hostStats={host ? domainStats.get(host.toLowerCase()) : undefined} minutes={minutes} />
      {loading && !reports.error && <p className="hint">正在读取访问采样…</p>}
      {!loading && !reports.error && !hostReports.error && !(host ? domainStats.has(host.toLowerCase()) : report?.sampleCount) &&
        <p className="note">所选时间范围暂无访问采样。</p>}
      {site && <Panel title="域名统计" tools={host && <button type="button" className="link-button" onClick={() => setParams({ host: undefined })}>查看全部域名</button>} flush>
        <Grid rows={domains.map((name) => ({ name }))} rowKey={(domain) => domain.name} loading={hostReports.loading}
          empty="此服务未配置域名"
          columns={[
            { title: '域名', cell: ({ name }) => <a className="link-button mono" aria-current={host === name ? 'page' : undefined}
              href={routeURL('overview/service', { site: id, host: name, range })}>{name}</a> },
            { title: '入口状态', cell: ({ name }) => domainEnabled(site, name) ? <Chip tone="good">已启用</Chip> : <Chip>已停用</Chip> },
            { title: '请求总数', cell: ({ name }) => fmt(domainStats.get(name.toLowerCase())?.requests) },
            { title: '4xx / 5xx', cell: ({ name }) => {
              const row = domainStats.get(name.toLowerCase())
              return row ? `${fmt(row.errors4xx)} / ${fmt(row.errors5xx)}` : '—'
            } },
          ]} />
      </Panel>}
    </>}
    {(view === 'traffic' || view === 'logs') && <>
      {group === 'service' && !!candidates.length && <label className="report-worker">
        <span>日志机器</span>
        <select className="compact-select" value={logNode?.id || ''} onChange={(event) => setParams({ node: event.target.value })}>
          {candidates.map((node) => <option key={node.id} value={node.id}>{node.name}{node.status === 'online' ? '' : '（未在线）'}</option>)}
        </select>
      </label>}
      {logContextLoading ? <p className="hint">正在查找日志机器…</p> : view === 'traffic'
        ? <TrafficDetail node={logNode} service={service} minutes={minutes} />
        : <RecentAccessLogs node={logNode} service={service} minutes={minutes} host={host} domains={site?.domains} />}
    </>}
    {view === 'resources' && (site ? <ServiceResources key={site.id} site={site} host={host} deployments={applied} nodes={nodes} />
      : machine ? <Panel title="机器与操作">
        <Details items={[
          ['机器地址', machine.address || '—'],
          ['操作', <a className="link-button" href={routeURL('nodes', { focus: machine.id })}>查看机器</a>],
        ]} />
      </Panel> : !siteResource.loading && !workers.loading && <Panel title="关联资源与操作"><p className="hint">暂无可操作的配置。</p></Panel>)}
  </div>
}

function ReportTotals({ report, host, hostStats, minutes }: {
  report?: Report
  host?: string
  hostStats?: HostReport
  minutes: number
}) {
  const stats = host ? hostStats : report?.sampleCount ? report : undefined
  const errors = stats ? stats.errors4xx + stats.errors5xx : 0
  const rate = stats?.requests ? fmt(errors * 100 / stats.requests, 2) + '%' : '—'
  return <section className="cluster-rollup" aria-label="时段访问统计">
    <div><span className="cluster-stat-label">请求总数</span><strong>{fmt(stats?.requests)}</strong>
      {stats && <small>平均 QPS {fmt(stats.requests / (minutes * 60), 2)}</small>}</div>
    <div><span className="cluster-stat-label">4xx / 5xx</span><strong>{stats ? `${fmt(stats.errors4xx)} / ${fmt(stats.errors5xx)}` : '—'}</strong>
      <small>错误率 {rate}</small></div>
    {!host && <>
      <div><span className="cluster-stat-label">响应流量</span><strong title={stats && report ? fmt(report.bytes) + ' 字节' : undefined}>{bytes(stats ? report?.bytes : undefined)}</strong></div>
      <div><span className="cluster-stat-label">平均响应延时</span><strong>{stats?.requests ? fmt(report?.avgLatencyMs, 1) + ' ms' : '—'}</strong></div>
    </>}
  </section>
}

function ServiceResources({ site, host, deployments, nodes }: {
  site: Site
  host?: string
  deployments: Deployment[]
  nodes: NodeRow[]
}) {
  const upstreamIds = [...new Set(site.routes.flatMap((route) => route.upstreamId ? [route.upstreamId] : []))]
  const groups = useResource((signal) => upstreamIds.length
    ? request<Upstream[]>('/upstreams', 'GET', undefined, signal) : Promise.resolve([]), [upstreamIds.join(',')])
  const certs = useResource((signal) => site.certificateId
    ? request<Cert[]>('/certificates', 'GET', undefined, signal) : Promise.resolve([]), [site.certificateId])
  const certificate = certs.data?.find((item) => item.id === site.certificateId)
  const relatedNodes = Array.from(new Set([...(site.nodeIds || []), ...deployments.map((row) => row.nodeId)]))
  const servicePage = (serviceTab: string) => routeURL('services', { tab: 'sites', site: site.id, serviceTab })
  const href = host && domainURL(site, host)
  return <Panel title="关联资源与操作">
    <ErrorBox error={groups.error || certs.error} />
    <Details items={[
      ['服务', <span>{site.name} <Chip tone={site.enabled ? 'good' : 'neutral'}>{site.enabled ? '配置已启用' : '配置已停用'}</Chip></span>],
      ['域名入口', <a className="link-button" href={routeURL('domains', { domain: host || site.domains[0] })}>{host || '查看域名入口'}</a>],
      ['上游服务', upstreamIds.length ? <div className="actions">{upstreamIds.map((id) => {
        const upstream = groups.data?.find((item) => item.id === id)
        return <a key={id} className="link-button" href={routeURL('upstreams', { upstream: id, q: upstream?.name })}>{upstream?.name || id}</a>
      })}</div> : '无关联上游组'],
      ['绑定证书', site.certificateId ? <a className="link-button" href={routeURL('certificates', { tab: 'cert', id: site.certificateId })}>
        {certificate?.name || site.certificateId}</a> : '未绑定证书'],
      ['部署机器', relatedNodes.length ? <div className="actions">{relatedNodes.map((id) => {
        const deployed = deployments.find((row) => row.nodeId === id)
        const status = deployed && serviceDeploymentNames[deployed.status]
        return <span key={id}><a className="link-button" href={routeURL('nodes', { focus: id })}>{nodes.find((node) => node.id === id)?.name || deployed?.nodeName || id}</a>
          {status && <small className="hint"> · {status}</small>}</span>
      })}</div> : '未分配机器'],
      ['服务操作', <div className="actions">
        <a className="link-button" href={servicePage('edit')}>编辑服务</a>
        <a className="link-button" href={servicePage('routes')}>路由与证书</a>
        <a className="link-button" href={servicePage('deploy')}>部署与下线</a>
        {href && <a className="link-button" href={href} target="_blank" rel="noopener noreferrer">访问域名</a>}
      </div>],
    ]} />
  </Panel>
}
