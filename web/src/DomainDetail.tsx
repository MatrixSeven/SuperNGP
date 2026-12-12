import { useState } from 'react'
import { Button, Switch } from '@arco-design/web-react'
import { fmt, ident, request, time, useResource } from './api'
import BlockIP, { type BlacklistData } from './BlockIP'
import type { Check } from './Certificates'
import { DetailLayout } from './DetailLayout'
import { DetailTrends } from './DetailTrends'
import { DomainStateDialog } from './DomainEntries'
import { domainEnabled, domainURL } from './domains'
import { EntryRoute } from './EntryListCells'
import { backendsFor } from './upstream-editor'
import Logs from './Logs'
import type { Cert, HostReport, Site, Upstream } from './models'
import { canPublish, sitePublication, type PublicationPlan } from './Publishing'
import { readReportRange, recentServerErrors, reportMinutes, reportWindows } from './report-windows'
import { routeURL, useHashRoute } from './router'
import { relevantDeployments, useServiceDeployments } from './ServiceDeployments'
import ReportTotals from './ReportTotals'
import { certificateHealth, deploymentState } from './service-health'
import { siteListeners } from './ServiceWorkspace'
import { Chip, Details, DomainActions, ErrorBox, Grid, PageTabs, Panel, Segments } from './ui'
import './service-traffic.css'

function DomainCertificate({ cert, host }: { cert: Cert; host: string }) {
  const checks = useResource((signal) => request<Check[]>('/certificates/' + ident(cert.id) + '/checks', 'GET', undefined, signal), [cert.id])
  const latest = checks.data?.filter((row) => row.scope === 'public' && row.domain === host)
    .sort((a, b) => Date.parse(b.time) - Date.parse(a.time))[0]
  return <>
    <ErrorBox error={checks.error} />
    <Details items={[
      ['证书', <a className="link-button" href={routeURL('certificates', { id: cert.id })}>{cert.name}</a>],
      ['签发时间', time(cert.issuedAt)],
      ['到期时间', time(cert.expiresAt)],
      ['最近公网 TLS 探测', latest ? (latest.ok ? '通过' : '失败') + ' · ' + time(latest.time) : '暂无探测'],
    ]} />
  </>
}

