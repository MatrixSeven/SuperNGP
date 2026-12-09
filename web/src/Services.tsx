import { useState } from 'react'
import { Button } from '@arco-design/web-react'
import { IconPlus, IconTag } from '@arco-design/web-react/icon'
import { request, useResource } from './api'
import { ErrorBox, FilterBar, Heading, LinkButton, Panel, Refresh, Segments } from './ui'
import { blankSite } from './models'
import type { AccessPolicy, Cert, HostReport, NodeRow, Report, Site, Upstream } from './models'
import { canPublish, PublishDialog, sitePublication, usePublication } from './Publishing'
import SiteForm from './SiteForm'
import ServiceDetail, { type ServiceDetailTab } from './ServiceDetail'
import { routeURL, useHashRoute } from './router'
import { CertSheet } from './Certificates'
import ServiceInventory from './ServiceInventory'
import DomainEntries, { AddDomain } from './DomainEntries'
import DomainDetail from './DomainDetail'
import { domainEnabled, domainEntries, hostReportKey, matchesRouteKind } from './domains'
import type { RouteKindFilter } from './domains'
import { referencesPolicy } from './AccessPolicies'
import { certificateHealth, siteStatus } from './service-health'
import { trafficSeverity } from './EntryListCells'
import { TagDialogs, TagFilter, useTagCatalog } from './Tags'

type SiteFilter = 'all' | 'enabled' | 'disabled' | 'unassigned' | 'issues' | 'expiring' | 'http'

