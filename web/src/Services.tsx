import { useState } from 'react'
import { Button } from '@arco-design/web-react'
import { IconPlus } from '@arco-design/web-react/icon'
import { request, useResource } from './api'
import { ErrorBox, Heading, LinkButton, Panel, Refresh } from './ui'
import { blankSite } from './models'
import type { AccessPolicy, Cert, HostReport, NodeRow, Report, Site, Upstream } from './models'
import { PublishDialog, sitePublication, usePublication } from './Publishing'
import SiteForm from './SiteForm'
import ServiceDetail, { type ServiceDetailTab } from './ServiceDetail'
import { routeURL, useHashRoute } from './router'
import { CertSheet } from './Certificates'
import ServiceInventory from './ServiceInventory'
import DomainEntries from './DomainEntries'
import DomainDetail from './DomainDetail'
import { matchesRouteKind } from './domains'
import type { RouteKindFilter } from './domains'
import { referencesPolicy } from './AccessPolicies'

type SiteFilter = 'all' | 'enabled' | 'disabled' | 'unassigned'

export default function Services() {
  const { page, params, navigate, setParams } = useHashRoute()
  const tab = page === 'domains' || page === 'domains/detail' ? 'domains' : 'sites'
  const detail = page === 'domains/detail' || page === 'services/detail'
  const hostRange = params.get('range') === '24h' ? '24h' : '1h'
  const selection = params.get(page === 'services/detail' ? 'id' : 'site') || ''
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
  const [receipt, setReceipt] = useState<{ site: string; revisions: Record<string, number> }>()
  const openNode = (id: string) => navigate('nodes/detail', { id, from: location.hash })
  const openSite = (site: Site, serviceTab: ServiceDetailTab = 'overview', certificateAction?: 'issue' | 'switch') =>
    navigate('services/detail', {
      id: site.id,
      tab: serviceTab === 'edit' ? 'routing' : serviceTab === 'routes' ? 'security' : serviceTab,
      edit: serviceTab === 'edit' ? '1' : undefined,
      from: location.hash,
      certificateAction,
    })
  const openDomain = (site: Site, host: string, added = false) =>
    navigate('domains/detail', { site: site.id, host, from: location.hash, added: added ? '1' : undefined })
  const publication = usePublication()
  const publicationPlans = publication.error ? [] : publication.data || []
  const openPublish = (nodeIds: string[], title: string, siteId?: string) => {
    if (nodeIds.length) setPublish({ title, nodeIds, siteId })
  }
  const startService = (service: Site, nodeIds = sitePublication(publicationPlans, service).map((plan) => plan.nodeId)) =>
    openPublish(nodeIds, '发布 ' + service.name, service.id)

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
    (signal) => tab === 'sites' && !detail ? request('/reports?range=1h&group=service', 'GET', undefined, signal) : Promise.resolve([]),
    [tab, detail],
    tab === 'sites' && !detail ? 30000 : 0,
  )
  const hostReports = useResource<HostReport[]>(
    (signal) => tab === 'domains' && !detail ? request('/reports?range=' + hostRange + '&group=host', 'GET', undefined, signal) : Promise.resolve([]),
    [tab, detail, hostRange],
    tab === 'domains' && !detail ? 30000 : 0,
  )
  const nodes = (workerState.data || []).filter((n) => n.status !== 'retired'),
    services = data?.sites || [],
    upstreams = data?.groups || [],
    filteredGroup = upstreams.find((u) => u.id === upstreamFilter)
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
      {!detail && <Heading title={tab === 'domains' ? '域名入口' : '代理服务'}>
        <Refresh click={refresh} loading={loading} />
        {tab === 'sites' && <Button type="primary" icon={<IconPlus />} onClick={() => setSite(blankSite())}>新建服务</Button>}
      </Heading>}
      <ErrorBox error={error || workerState.error || (tab === 'domains' ? hostReports.error : reports.error)} />

      {!detail && newDraft && <div role="status" className="health-banner warn">
        <span>服务草稿「{newDraft.name}」已保存</span>
        {sitePublication(publicationPlans, newDraft).length > 0 && <Button type="primary" onClick={() => startService(newDraft)}>查看待发布项</Button>}
        <LinkButton onClick={() => setNewDraft(undefined)}>关闭</LinkButton>
      </div>}

      {!detail && tab === 'sites' && (changedNodes.length || failedNodes.length || syncingNodes.length || blockedNodes.length) > 0 && (
        <div className={'health-banner ' + (failedNodes.length || blockedNodes.length ? 'bad' : 'warn')} role="status">
          <span>{[
            changedNodes.length && `${changedNodes.length} 台待发布`,
            syncingNodes.length && `${syncingNodes.length} 台待生效`,
            failedNodes.length && `${failedNodes.length} 台发布失败`,
            blockedNodes.length && `${blockedNodes.length} 台发布受阻`,
          ].filter(Boolean).join(' · ')}</span>
          <LinkButton onClick={() => navigate('nodes', { tab: 'publish' })}>配置发布</LinkButton>
        </div>
      )}

      {detail ? current ? page === 'services/detail' ?
        <ServiceDetail key={current.id} site={current} nodes={nodes}
          allNodes={workerState.data || []} groups={upstreams} certificates={certificates} policies={data?.policies || []}
          inspectNode={openNode} saved={refresh} publication={publicationPlans} publish={startService}
          revisions={receipt?.site === current.id ? receipt.revisions : undefined}
          close={() => navigate('services')} />
        : <DomainDetail key={current.id + ':' + params.get('host')} site={current} groups={upstreams}
          cert={certById.get(current.certificateId || '')} publication={publicationPlans} publish={startService}
          saved={refresh} issue={(s) => openSite(s, 'routes', 'issue')} />
        : loading ? <p className="hint">正在读取配置…</p> : !error && <p className="note">此服务已不存在。</p>
      : tab === 'domains' ? (
        <DomainEntries sites={services} nodes={nodes} upstreams={upstreams} reports={hostReports.data || []}
          certs={certById} edit={(s) => openSite(s, 'edit')} inspect={setCertFocus} saved={refresh}
          loading={loading} inspectNode={openNode} publication={publicationPlans} publish={startService}
          open={openDomain} range={hostRange}
          create={(domain) => setSite({ ...blankSite(), name: domain, domains: [domain] })} />
      ) : (
          <Panel title="服务清单" flush>
            <div className="panel-toolbar">
              <input className="compact-select" type="search" aria-label="搜索服务" placeholder="搜索服务名或域名"
                value={search} onChange={(e) => setParams({ q: e.target.value }, { replace: true })} />
              <select className="compact-select" aria-label="服务状态筛选" value={siteFilter}
                onChange={(e) => setParams({ state: e.target.value })}>
                <option value="all">全部状态 ({counts.all})</option>
                <option value="enabled">已启用 ({counts.enabled})</option>
                <option value="disabled">已停用 ({counts.disabled})</option>
                <option value="unassigned">未分配 ({counts.unassigned})</option>
              </select>
              <select className="compact-select" aria-label="服务类型筛选" value={kindFilter}
                onChange={(e) => setParams({ kind: e.target.value })}>
                <option value="all">全部类型</option>
                <option value="static">静态资源</option>
                <option value="proxy">反向代理</option>
              </select>
              <select className="compact-select" aria-label="筛选机器" value={workerFilter}
                onChange={(e) => setParams({ worker: e.target.value })}>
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
              <LinkButton onClick={() => setParams({ worker: undefined, upstream: undefined, policy: undefined, from: undefined })}>清除筛选</LinkButton>
              <a className="link-button" href={workerFilter ? routeURL('nodes', { focus: workerFilter })
                : upstreamFilter ? routeURL('upstreams', { q: filteredGroup?.name })
                : routeURL('security', { tab: 'policies' })}>{workerFilter ? '返回机器管理' : '返回来源页'}</a>
            </div>}
            <ServiceInventory services={visibleServices} nodes={nodes} reports={reports.data || []}
              certificates={certById} upstreams={upstreams} plans={plans} select={openSite} inspect={setCertFocus} inspectNode={openNode}
              loading={loading} publication={publicationPlans} publish={startService} />
          </Panel>
      )}

      {site && <SiteForm initial={site} nodes={workerState.data || []} upstreams={upstreams} certs={certificates}
        policies={data?.policies || []} close={() => setSite(undefined)} saved={(record) => {
          setSite(undefined); refresh()
          if (tab === 'domains' && record.domains[0]) openDomain(record, record.domains[0], true)
          else setNewDraft(record)
        }} />}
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
      {publish && <PublishDialog {...publish} close={() => setPublish(undefined)} saved={(revisions) => {
        if (publish.siteId) setReceipt({ site: publish.siteId, revisions })
        setNewDraft(undefined); refresh()
      }} />}
    </>
  )
}
