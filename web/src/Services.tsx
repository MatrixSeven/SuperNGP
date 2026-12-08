import { useState } from 'react'
import { Button } from '@arco-design/web-react'
import { IconPlus } from '@arco-design/web-react/icon'
import { request, useResource } from './api'
import { Chip, ErrorBox, Grid, Heading, LinkButton, Panel, Refresh, Segments } from './ui'
import { blankSite } from './models'
import type { AccessPolicy, Cert, HostReport, NodeRow, Report, Site, Upstream } from './models'
import { NodeSheet } from './NodeSheet'
import { PublishDialog, sitePublication, usePublication } from './Publishing'
import SiteForm from './SiteForm'
import ServiceDetail, { type ServiceDetailTab } from './ServiceDetail'
import PublishCenter from './PublishCenter'
import { routeURL, useHashRoute } from './router'
import { CertSheet } from './Certificates'
import ServiceInventory from './ServiceInventory'
import Upstreams from './Upstreams'
import DomainEntries from './DomainEntries'
import { matchesRouteKind } from './domains'
import type { RouteKindFilter } from './domains'
import AccessPolicies, { referencesPolicy } from './AccessPolicies'

type ServiceTab = 'domains' | 'sites' | 'upstreams' | 'access' | 'publish'
type SiteFilter = 'all' | 'enabled' | 'disabled' | 'unassigned'

