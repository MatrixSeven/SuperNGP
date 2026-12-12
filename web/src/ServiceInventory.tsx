import { useState } from 'react'
import { Button } from '@arco-design/web-react'
import { IconRight } from '@arco-design/web-react/icon'
import type { Cert, HostReport, NodeRow, Report, Site, Upstream } from './models'
import { useDeploymentSummaries, type DeploymentSummary } from './ServiceDeployments'
import { deploymentState, siteStatus } from './service-health'
import { canPublish, publicationAction, sitePublication, type PublicationPlan } from './Publishing'
import { DomainActions, ErrorBox, Grid, LinkButton, RowMenu } from './ui'
import { routeURL } from './router'
import { DomainToggle } from './DomainEntries'
import { domainURL, hostReportKey, matchesRouteKind } from './domains'
import type { ReportRange } from './report-windows'
import { EntryCertificate, EntryMachines, EntryProtocol, EntryRoute, EntryTraffic, entryLogURL, entryServiceName } from './EntryListCells'
import { TagChips, type RowTags } from './Tags'

function SyncCell({ site, nodes, deployments = [], pending }: {
  site: Site; nodes: NodeRow[]; deployments?: DeploymentSummary[]; pending: boolean
}) {
  const states = deployments.map(deploymentState)
  const fallback = siteStatus(site, nodes)
  const failed = states.find((item) => item.tone === 'bad' || item.failure)
  const waiting = states.find((item) => item.tone === 'warn')
  const state = failed || (!site.enabled ? fallback : pending ? { label: '待发布', tone: 'warn' } as const
    : waiting || states.find((item) => item.tone === 'neutral') || states[0] ||
      (fallback.tone === 'good' ? { label: '待核对回报', tone: 'neutral' } as const : fallback))
  const label = failed ? failed.label === '草稿配置受阻' ? '配置异常' : '发布失败' : state.label
  const tone = failed ? 'bad' : state.tone
  return <span className={'entry-list-signal ' + tone} title={'failure' in state ? String(state.failure || '') : undefined}>
    {tone === 'good' && <i className="status-pin good" />}{label}
  </span>
}

type InventoryRow = { site: Site; domain?: string }

