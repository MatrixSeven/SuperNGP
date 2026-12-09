import { useState } from 'react'
import { Button } from '@arco-design/web-react'
import { fmt } from './api'
import type { Cert, NodeRow, Report, Site, Upstream } from './models'
import { useDeploymentSummaries } from './ServiceDeployments'
import type { DeploymentSummary } from './ServiceDeployments'
import { certificateDates, certificateHealth, deploymentState, routeFlags, siteStatus } from './service-health'
import { publicationAction, sitePublication, type PublicationPlan } from './Publishing'
import { Chip, DomainActions, Grid, LinkButton, RowMenu } from './ui'
import { routeURL } from './router'

function SyncCell({ site, nodes, deployments = [] }: { site: Site; nodes: NodeRow[]; deployments?: DeploymentSummary[] }) {
  const states = deployments.map(deploymentState)
  const fallback = siteStatus(site, nodes)
  const state = states.find((item) => item.failure) || states.find((item) => item.tone === 'warn') ||
    states.find((item) => item.tone === 'neutral') || states[0] || (fallback.tone === 'good' ? { label: '待核对回报', tone: 'neutral' } as const : fallback)
  return <span title={'failure' in state ? state.failure : undefined}><Chip tone={state.tone}>{state.label}</Chip></span>
}

function referenceURL(site: Site, domain: string) {
  if (!/^[a-z\d.-]+$/i.test(domain)) return
  const port = site.httpsPort || site.httpPort
  if (port) return (site.httpsPort ? 'https://' : 'http://') + domain + (
    port === (site.httpsPort ? 443 : 80) ? '' : ':' + port
  ) + '/'
}