export default function DomainDetail({ site, cert, groups, publication, publish, saved, issue }: {
  site: Site
  cert?: Cert
  groups: Upstream[]
  publication: PublicationPlan[]
  publish: (site: Site, ids?: string[]) => void
  saved: () => void
  issue: (site: Site) => void
}) {
  const { params, setParams } = useHashRoute()
  const host = params.get('host') || ''
  const range = readReportRange(params.get('range'))
  const tab = params.get('tab') === 'logs' ? 'logs' : 'overview'
  const [toggle, setToggle] = useState<boolean>()
  const [receipt, setReceipt] = useState<Record<string, number>>({})
  const [blocking, setBlocking] = useState(false)
  const [added, setAdded] = useState(params.get('added') === '1')
  const deployments = useServiceDeployments(site.id, 8000, true)
  const hostReports = useResource((signal) => tab === 'overview' ?
    request<HostReport[]>('/reports?group=host&range=' + range, 'GET', undefined, signal) : Promise.resolve([]), [range, tab])
  const blacklist = useResource((signal) => tab === 'overview' ?
    request<BlacklistData>('/blacklist', 'GET', undefined, signal) : Promise.resolve(undefined), [tab])
  const report = hostReports.data?.find((row) => row.siteId === site.id && row.host === host.toLowerCase())
  const rows = relevantDeployments(deployments.data?.deployments)
  const pending = sitePublication(publication, site, rows.map((row) => row.nodeId))
  const publishable = pending.filter(canPublish)
  const rules = blacklist.data?.rules.filter((rule) => rule.siteId === site.id && rule.domain === host && !rule.deleted) || []
  const health = certificateHealth(site, cert)
  const enabled = site.enabled && domainEnabled(site, host)
  const active = rows.filter((row) => row.appliedPresent && row.appliedSite?.domains.includes(host) && domainEnabled(row.appliedSite, host))
  const affected = rows.filter((row) => row.desiredPresent && row.desiredSite?.domains.includes(host))
  const pendingToggle = Object.entries(receipt).filter(([id, revision]) =>
    !rows.some((row) => row.nodeId === id && row.appliedRevision >= revision))
  const failedToggle = pendingToggle.flatMap(([id, revision]) => rows.filter((row) => row.nodeId === id &&
    row.attemptedRevision === revision && row.applyError))
  const service = routeURL('services/detail', { id: site.id, from: location.hash })
  const reload = () => { saved(); deployments.reload() }

  if (!site.domains.includes(host)) return <DetailLayout title={host || '域名详情'} section="域名入口" from={params.get('from')} fallback="#domains">
    <ErrorBox error="此域名已不在服务配置中。" /><a href={service} className="link-button">{site.name}</a>
  </DetailLayout>

  return <DetailLayout title={host} section="域名入口" from={params.get('from')} fallback="#domains"
    tabs={<PageTabs label="域名详情" value={tab} items={[['overview', '概览'], ['logs', '访问日志']]} onChange={(tab) => setParams({ tab, status: undefined })} />} actions={<>
    {!!publishable.length && <Button type="primary" onClick={() => publish(site, publishable.map((plan) => plan.nodeId))}>发布配置</Button>}
    <Switch aria-label={host + ' 入口'} checked={enabled} disabled={!site.enabled} onChange={setToggle} />
  </>}>
    <div className="actions gap-top">
      <DomainActions domain={host} href={domainURL(site, host)} />
      <Chip tone={enabled ? 'good' : 'neutral'}>{enabled ? '入口已启用' : '入口已停用'}</Chip>
      <a className="link-button" href={service}>{site.name}</a>
      {host.startsWith('*.') && <span className="hint">泛域名入口</span>}
    </div>
    {(pending.length > 0 || health.tone === 'warn' || health.tone === 'bad' || !!report?.errors5xx) &&
      <div className={'health-banner ' + (report?.errors5xx ? 'bad' : 'warn')} role="status">
        {pending.length > 0 && <span>{pending.some((plan) => plan.action === 'sync') ? '已下发，等待机器回报' : `${publishable.length} 台有待发布的配置`}</span>}
        {(health.tone === 'warn' || health.tone === 'bad') && <a href={routeURL('services/detail', { id: site.id, tab: 'security', from: location.hash })} className="link-button">{health.label}</a>}
        {!!report?.errors5xx && <Button type="text" onClick={() => setParams(recentServerErrors(reportMinutes[range]))}>{fmt(report.errors5xx)} 条 5xx · 查看日志</Button>}
      </div>}
    {!!pendingToggle.length && <div className={'health-banner ' + (failedToggle.length ? 'bad' : 'warn')} role="status">
      {failedToggle.length ? <span>{failedToggle.map((row) => row.nodeName + ' · ' + row.applyError).join('；')}</span>
        : <span>域名入口变更已下发 · {pendingToggle.length} 台待生效</span>}
      <Button type="text" onClick={deployments.reload}>重新检查</Button>
    </div>}
    {added && <div className="health-banner" role="status">
      <span>① 已绑定服务</span>
      {cert ? <span>② 已关联证书</span> : <Button type="text" onClick={() => issue(site)}>② 申请证书</Button>}
      {publishable.length ? <Button type="text" onClick={() => publish(site, publishable.map((plan) => plan.nodeId))}>③ 发布到机器</Button>
        : <span>③ {pending.length ? '等待机器回报' : active.length ? '已生效' : '待分配机器'}</span>}
      <Button type="text" onClick={() => { setAdded(false); setParams({ added: undefined }, { replace: true }) }}>关闭</Button>
    </div>}
    {tab === 'logs' ? <Logs key={host} scope={{ kind: 'domain', id: site.id, host }} /> : <>
      <Panel title="入口与证书">
        <div className="actions"><span>{siteListeners(site) || '未设置监听'}</span><Chip tone={health.tone}>{health.label}</Chip></div>
        {cert && <DomainCertificate cert={cert} host={host} />}
      </Panel>
      <Panel title="访问统计" tools={<Segments value={range} items={reportWindows} onChange={(range) => setParams({ range })} />}>
        <ErrorBox error={hostReports.error} />
        {hostReports.loading ? <p className="hint">正在读取访问采样…</p> : <ReportTotals host={host} hostStats={report} minutes={reportMinutes[range]} />}
      </Panel>
      <DetailTrends id={site.id} host={host} range={range} />
      <Panel title="生效机器与路由目标" flush>
        <div className="panel-toolbar">草稿目标 <EntryRoute site={site} groups={groups} /></div>
        <ErrorBox error={deployments.error} />
        <Grid rows={active} rowKey={(row) => row.nodeId} loading={deployments.loading} empty="暂无生效机器" columns={[
          { title: '机器', cell: (row) => <a className="link-button" href={routeURL('nodes/detail', { id: row.nodeId, from: location.hash })}>{row.nodeName}</a> },
          { title: '状态', cell: (row) => { const state = deploymentState(row); return <Chip tone={state.tone}>{state.label}</Chip> } },
          { title: '生效目标', cell: (row) => row.appliedSite?.localIngress || row.appliedSite?.managedIngress
            ? '自定义入口，未获取目标地址' : row.appliedSite?.routes.length ? row.appliedSite.routes.map((route, index) => {
              const upstream = row.appliedUpstreams?.find((group) => group.id === route.upstreamId)
              const target = upstream ? backendsFor(upstream, row.nodeId).map((server) => server.address).join('、')
                : route.staticPaths?.[row.nodeId] || route.staticPath || route.target
              return <span key={route.path + index} className="subline">{route.path} → {target || '未获取生效目标'}</span>
            }) : '未获取生效目标' },
        ]} />
      </Panel>
      <Panel title="域名级 IP 黑名单" tools={
        <Button onClick={() => setBlocking(true)} disabled={blacklist.loading || !!blacklist.error || blacklist.data?.protectedHosts.includes(host)}>封禁 IP</Button>
      } flush>
        <ErrorBox error={blacklist.error} />
        <Grid rows={rules} loading={blacklist.loading} rowKey={(rule) => rule.id} empty="尚无域名级封禁" columns={[
          { title: 'IP / CIDR', cell: (rule) => <code>{rule.cidr}</code> },
          { title: '备注', cell: (rule) => rule.note || '—' },
          { title: '生效机器', cell: (rule) => Object.values(rule.nodes || {}).filter((row) => row.state === 'applied').length + ' 台' },
        ]} />
      </Panel>
    </>}
    {blocking && <BlockIP siteId={site.id} host={host} initialScope="domain" close={() => { setBlocking(false); blacklist.reload() }} />}
    {toggle !== undefined && <DomainStateDialog site={site} domain={host} enabled={toggle} machines={affected.map((row) => row.nodeName)}
      saved={(revisions) => { setReceipt(revisions); reload() }} close={() => setToggle(undefined)} />}
  </DetailLayout>
}