export default function Services() {
  const { page, params, navigate, setParams } = useHashRoute()
  const tab = page === 'domains/detail' || page === 'services' && params.get('view') === 'domains' ? 'domains' : 'sites'
  const detail = page === 'domains/detail' || page === 'services/detail'
  const tags = useTagCatalog('site', !detail)
  const tag = params.get('tag') || ''
  const filterTag = (id: string) => setParams({ tag: id || undefined })
  const rowTags = { catalog: tags, filter: filterTag }
  const requestedRange = params.get('range')
  const range = requestedRange === '24h' || requestedRange === '7d' ? requestedRange : '1h'
  const selection = params.get(page === 'services/detail' ? 'id' : 'site') || ''
  const workerFilter = params.get('worker') || ''
  const policyFilter = params.get('policy') || ''
  const upstreamFilter = params.get('upstream') || ''
  const siteFilter = (params.get('state') || 'all') as SiteFilter
  const kindFilter = (params.get('kind') || 'all') as RouteKindFilter
  const search = params.get('q') || ''
  const root = params.get('root') || ''
  const [site, setSite] = useState<Site>()
  const [addingDomain, setAddingDomain] = useState(false)
  const [expanded, setExpanded] = useState<Set<string>>(() => new Set())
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
  const startService = (service: Site, nodeIds = sitePublication(publicationPlans, service).filter(canPublish).map((plan) => plan.nodeId)) =>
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
  const needServices = tab === 'sites' && !detail
  const needHosts = !detail && (tab === 'domains' || expanded.size > 0)
  const reportInterval = range === '1h' ? 30000 : range === '24h' ? 60000 : 0
  const reports = useResource<Report[]>(
    (signal) => needServices ? request('/reports?range=' + range + '&group=service', 'GET', undefined, signal) : Promise.resolve([]),
    [needServices, range],
    needServices ? reportInterval : 0,
  )
  const hostReports = useResource<HostReport[]>(
    (signal) => needHosts ? request('/reports?range=' + range + '&group=host', 'GET', undefined, signal) : Promise.resolve([]),
    [needHosts, range],
    needHosts ? reportInterval : 0,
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

  const allDomains = domainEntries(services)
  const rootCounts = new Map<string, number>()
  for (const entry of allDomains) rootCounts.set(entry.root, (rootCounts.get(entry.root) || 0) + 1)
  const roots = [...rootCounts].sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0]))
  const byService = new Map((reports.data || []).map((row) => [row.id, row]))
  const byDomain = new Map((hostReports.data || []).map((row) => [hostReportKey(row.siteId, row.host), row]))
  const scoped = services.filter((s) => matchesRouteKind(s, kindFilter) &&
    (!workerFilter || s.nodeIds?.includes(workerFilter)) && (!policyFilter || referencesPolicy(s, policyFilter)) &&
    (!upstreamFilter || s.routes.some((r) => r.upstreamId === upstreamFilter)))
  const query = search.trim().toLowerCase()
  const matchesState = (s: Site, enabled: boolean, report?: Report | HostReport) => {
    switch (siteFilter) {
      case 'enabled': return enabled
      case 'disabled': return !enabled
      case 'unassigned': return !s.nodeIds?.length
      case 'http': return !!s.httpPort && !s.httpsPort
      case 'expiring': {
        const expires = Date.parse(certById.get(s.certificateId || '')?.expiresAt || '') - Date.now()
        return expires > 0 && expires <= 30 * 86400000
      }
      case 'issues': {
        const cert = certificateHealth(s, certById.get(s.certificateId || ''))
        const status = siteStatus(s, nodes.filter((node) => s.nodeIds?.includes(node.id)))
        return sitePublication(publicationPlans, s).length > 0 || [cert.tone, status.tone].some((tone) => tone === 'bad' || tone === 'warn') ||
          (!!s.httpsPort && !s.certificateId) || trafficSeverity(report) === 'bad'
      }
      default: return true
    }
  }
  const visibleServices = scoped.filter((s) => (!tag || tags.bindings[s.id]?.includes(tag)) && (!query || [s.name, ...s.domains].some((text) => text.toLowerCase().includes(query))) &&
    matchesState(s, s.enabled, byService.get(s.id)))
  const visibleDomains = domainEntries(scoped).filter((entry) => (!tag || tags.bindings[entry.site.id]?.includes(tag)) && (!root || entry.root === root) &&
    (!query || [entry.site.name, entry.domain].some((text) => text.toLowerCase().includes(query))) &&
    matchesState(entry.site, domainEnabled(entry.site, entry.domain), byDomain.get(entry.id)))
  const listKey = JSON.stringify([search, workerFilter, policyFilter, upstreamFilter, siteFilter, kindFilter, tab === 'domains' ? root : '', tag])
  const current = services.find((s) => s.id === selection)
  const refresh = () => {
    reload()
    publication.reload()
    workerState.reload()
    if (needServices) reports.reload()
    if (needHosts) hostReports.reload()
  }

  return (
    <>
      {!detail && <Heading title="服务与域名">
        <Refresh click={() => { refresh(); tags.reload() }} loading={loading} />
        <Button icon={<IconTag />} onClick={() => tags.setManaging(true)}>管理标签</Button>
        {tab === 'sites' && <Button type="primary" icon={<IconPlus />} onClick={() => setSite(blankSite())}>新建服务</Button>}
        {tab === 'domains' && <Button type="primary" icon={<IconPlus />} onClick={() => setAddingDomain(true)}>快速添加域名</Button>}
      </Heading>}
      <ErrorBox error={error || workerState.error || (needServices && reports.error) || (needHosts && hostReports.error) || undefined} />

      {!detail && newDraft && <div role="status" className="health-banner warn">
        <span>服务草稿「{newDraft.name}」已保存</span>
        {sitePublication(publicationPlans, newDraft).some(canPublish) && <Button type="primary" onClick={() => startService(newDraft)}>发布配置</Button>}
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
      : (
        <Panel flush>
          <div className="panel-toolbar entry-list-views">
            <Segments value={tab} onChange={(value) => setParams({ view: value === 'domains' ? 'domains' : undefined })} items={[
              ['sites', '按服务聚合 (' + services.length + ')'],
              ['domains', '按域名展开 (' + allDomains.length + ')'],
            ]} />
          </div>
          <FilterBar className="panel-toolbar entry-list-filters"
            reset={search || workerFilter || policyFilter || upstreamFilter || root || tag || siteFilter !== 'all' || kindFilter !== 'all' || range !== '1h'
              ? () => setParams({ q: undefined, worker: undefined, upstream: undefined, policy: undefined, root: undefined,
                state: undefined, kind: undefined, range: undefined, from: undefined, tag: undefined }) : undefined}>
            <input type="search" className="compact-select" aria-label="搜索服务名或域名" placeholder="搜索服务名或域名"
              value={search} onChange={(e) => setParams({ q: e.target.value }, { replace: true })} />
            <select className="compact-select" aria-label="状态 / 异常" value={siteFilter} onChange={(e) => setParams({ state: e.target.value })}>
              <option value="all">全部状态</option>
              <option value="issues">异常或待同步</option>
              <option value="expiring">证书即将到期</option>
              <option value="http">仅 HTTP</option>
              <option value="enabled">已启用</option>
              <option value="disabled">已停用</option>
              <option value="unassigned">未分配</option>
            </select>
            <select className="compact-select" aria-label="筛选机器" value={workerFilter} onChange={(e) => setParams({ worker: e.target.value })}>
              <option value="">全部机器</option>
              {nodes.map((node) => <option key={node.id} value={node.id}>{node.name}</option>)}
            </select>
            <div className="entry-list-kind" role="group" aria-label="路由类型">
              <Segments value={kindFilter} onChange={(kind) => setParams({ kind: kind === 'all' ? undefined : kind })} items={[
                ['all', '全部'], ['static', '静态资源'], ['proxy', '反向代理'],
              ]} />
            </div>
            <select className="compact-select" aria-label="流量时间窗" value={range} onChange={(e) => setParams({ range: e.target.value })}>
              <option value="1h">近 1 小时</option>
              <option value="24h">近 24 小时</option>
              <option value="7d">近 7 天</option>
            </select>
            {tab === 'domains' && <select className="compact-select" aria-label="根域名" value={root} onChange={(e) => setParams({ root: e.target.value })}>
              <option value="">全部根域名 ({allDomains.length})</option>
              {roots.map(([zone, count]) => <option key={zone} value={zone}>{zone} ({count})</option>)}
            </select>}
          </FilterBar>
          <TagFilter catalog={tags} value={tag} onChange={filterTag} />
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
          {tab === 'domains'
            ? <DomainEntries key={listKey} entries={visibleDomains} upstreams={upstreams} reports={byDomain}
                certs={certById} edit={(s) => openSite(s, 'edit')} switchCert={(s) => openSite(s, 'routes', 'switch')}
                inspect={setCertFocus} saved={refresh} loading={loading || !!tag && tags.loading} inspectNode={openNode} open={openDomain} worker={workerFilter} tags={rowTags} />
            : <ServiceInventory key={listKey} services={visibleServices} nodes={nodes} reports={byService} hostReports={byDomain}
                certificates={certById} upstreams={upstreams} plans={plans} select={openSite} inspect={setCertFocus} inspectNode={openNode}
                loading={loading || !!tag && tags.loading} publication={publicationPlans} publish={startService} expanded={expanded} tags={rowTags}
                toggle={(id) => setExpanded((current) => {
                  const next = new Set(current)
                  if (next.has(id)) next.delete(id)
                  else next.add(id)
                  return next
                })} saved={refresh} openDomain={openDomain} worker={workerFilter} />}
        </Panel>
      )}
      {!detail && <TagDialogs catalog={tags} removed={(id) => { if (id === tag) filterTag('') }} />}

      {addingDomain && <AddDomain sites={services} close={() => setAddingDomain(false)}
        create={(domain) => setSite({ ...blankSite(), name: domain, domains: [domain] })}
        saved={(record, domain) => { refresh(); openDomain(record, domain, true) }} />}

      {site && <SiteForm initial={site} nodes={workerState.data || []} upstreams={upstreams} certs={certificates}
        policies={data?.policies || []} close={() => setSite(undefined)} saved={(record, mode) => {
          setSite(undefined); refresh()
          if (tab === 'domains' && record.domains[0]) openDomain(record, record.domains[0], true)
          else setNewDraft(record)
          if (mode === 'review') startService(record, record.nodeIds)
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
        if (publish.siteId) {
          setReceipt({ site: publish.siteId, revisions })
          if (page !== 'services/detail') navigate('services/detail', { id: publish.siteId, tab: 'deploy', from: location.hash })
        }
        setNewDraft(undefined); refresh()
      }} />}
    </>
  )
}