export default function ServiceInventory({
  services, nodes, reports, certificates, upstreams, plans, select, inspect, inspectNode, publication, publish, loading,
}: {
  services: Site[]; nodes: NodeRow[]; reports: Report[];
  certificates: Map<string, Cert>; upstreams: Upstream[]; plans: Map<string, Cert>;
  select: (site: Site, tab?: 'overview' | 'routes' | 'edit' | 'deploy', action?: 'issue' | 'switch') => void
  inspect: (id: string) => void
  inspectNode: (id: string) => void
  loading: boolean
  publication: PublicationPlan[]
  publish: (site: Site, nodeIds: string[]) => void
}) {
  const [page, setPage] = useState(0)
  const pageSize = 15
  const lastPage = Math.max(0, Math.ceil(services.length / pageSize) - 1)
  const active = Math.min(page, lastPage)
  const visible = services.slice(active * pageSize, (active + 1) * pageSize)
  const summary = useDeploymentSummaries(visible.map((site) => site.id))
  const reportMap = new Map(reports.map((item) => [item.id, item]))
  const targets = (site: Site) => nodes.filter((node) => site.nodeIds?.includes(node.id))

  return <>
  <Grid rows={visible} loading={loading} rowKey={(site) => site.id} className="service-inventory" empty="暂无匹配的服务" paginate={false} columns={[
    { title: '服务 / 域名', width: '22%', cell: (site) => (
      <div className="inventory-site">
        <a className="link-button" href={routeURL('services/detail', { id: site.id, from: location.hash })}>{site.name}</a>
        <div className="inventory-primary-domain" title={site.domains.join('、')}>
          {site.domains[0] && <DomainActions domain={site.domains[0]} href={referenceURL(site, site.domains[0])} detailHref={routeURL('domains/detail', { site: site.id, host: site.domains[0], from: location.hash })} />}
          {site.domains.length > 1 && <Chip>+{site.domains.length - 1}</Chip>}
        </div>
      </div>
    ) },
    { title: '运行与同步态', width: '11%', cell: (site) => <SyncCell site={site} nodes={targets(site)}
      deployments={summary.data?.get(site.id)} /> },
    { title: '协议与路由', width: '19%', cell: (site) => {
      const route = site.routes.find((r) => r.path === '/' && r.match !== 'exact') || site.routes[0]
      const upstream = upstreams.find((entry) => entry.id === route?.upstreamId)
      return <div className="inventory-protocol">
        <div className="inline-badges">
          {!!site.httpPort && <Chip>HTTP {site.httpPort}</Chip>}
          {!!site.httpsPort && <Chip tone="blue">HTTPS {site.httpsPort}</Chip>}
          {!!site.httpsPort && site.http2 && <Chip tone="blue">H2</Chip>}
          {site.ipv6 && <Chip tone="blue">双栈</Chip>}
        </div>
        <div className="inline-badges">
          {route && <span className="route-chip" title={[route.path, ...routeFlags(route)].join(' · ')}>
            <Chip>{[route.path, ...routeFlags(route)].join(' · ')}</Chip>
          </span>}
          {upstream && <a className="entry-clip link-button" title={upstream.name}
            href={routeURL('services', { tab: 'upstreams', q: upstream.name })}>{upstream.name}</a>}
          {site.routes.length > 1 && <span className="hint" title={site.routes.map((r) => r.path).join('、')}>+{site.routes.length - 1}</span>}
        </div>
      </div>
    } },
    { title: '证书健康', width: '12%', cell: (site) => {
      const cert = certificates.get(site.certificateId || '') || plans.get(site.id)
      const health = certificateHealth(site, cert)
      const badge = <Chip tone={health.tone}>{health.label}</Chip>
      return cert ? <span title={certificateDates(cert)}><LinkButton onClick={() => inspect(cert.id)}>{badge}</LinkButton></span> : badge
    } },
    { title: '近 1 小时流量', width: '13%', cell: (site) => {
      const report = reportMap.get(site.id)
      if (!report?.requests) return <span className="hint">暂无流量</span>
      const error = (report.errors4xx + report.errors5xx) * 100 / report.requests
      return <div className="inventory-traffic">
        <strong className="mono">{fmt(report.requests)} req</strong>
        <div><Chip tone={report.errors5xx ? 'bad' : report.errors4xx ? 'warn' : 'good'}>
          {fmt(error, 2)}%{report.errors5xx ? ' · 5xx: ' + fmt(report.errors5xx) : ''}
        </Chip></div>
      </div>
    } },
    { title: '目标机器', width: '11%', cell: (site) => {
      const workers = targets(site)
      const node = workers[0]
      return node ? <div className="inventory-targets" title={workers.map((n) => n.name).join('、')}>
        <button type="button" className="target-worker" onClick={() => inspectNode(node.id)}>
          <i className={'status-pin ' + (node.status === 'online' ? 'good' : node.status === 'offline' ? 'bad' : 'warn')} />{node.name}
        </button>
        {workers.length > 1 && <RowMenu items={workers.slice(1).map((n) => ({ label: n.name, run: () => inspectNode(n.id) }))} />}
      </div> : <span className="hint">未分配</span>
    } },
    { title: '操作', width: 140, cell: (site) => {
      const cert = certificates.get(site.certificateId || '')
      const plan = plans.get(site.id)
      const available = sitePublication(publication, site, summary.data?.get(site.id)?.map((row) => row.nodeId))
      return <div className="row-actions">
        <LinkButton onClick={() => select(site, 'edit')}>编辑</LinkButton>
        {available.length > 0 && <LinkButton onClick={() => publish(site, available.map((machine) => machine.nodeId))}>
          {available.length === 1 ? publicationAction(available[0]) : '待发布项'}
        </LinkButton>}
        <RowMenu items={[
          { label: '部署与下线', run: () => select(site, 'deploy') },
          ...(site.httpsPort ? [{ label: '切换证书', run: () => select(site, 'routes', 'switch') }] : []),
          { label: plan?.autoPublish === 'pending' ? '签发进度' : cert ? '证书续签' : '申请证书', run: () => select(site, 'routes', 'issue') },
        ]} />
      </div>
    } },
  ]} />
  {lastPage > 0 && <div className="panel-toolbar">
    <span>{services.length} 个服务 · 第 {active + 1} / {lastPage + 1} 页</span>
    <Button disabled={!active} onClick={() => setPage(active - 1)}>上一页</Button>
    <Button disabled={active === lastPage} onClick={() => setPage(active + 1)}>下一页</Button>
  </div>}
  </>
}