export default function ServiceInventory({
  range, services, nodes, reports, hostReports, certificates, upstreams, plans, select, inspect, inspectNode, publication, publish, loading,
  expanded, toggle, openDomain, saved, worker, tags,
}: {
  services: Site[]; nodes: NodeRow[]; reports: Map<string, Report>; hostReports: Map<string, HostReport>
  certificates: Map<string, Cert>; upstreams: Upstream[]; plans: Map<string, Cert>
  select: (site: Site, tab?: 'overview' | 'routes' | 'edit' | 'deploy', action?: 'issue' | 'switch') => void
  inspect: (id: string) => void
  inspectNode: (id: string) => void
  loading: boolean
  publication: PublicationPlan[]
  publish: (site: Site, nodeIds: string[]) => void
  expanded: ReadonlySet<string>
  toggle: (siteId: string) => void
  openDomain: (site: Site, domain: string) => void
  saved: () => void
  range: ReportRange
  worker: string
  tags: RowTags
}) {
  const [page, setPage] = useState(0)
  const pageSize = 15
  const lastPage = Math.max(0, Math.ceil(services.length / pageSize) - 1)
  const active = Math.min(page, lastPage)
  const visible = services.slice(active * pageSize, (active + 1) * pageSize)
  const rows: InventoryRow[] = visible.flatMap((site) => [
    { site },
    ...(expanded.has(site.id) ? [...new Set(site.domains)].map((domain) => ({ site, domain })) : []),
  ])
  const summary = useDeploymentSummaries(visible.map((site) => site.id))
  const targets = (site: Site) => nodes.filter((node) => site.nodeIds?.includes(node.id))
    .sort((a, b) => Number(b.id === worker) - Number(a.id === worker))

  return <>
    <ErrorBox error={summary.error} />
    <Grid rows={rows} loading={loading} rowKey={({ site, domain }) => domain ? hostReportKey(site.id, domain) : site.id}
      rowClassName={({ domain }) => domain ? 'entry-list-child' : 'entry-list-parent'}
      className="service-inventory" empty="暂无匹配的服务" paginate={false} columns={[
        { title: '服务 / 域名', width: '26%', cell: ({ site, domain }) => {
          if (domain) return <div className="entry-list-child-name entry-list-primary mono" title={domain}>
            <DomainActions domain={domain} href={domainURL(site, domain)}
              detailHref={routeURL('domains/detail', { site: site.id, host: domain, range, from: location.hash })} />
          </div>
          const first = site.domains[0]
          const name = entryServiceName(site)
          const same = first?.toLowerCase() === name.toLowerCase()
          const proxy = matchesRouteKind(site, 'proxy')
          const description = matchesRouteKind(site, 'static') && !proxy ? '静态站点'
            : site.routes.length ? '反向代理 · ' + site.routes.length + ' 条路由'
              : proxy ? '自定义反代' : site.redirectHttps ? 'HTTPS 跳转' : '入口配置'
          const open = expanded.has(site.id)
          const detail = routeURL('services/detail', { id: site.id, range, from: location.hash })
          return <div className="entry-list-tree">
            {site.domains.length > 1 && <button type="button" className="entry-list-expand"
              aria-label={(open ? '收起' : '展开') + site.name + '的域名'} aria-expanded={open} onClick={() => toggle(site.id)}>
              <IconRight aria-hidden="true" />
            </button>}
            <div className="entry-list-stack">
              {same && first ? <div className="entry-list-primary" title={first}>
                <DomainActions domain={first} href={domainURL(site, first)} detailHref={detail} />
              </div> : <a className="entry-list-primary entry-list-clip" title={site.name} href={detail}>{name}</a>}
              <div className="entry-list-inline entry-list-secondary" title={same ? description : site.domains.join('、')}>
                {same || !first ? <span className="entry-list-clip">{description}</span> :
                  <DomainActions domain={first} href={domainURL(site, first)}
                    suffix={site.domains.length > 1 ? <small className="entry-list-domain-count">+{site.domains.length - 1}</small> : undefined}
                    detailHref={routeURL('domains/detail', { site: site.id, host: first, range, from: location.hash })} />}
                {same && site.domains.length > 1 && <small className="entry-list-domain-count">{site.domains.length} 个域名</small>}
              </div>
              <TagChips rows={tags} target={site} />
            </div>
          </div>
        } },
        { title: '路由与协议', width: '24%', cell: ({ site, domain }) => domain ? null : <div className="entry-list-stack">
          <EntryRoute site={site} groups={upstreams} node={targets(site)[0]?.id} />
          <EntryProtocol site={site} />
        </div> },
        { title: '状态与证书', width: '15%', cell: ({ site, domain }) => {
          const deployments = summary.data?.get(site.id)
          if (domain) return <div className="entry-list-inline"><span className="entry-list-secondary">入口</span>
            <DomainToggle site={site} domain={domain} deployments={deployments} saved={() => { saved(); summary.reload() }} />
          </div>
          return <div className="entry-list-stack">
            <SyncCell site={site} nodes={targets(site)} deployments={deployments}
              pending={sitePublication(publication, site).some((plan) => plan.action === 'publish')} />
            <EntryCertificate site={site} cert={certificates.get(site.certificateId || '') || plans.get(site.id)} inspect={inspect} />
          </div>
        } },
        { title: '流量 / 错误', width: '13%', cell: ({ site, domain }) => <EntryTraffic
          report={domain ? hostReports.get(hostReportKey(site.id, domain)) : reports.get(site.id)}
          errorsURL={entryLogURL(range, site, domain, worker, true)} /> },
        { title: '目标机器', width: '11%', cell: ({ site, domain }) => domain ? null
          : <EntryMachines machines={targets(site)} inspect={inspectNode} fallback="未分配" /> },
        { title: '操作', width: 110, cell: ({ site, domain }) => {
          if (domain) return <div className="row-actions entry-list-actions">
            <LinkButton onClick={() => openDomain(site, domain)}>域名详情</LinkButton>
            <a className="link-button" href={entryLogURL(range, site, domain, worker)}>查日志</a>
          </div>
          const cert = certificates.get(site.certificateId || '')
          const plan = plans.get(site.id)
          const available = sitePublication(publication, site, summary.data?.get(site.id)?.map((row) => row.nodeId)).filter(canPublish)
          return <div className="row-actions entry-list-actions">
            <LinkButton onClick={() => select(site, 'edit')}>编辑</LinkButton>
            <RowMenu items={[
              { label: '服务详情', run: () => select(site) },
              { label: '设置标签', run: () => tags.catalog.setTarget(site) },
              { label: '查看日志', run: () => { location.hash = entryLogURL(range, site, undefined, worker) } },
              ...(site.httpsPort ? [{ label: '切换证书', run: () => select(site, 'routes', 'switch') }] : []),
              { label: plan?.autoPublish === 'pending' ? '签发进度' : cert ? '证书续签' : '申请证书', run: () => select(site, 'routes', 'issue') },
              ...(available.length > 0 ? [{ label: available.length === 1 ? publicationAction(available[0]) : '待发布项',
                run: () => publish(site, available.map((machine) => machine.nodeId)) }] : []),
              { label: '部署与下线', danger: true, run: () => select(site, 'deploy') },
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