export default function Services() {
  const { page, params, navigate, setParams } = useHashRoute()
  const key = params.get('tab')
  const tab = (page === 'domains' || page === 'upstreams' ? page
    : key && ['domains', 'sites', 'upstreams', 'access', 'publish'].includes(key) ? key : 'sites') as ServiceTab
  const accessView = params.get('view') === 'legacy' ? 'separate' : 'shared'
  const selection = params.get('site') || ''
  const workerFilter = params.get('worker') || ''
  const policyFilter = params.get('policy') || ''
  const upstreamFilter = params.get('upstream') || ''
  const siteFilter = (params.get('state') || 'all') as SiteFilter
  const kindFilter = (params.get('kind') || 'all') as RouteKindFilter
  const search = params.get('q') || ''
  const [site, setSite] = useState<Site>()
  const [certFocus, setCertFocus] = useState('')
  const [publish, setPublish] = useState<{ title: string; nodeIds: string[]; siteId?: string }>()
  const [newDraft, setNewDraft] = useState<Site>()
  const focus = params.get('focus') || ''
  const openNode = (focus: string, nodeTab?: 'publish') => setParams({ focus, nodeTab })
  const openSite = (site: Site, serviceTab: ServiceDetailTab = 'overview', certificateAction?: 'issue' | 'switch', serviceAction?: 'access') =>
    setParams({ tab, site: site.id, serviceTab, certificateAction, serviceAction })
  const publication = usePublication()
  const publicationPlans = publication.error ? [] : publication.data || []
  const publishable = publicationPlans.filter((plan) => plan.token)
  const openPublish = (nodeIds: string[], title: string, siteId?: string) => {
    if (nodeIds.length) setPublish({ title, nodeIds, siteId })
  }
  const startBatch = () => openPublish(publishable.map((plan) => plan.nodeId), '批量发布与同步')
  const startService = (service: Site, nodeIds = sitePublication(publicationPlans, service).map((plan) => plan.nodeId)) =>
    openPublish(nodeIds, service.name + ' · 机器配置', service.id)

  const { data, error, loading, reload } = useResource(
    async (s) => {
      const [sites, groups, certs, policies] = await Promise.all([
        request<Site[]>('/services?view=summary', 'GET', undefined, s),
        request<Upstream[]>('/upstreams', 'GET', undefined, s),
        request<Cert[]>('/certificates', 'GET', undefined, s),
        request<AccessPolicy[]>('/access-policies', 'GET', undefined, s),
      ])
      return { sites, groups, certs, policies }
    },
    [],
  )
  const workerState = useResource((signal) => request<NodeRow[]>('/nodes?view=summary', 'GET', undefined, signal), [], 20000)
  const reports = useResource<Report[]>(
    (signal) => tab === 'sites' ? request('/reports?range=1h&group=service', 'GET', undefined, signal) : Promise.resolve([]),
    [tab],
    tab === 'sites' ? 30000 : 0,
  )
  const hostReports = useResource<HostReport[]>(
    (signal) => tab === 'domains' ? request('/reports?range=1h&group=host', 'GET', undefined, signal) : Promise.resolve([]),
    [tab],
    tab === 'domains' ? 30000 : 0,
  )
  const nodes = (workerState.data || []).filter((n) => n.status !== 'retired'),
    services = data?.sites || [],
    upstreams = data?.groups || [],
    filteredGroup = upstreams.find((u) => u.id === upstreamFilter),
    focused = workerState.data?.find((n) => n.id === focus)
  const certificates = data?.certs || []
  const certById = new Map(certificates.map((cert) => [cert.id, cert]))
  const plans = new Map(certificates.flatMap((cert) => cert.siteId ? [[cert.siteId, cert] as const] : []))
  const focusedCert = certById.get(certFocus)

  const failedNodes = publicationPlans.filter((plan) => plan.applyError)
  const changedNodes = publicationPlans.filter((plan) => plan.action === 'publish')
  const syncingNodes = publicationPlans.filter((plan) => plan.action === 'sync')
  const blockedNodes = publicationPlans.filter((plan) => plan.action === 'blocked')

  const counts = {
    all: services.length,
    enabled: services.filter((s) => s.enabled).length,
    disabled: services.filter((s) => !s.enabled).length,
    unassigned: services.filter((s) => !s.nodeIds?.length).length,
  }

  const visibleServices = services.filter((s) => {
    if (!matchesRouteKind(s, kindFilter)) return false
    if (siteFilter === 'enabled' && !s.enabled) return false
    if (siteFilter === 'disabled' && s.enabled) return false
    if (siteFilter === 'unassigned' && s.nodeIds?.length) return false
    if (workerFilter && !s.nodeIds?.includes(workerFilter)) return false
    if (policyFilter && !referencesPolicy(s, policyFilter)) return false
    if (upstreamFilter && !s.routes.some((r) => r.upstreamId === upstreamFilter)) return false
    if (search.trim()) {
      const q = search.trim().toLowerCase()
      if (![s.name, ...s.domains].join(' ').toLowerCase().includes(q)) return false
    }
    return true
  })
  const current = services.find((s) => s.id === selection)
  const refresh = () => {
    reload()
    publication.reload()
    workerState.reload()
    if (tab === 'sites') reports.reload()
    if (tab === 'domains') hostReports.reload()
  }

  return (
    <>
      <Heading title={page === 'domains' ? '域名入口' : page === 'upstreams' ? '上游服务' : '流量与入口'}>
        {tab !== 'upstreams' && <Refresh click={refresh} loading={loading} />}
        {tab !== 'publish' && publishable.length > 0 && <Button onClick={startBatch}>批量发布（{publishable.length}）</Button>}
        {tab === 'sites' && (
          <Button type="primary" icon={<IconPlus />} onClick={() => setSite(blankSite())}>
            新建服务
          </Button>
        )}
      </Heading>
      <ErrorBox error={error || workerState.error || (tab === 'domains' ? hostReports.error : tab === 'sites' ? reports.error : undefined)} />
      {tab !== 'publish' && publication.error && <ErrorBox error={'读取发布状态失败：' + publication.error} />}

      {newDraft && <div role="status" className="health-banner warn">
        <span>服务草稿「{newDraft.name}」已保存</span>
        {sitePublication(publicationPlans, newDraft).length > 0 && <Button type="primary" onClick={() => startService(newDraft)}>查看待发布项</Button>}
        <LinkButton onClick={() => setNewDraft(undefined)}>关闭</LinkButton>
      </div>}

      {tab !== 'publish' && (changedNodes.length || failedNodes.length || syncingNodes.length || blockedNodes.length) > 0 && (
        <div className={'health-banner ' + (failedNodes.length || blockedNodes.length ? 'bad' : 'warn')} role="status">
          <span>{[
            changedNodes.length && `${changedNodes.length} 台有草稿变更`,
            syncingNodes.length && `${syncingNodes.length} 台等待生效`,
            failedNodes.length && `${failedNodes.length} 台应用失败`,
            blockedNodes.length && `${blockedNodes.length} 台发布受阻`,
          ].filter(Boolean).join(' · ')}</span>
          <LinkButton onClick={() => navigate('services', { tab: 'publish' })}>查看机器发布状态</LinkButton>
        </div>
      )}

      {page === 'services' && <div className="tabs-line">
        <Segments
          value={tab}
          onChange={(next) => setParams({ tab: next, site: undefined, serviceTab: undefined, worker: undefined, policy: undefined, upstream: undefined, q: undefined, view: undefined })}
          items={[
            ['domains', '域名入口'],
            ['sites', `服务清单 (${services.length})`],
            ['upstreams', `上游服务 (${upstreams.length})`],
            ['access', '访问控制 / 白名单'],
            ['publish', '配置发布'],
          ]}
        />
      </div>}

      {tab === 'domains' ? (
        <DomainEntries sites={services} nodes={nodes} upstreams={upstreams} reports={hostReports.data || []}
          certs={certById} edit={(s) => openSite(s, 'edit')} inspect={setCertFocus} saved={refresh}
          inspectNode={openNode} publication={publicationPlans} publish={startService}
          issue={(s) => openSite(s, 'routes', 'issue')}
          create={(domain) => setSite({ ...blankSite(), name: domain, domains: [domain] })} />
      ) : tab === 'upstreams' ? (
        <Upstreams embedded saved={refresh} />
      ) : tab === 'access' ? (
        <>
          <div className="tabs-line">
            <Segments value={accessView} onChange={(v) => setParams({ tab: 'access', view: v === 'separate' ? 'legacy' : undefined })} items={[['shared', '策略组'], ['separate', '站点独立规则']]} />
          </div>
          <p className="note">推荐使用可复用的策略组。同一服务只能配置一种站点级规则；路由级策略优先于站点的默认规则。</p>
          {accessView === 'shared' ? <AccessPolicies policies={data?.policies || []} services={services} reload={refresh} /> : (
        <Panel title="Nginx IP 黑白名单" flush>
          <div className="panel-toolbar">
            <span className="hint">选择服务配置 IPv4、IPv6 或 CIDR，保存规则后可立即下发并查看机器回报。</span>
          </div>
          <Grid rows={services} rowKey={(s) => s.id} empty="尚无服务" columns={[
            {
              title: '服务 / 域名',
              cell: (s) => <><b>{s.name}</b><small className="subline">{s.domains.join('、')}</small></>,
            },
            {
              title: '规则草稿',
              cell: (s) => s.ipAccess && s.ipAccess.mode !== 'off' ? (
                <Chip tone={s.ipAccess.mode === 'allow' ? 'good' : 'warn'}>
                  {s.ipAccess.mode === 'allow' ? '白名单' : '黑名单'} · {s.ipAccess.addresses.length} 条
                </Chip>
              ) : <Chip>关闭</Chip>,
            },
            {
              title: '客户端 IP 来源',
              cell: (s) => s.ipAccess?.sourceHeader || 'Nginx 直连 IP',
            },
            {
              title: '操作',
              cell: (s) => (
                <div className="actions">
                  <Button type="primary" size="mini" onClick={() => openSite(s, 'overview', undefined, 'access')}>配置黑白名单</Button>
                  <LinkButton onClick={() => openSite(s, 'deploy')}>查看发布回报</LinkButton>
                </div>
              ),
            },
          ]} />
        </Panel>
          )}
        </>
      ) : tab === 'sites' ? (
        <>
          <Panel title="服务清单" flush>
            <div className="panel-toolbar">
              <input className="compact-select" type="search" aria-label="搜索服务" placeholder="搜索服务名或域名"
                value={search} onChange={(e) => setParams({ tab: 'sites', q: e.target.value }, { replace: true })} />
              <select className="compact-select" aria-label="服务状态筛选" value={siteFilter}
                onChange={(e) => setParams({ tab: 'sites', state: e.target.value })}>
                <option value="all">全部状态 ({counts.all})</option>
                <option value="enabled">已启用 ({counts.enabled})</option>
                <option value="disabled">已停用 ({counts.disabled})</option>
                <option value="unassigned">未分配 ({counts.unassigned})</option>
              </select>
              <select className="compact-select" aria-label="服务类型筛选" value={kindFilter}
                onChange={(e) => setParams({ tab: 'sites', kind: e.target.value })}>
                <option value="all">全部类型</option>
                <option value="static">静态资源</option>
                <option value="proxy">反向代理</option>
              </select>
              <select className="compact-select" aria-label="筛选机器" value={workerFilter}
                onChange={(e) => setParams({ tab: 'sites', worker: e.target.value })}>
                <option value="">全部机器</option>
                {nodes.map((node) => <option key={node.id} value={node.id}>{node.name}</option>)}
              </select>
            </div>
            {(workerFilter || policyFilter || upstreamFilter) && <div className="panel-toolbar filter-context">
              <span>当前筛选：{[
                workerFilter && '机器「' + (nodes.find((n) => n.id === workerFilter)?.name || workerFilter) + '」承载的服务',
                upstreamFilter && '上游「' + (filteredGroup?.name || upstreamFilter) + '」',
                policyFilter && '策略组「' + (data?.policies.find((p) => p.id === policyFilter)?.name || policyFilter) + '」',
              ].filter(Boolean).join(' · ')}</span>
              <LinkButton onClick={() => setParams({ tab: 'sites', worker: undefined, upstream: undefined, policy: undefined, from: undefined })}>清除筛选</LinkButton>
              <a className="link-button" href={workerFilter ? routeURL('nodes', { focus: workerFilter })
                : upstreamFilter ? routeURL('services', { tab: 'upstreams', q: filteredGroup?.name })
                : routeURL('services', { tab: 'access' })}>{workerFilter ? '返回机器管理' : '返回来源页'}</a>
            </div>}
            <ServiceInventory services={visibleServices} nodes={nodes} reports={reports.data || []}
              certificates={certById} upstreams={upstreams} plans={plans} select={openSite} inspect={setCertFocus} inspectNode={openNode}
              publication={publicationPlans} publish={startService} />
          </Panel>
        </>
      ) : <PublishCenter nodes={nodes} publication={publication} inspect={(id) => openNode(id, 'publish')}
        publish={openPublish} batch={startBatch} />}

      {site && <SiteForm initial={site} nodes={workerState.data || []} upstreams={upstreams} certs={certificates}
        policies={data?.policies || []} close={() => setSite(undefined)} saved={(record) => {
          setSite(undefined); refresh()
          setNewDraft(record)
        }} />}
      {current && <ServiceDetail key={current.id + ':' + (params.get('certificateAction') || '') + ':' + (params.get('serviceAction') || '')}
        site={current} sites={services} nodes={nodes} allNodes={workerState.data || []} groups={upstreams} certificates={certificates}
        policies={data?.policies || []} inspectNode={openNode} saved={refresh} publication={publicationPlans} publish={startService}
        close={() => setParams({ site: undefined, serviceTab: undefined, certificateAction: undefined, serviceAction: undefined })} />}
      {focusedCert && (
        <CertSheet
          key={focusedCert.id}
          cert={focusedCert}
          sites={services}
          nodes={nodes}
          close={() => setCertFocus('')}
          saved={refresh}
        />
      )}
      {publish && <PublishDialog {...publish} close={() => setPublish(undefined)} saved={() => { setNewDraft(undefined); refresh() }} />}
      {focused && <NodeSheet key={focused.id} node={focused} sites={services} saved={refresh} close={() => setParams({ focus: undefined, nodeTab: undefined })} />}
    </>
  )
}
