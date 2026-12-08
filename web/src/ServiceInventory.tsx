import { useState } from 'react'
import { Button } from '@arco-design/web-react'
import { fmt } from './api'
import type { Cert, NodeRow, Report, Site } from './models'
import { useDeploymentSummaries } from './ServiceDeployments'
import type { DeploymentSummary, useServiceDeployments } from './ServiceDeployments'
import { certificateDates, certificateHealth, routeFlags, siteStatus } from './service-health'
import { Chip, DomainActions, Grid, LinkButton } from './ui'

type DeploymentResource = ReturnType<typeof useServiceDeployments>

function SyncCell({ site, nodes, deployments = [] }: { site: Site; nodes: NodeRow[]; deployments?: DeploymentSummary[] }) {
  const base = siteStatus(site, nodes)
  if (base.tone !== 'good') return <Chip tone={base.tone}>{base.label}</Chip>

  const assigned = deployments.filter((item) => item.assigned)
  if (assigned.some((item) => item.draftError))
    return <Chip tone="bad">配置有错误</Chip>
  if (assigned.some((item) => item.status === 'draft'))
    return <Chip tone="warn">草稿待发布</Chip>
  if (assigned.length && assigned.every((item) => item.appliedPresent && item.draftMatchesApplied))
    return <Chip tone="good">已生效</Chip>
  return <Chip tone={assigned.length ? 'warn' : 'neutral'}>{assigned.length ? '等待生效' : '待核对回报'}</Chip>
}

function referenceURL(site: Site, domain: string) {
  if (!/^[a-z\d.-]+$/i.test(domain)) return
  const port = site.httpsPort || site.httpPort
  if (port) return (site.httpsPort ? 'https://' : 'http://') + domain + (
    port === (site.httpsPort ? 443 : 80) ? '' : ':' + port
  ) + '/'
}

export default function ServiceInventory({
  services, nodes, reports, certificates, plans, current, deployments, select, edit, manage, issue, inspect, switchCertificate,
}: {
  services: Site[]; nodes: NodeRow[]; reports: Report[];
  certificates: Map<string, Cert>; plans: Map<string, Cert>;
  current?: string; deployments: DeploymentResource;
  select: (id: string) => void; edit: (site: Site) => void; manage: (site: Site) => void;
  issue: (site: Site) => void; inspect: (id: string) => void; switchCertificate: (site: Site) => void;
}) {
  const [page, setPage] = useState(0)
  const pageSize = 15
  const lastPage = Math.max(0, Math.ceil(services.length / pageSize) - 1)
  const active = Math.min(page, lastPage)
  const visible = services.slice(active * pageSize, (active + 1) * pageSize)
  const summary = useDeploymentSummaries(visible.filter((site) => current !== site.id).map((site) => site.id))
  const reportMap = new Map(reports.map((item) => [item.id, item]))
  const targets = (site: Site) => nodes.filter((node) => site.nodeIds?.includes(node.id))

  return <>
  <Grid rows={visible} rowKey={(site) => site.id} className="service-inventory" empty="暂无匹配的服务" paginate={false} columns={[
    { title: '服务 / 域名', cell: (site) => (
      <div className={'inventory-site' + (site.id === current ? ' selected' : '')}>
        <LinkButton onClick={() => select(site.id)}>{site.name}</LinkButton>
        <div className="subline">
          {site.domains.map((domain, index) => index === 0
            ? <DomainActions key={domain} domain={domain} href={referenceURL(site, domain)} />
            : <span key={domain} className="inventory-domain">{domain}</span>)}
        </div>
      </div>
    ) },
    { title: '运行与同步态', cell: (site) => <SyncCell site={site} nodes={targets(site)}
      deployments={site.id === current ? deployments.data?.deployments : summary.data?.get(site.id)} /> },
    { title: '协议与路由', cell: (site) => (
      <div className="inventory-protocol">
        <div className="inline-badges">
          {!!site.httpPort && <Chip>HTTP {site.httpPort}</Chip>}
          {!!site.httpsPort && <Chip tone="blue">HTTPS {site.httpsPort}</Chip>}
          {!!site.httpsPort && site.http2 && <Chip tone="blue">H2</Chip>}
          {site.ipv6 && <Chip tone="blue">双栈</Chip>}
        </div>
        <div className="inline-badges">
          {site.routes.slice(0, 2).map((route, i) => <Chip key={route.path + i}>{[route.path, ...routeFlags(route)].join(' · ')}</Chip>)}
          {site.routes.length > 2 && <span className="hint">+{site.routes.length - 2} 条</span>}
        </div>
      </div>
    ) },
    { title: '证书健康', cell: (site) => {
      const cert = certificates.get(site.certificateId || '') || plans.get(site.id)
      const health = certificateHealth(site, cert)
      const badge = <Chip tone={health.tone}>{health.label}</Chip>
      return cert ? <span title={certificateDates(cert)}><LinkButton onClick={() => inspect(cert.id)}>{badge}</LinkButton></span> : badge
    } },
    { title: '近 1 小时流量', cell: (site) => {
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
    { title: '目标 Worker', cell: (site) => {
      const workers = targets(site)
      return workers.length ? <div className="inventory-targets">
        {workers.slice(0, 2).map((node) => <span key={node.id} className="target-worker" title={node.name}><i className={'status-pin ' + (node.status === 'online' ? 'good' : node.status === 'offline' ? 'bad' : 'warn')} />{node.name}</span>)}
        {workers.length > 2 && <span title={workers.slice(2).map((node) => node.name).join('、')}>+{workers.length - 2}</span>}
      </div> : <span className="hint">未分配</span>
    } },
    { title: '操作', cell: (site) => {
      const cert = certificates.get(site.certificateId || '')
      const plan = plans.get(site.id)
      return <div className="actions inventory-actions">
        <LinkButton onClick={() => edit(site)}>编辑</LinkButton>
        {site.httpsPort > 0 && <LinkButton onClick={() => switchCertificate(site)}>切换证书</LinkButton>}
        <LinkButton onClick={() => issue(site)}>
          {plan?.autoPublish === 'pending' ? '签发进度' : cert ? '证书续签' : '申请证书'}
        </LinkButton>
        <LinkButton onClick={() => manage(site)}>部署与下线</LinkButton>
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
