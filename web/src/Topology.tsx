import { useId, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { IconBranch, IconDesktop, IconLink, IconStorage } from '@arco-design/web-react/icon'
import { fmt, ident } from './api'
import { domainEntries, hostReportKey } from './domains'
import type { Cert, HostReport, NodeRow, Site, Upstream } from './models'
import { Chip, FilterPills, MeterBar, Panel, Segments } from './ui'
import { rev } from './node-ui'
import { certificateHealth, freshMetrics } from './service-health'
import { flowRank, topologyGraph } from './topology-graph'
import type { Flow } from './topology-graph'

type Entry = ReturnType<typeof domainEntries>[number]
type Inlet = { key: string; label: string; entries: Entry[]; root?: string; expanded?: boolean }
type View = 'focus' | 'root' | 'all'
type Line = { from: string; to: string; flow: Flow; moving: boolean; owners: string[] }
type Anchor = { left: number; right: number; y: number }
import { routeURL, useHashRoute } from './router'

const nodeKey = (id: string) => 'node:' + id
const entryKey = (id: string) => 'domain:' + id
const rootKey = (root: string) => 'root:' + root
const problem = (flow: Flow) => flow === 'warn' || flow === 'bad'
const types: Flow[] = ['good', 'warn', 'bad', 'idle']
const labels: Record<View, string> = { focus: '焦点视图', root: '按根域名聚合', all: '全部紧凑列表' }

function entryRow(entry: Entry): Inlet {
  return { key: entryKey(entry.id), label: entry.domain, entries: [entry] }
}

function useAnchors(key: string) {
  const board = useRef<HTMLDivElement>(null)
  const [positions, setPositions] = useState<Record<string, Anchor>>({})
  useLayoutEffect(() => {
    const region = board.current
    if (!region) return
    const columns = Array.from(region.querySelectorAll<HTMLElement>('.topology-scroll')).map((column) => ({
      column,
      cards: Array.from(column.querySelectorAll<HTMLElement>('[data-topology-card]')),
    }))
    const update = () => {
      const frame = region.getBoundingClientRect()
      const next: Record<string, Anchor> = {}
      for (const { column, cards } of columns) {
        const area = column.getBoundingClientRect()
        for (const card of cards) {
          const rect = card.getBoundingClientRect()
          const midpoint = rect.top + rect.height / 2
          if (midpoint > area.top && midpoint < area.bottom) {
            next[card.dataset.topologyCard!] = { left: rect.left - frame.left, right: rect.right - frame.left, y: midpoint - frame.top }
          }
        }
      }
      setPositions(next)
    }
    let raf = 0
    const measure = () => {
      cancelAnimationFrame(raf)
      raf = requestAnimationFrame(update)
    }
    update()
    const observer = new ResizeObserver(measure)
    observer.observe(region)
    for (const { column, cards } of columns) {
      observer.observe(column)
      for (const card of cards) observer.observe(card)
    }
    region.addEventListener('scroll', measure, { capture: true, passive: true })
    return () => {
      cancelAnimationFrame(raf)
      observer.disconnect()
      region.removeEventListener('scroll', measure, true)
    }
  }, [key])
  return { board, positions }
}

export default function Topology({ sites, nodes, upstreams, certs, reports, ready, inspectNode, inspectService }: {
  sites: Site[]
  nodes: NodeRow[]
  upstreams: Upstream[]
  certs: Cert[]
  reports: HostReport[]
  ready: boolean
  inspectNode: (id: string) => void
  inspectService: (id: string) => void
}) {
  const { params, setParams } = useHashRoute()
  const mode = params.get('mode')
  const chosenMode = (mode === 'all' || mode === 'root' || mode === 'focus') ? mode as View : undefined
  const filter = params.get('filter') === 'issues' ? 'issues' : 'all'
  const worker = params.get('worker') || '', search = params.get('q') || '', root = params.get('root') || ''
  const [opened, setOpened] = useState<string[]>([])
  const [reveal, setReveal] = useState(false)
  const [hover, setHover] = useState('')
  const [focused, setFocused] = useState('')
  const [pinned, setPinned] = useState('')
  const active = hover || focused || pinned
  const marker = useId().replace(/:/g, '')
  const certMap = useMemo(() => new Map(certs.map((cert) => [cert.id, cert])), [certs])
  const reportMap = useMemo(() => new Map(reports.map((report) => [hostReportKey(report.siteId, report.host), report])), [reports])
  const siteRequests = useMemo(() => {
    const totals = new Map<string, number>()
    for (const row of reports) totals.set(row.siteId, (totals.get(row.siteId) || 0) + row.requests)
    return totals
  }, [reports])
  const graph = useMemo(() => topologyGraph(sites, nodes, upstreams, certMap, siteRequests), [sites, nodes, upstreams, certMap, siteRequests])
  const entries = useMemo(() => domainEntries(sites), [sites])
  const dense = entries.length > 6
  const view = chosenMode || (dense ? 'focus' : 'all')
  const compact = dense
  const source = nodes.some((node) => node.id === worker) ? worker : ''
  const keyword = search.trim().toLowerCase()
  const full = !source && !keyword && !root && filter === 'all'
  const eligible = graph.ingresses.filter((edge) => !source || edge.worker.id === source)
  const sitesOnWorker = new Set(eligible.map((edge) => edge.site.id))
  const unhealthy = new Set(eligible.filter((edge) => problem(edge.flow)).map((edge) => edge.site.id))
  for (const edge of graph.egresses) {
    if (!source || edge.worker.id === source) {
      for (const [id, owner] of edge.owners) if (problem(owner.flow)) unhealthy.add(id)
    }
  }

  const health = (site: Site) => certificateHealth(site, certMap.get(site.certificateId || ''))
  function isIssue(entry: Entry) {
    const { site } = entry
    const tone = health(site).tone
    return unhealthy.has(site.id) || !!reportMap.get(entry.id)?.errors5xx ||
      (site.enabled && (tone === 'warn' || tone === 'bad' || !!site.httpsPort && tone === 'neutral' || !site.nodeIds?.length))
  }
  const matched = entries.filter((entry) =>
    (!source || sitesOnWorker.has(entry.site.id)) && (!root || root === entry.root) &&
    (!keyword || [entry.domain, entry.site.name].some((value) => value.toLowerCase().includes(keyword))) && (filter !== 'issues' || isIssue(entry)))
  const byTraffic = [...matched].sort((a, b) =>
    (reportMap.get(b.id)?.requests || 0) - (reportMap.get(a.id)?.requests || 0))
  const topSix = new Set(byTraffic.slice(0, 6).map((entry) => entry.id))
  const reduced = view === 'focus' && !reveal && !keyword
  const displayed = reduced ? byTraffic.filter((entry) => isIssue(entry) || topSix.has(entry.id)) : byTraffic
  const hidden = matched.length - displayed.length
  const groupMap = new Map<string, Entry[]>()
  for (const entry of displayed) {
    const list = groupMap.get(entry.root) || []
    list.push(entry)
    groupMap.set(entry.root, list)
  }
  const rows: Inlet[] = view === 'root' ? [...groupMap].flatMap(([zone, members]) => {
    const expanded = opened.includes(zone)
    const group = { key: rootKey(zone), label: zone, entries: members, root: zone, expanded }
    return expanded ? [group, ...members.map(entryRow)] : [group]
  }) : displayed.map(entryRow)
  const siteRows = new Map<string, string[]>()
  for (const row of rows) {
    if (row.expanded) continue
    for (const siteId of new Set(row.entries.map((entry) => entry.site.id))) {
      const ids = siteRows.get(siteId) || []
      ids.push(row.key)
      siteRows.set(siteId, ids)
    }
  }

  const links = new Map<string, Line>()
  function link(line: Line) {
    const id = JSON.stringify([line.from, line.to])
    const prior = links.get(id)
    if (prior) {
      prior.owners = [...new Set([...prior.owners, ...line.owners])]
      if (flowRank[line.flow] > flowRank[prior.flow]) prior.flow = line.flow
      prior.moving = prior.flow === 'good' && (prior.moving || line.moving)
    } else links.set(id, line)
  }
  const visibleWorkers = new Set<string>()
  const visibleTargets = new Set<string>()
  for (const edge of eligible) {
    const ids = siteRows.get(edge.site.id)
    if (!ids) continue
    visibleWorkers.add(edge.worker.id)
    for (const row of ids) link({
      from: row, to: nodeKey(edge.worker.id), flow: edge.flow,
      moving: edge.flow === 'good' && edge.traffic > 0, owners: [row],
    })
  }
  for (const edge of graph.egresses) {
    if (source && source !== edge.worker.id || !visibleWorkers.has(edge.worker.id)) continue
    for (const [siteId, data] of edge.owners) {
      const ids = siteRows.get(siteId)
      if (!ids) continue
      visibleTargets.add(edge.target.id)
      link({ from: nodeKey(edge.worker.id), to: edge.target.id, flow: data.flow,
        moving: data.flow === 'good' && data.traffic > 0, owners: ids })
    }
  }
  for (const id of siteRows.keys()) {
    for (const target of graph.unassignedTargets.get(id) || []) visibleTargets.add(target)
  }
  const nodeCards = nodes.filter((node) =>
    visibleWorkers.has(node.id) || full || source === node.id ||
    (filter === 'issues' && !source && !keyword && !root && node.status === 'offline'))
  const targetCards = graph.targets.filter((item) => visibleTargets.has(item.id))
  const layout = JSON.stringify([rows.map((row) => row.key), nodeCards.map((node) => node.id), targetCards.map((item) => item.id)])
  const { board, positions } = useAnchors(layout)
  const activeEntries = active.startsWith('root:')
    ? new Set(rows.filter((row) => row.key === active || row.entries.some((entry) => rootKey(entry.root) === active)).map((row) => row.key))
    : new Set([active])
  const related = new Set(activeEntries)
  const activeEdges = new Set<Line>()
  for (const line of links.values()) if (line.from.startsWith('node:') &&
    (line.from === active || line.to === active || line.owners.some((id) => activeEntries.has(id)))) {
    activeEdges.add(line)
    related.add(line.from)
    related.add(line.to)
  }
  const towardActive = new Map<string, Set<string>>()
  for (const out of activeEdges) if (out.to === active) {
    towardActive.set(out.from, new Set(out.owners))
  }
  for (const line of links.values()) if (!line.from.startsWith('node:') && (
    activeEntries.has(line.from) || line.to === active ||
    towardActive.get(line.to)?.has(line.from)
  )) {
    activeEdges.add(line)
    related.add(line.from)
    related.add(line.to)
  }
  for (const row of rows) {
    for (const entry of row.entries) {
      const targets = graph.unassignedTargets.get(entry.site.id)
      if (activeEntries.has(row.key)) for (const target of targets || []) related.add(target)
      if (targets?.has(active)) related.add(row.key)
    }
  }

  function clearFocus() {
    setHover('')
    setFocused('')
    setPinned('')
  }
  const card = (key: string) => ({
    'data-topology-card': key,
    className: 'topology-card' + (active ? related.has(key) ? ' highlighted' : dense ? '' : ' faded' : ''),
    onMouseEnter: () => setHover(key),
    onMouseLeave: () => setHover(''),
    onFocus: () => setFocused(key),
    onBlur: () => setFocused(''),
  })
  const pin = (key: string) => setPinned((previous) => previous === key ? '' : key)
  const openRoot = (row: Inlet) => {
    setOpened((old) => old.includes(row.root!) ? old.filter((zone) => zone !== row.root) : [...old, row.root!])
    setPinned(row.key)
  }
  const allRoots = [...new Set(entries.map((entry) => entry.root))].sort()
  return <Panel title="实时流量拓扑">
    {!ready ? <p className="hint">正在读取链路…</p> : !entries.length && !nodes.length ? (
      <div className="topology-onboard">
        <a href="#nodes"><IconDesktop /> 接入机器</a>
        <a href="#services"><IconBranch /> 新建服务与路由</a>
        <a href="#services?tab=publish"><IconLink /> 发布生效</a>
      </div>
    ) : <>
      <div className="topology-toolbar">
        <div className="actions">
          <Segments value={view} onChange={(next) => { setParams({ mode: next }); setReveal(false); clearFocus() }}
            items={(['focus', 'root', 'all'] as View[]).map((key) => [key, labels[key]] as const)} />
          <FilterPills label="链路状态" value={filter} onChange={(next) => { setParams({ filter: next }); clearFocus() }} items={[['all','全部链路'], ['issues','仅看异常']]} />
        </div>
        <div className="actions">
          <input className="compact-select topology-search" type="search" aria-label="搜索拓扑域名" placeholder="搜索域名"
            value={search} onChange={(e) => { setParams({ q: e.target.value }, { replace: true }); clearFocus() }} />
          <select className="compact-select" aria-label="拓扑根域名" value={root} onChange={(e) => { setParams({ root: e.target.value }); clearFocus() }}>
            <option value="">全部根域名</option>
            {allRoots.map((zone) => <option key={zone}>{zone}</option>)}
          </select>
          <select className="compact-select" aria-label="按机器筛选拓扑" value={source} onChange={(e) => { setParams({ worker: e.target.value }); clearFocus() }}>
            <option value="">按机器筛选</option>
            {nodes.map((node) => <option key={node.id} value={node.id}>{node.name}</option>)}
          </select>
        </div>
      </div>
      <div className="topology-caption">
        <p className="hint">已保存链路 · 近 1 小时按访问域名统计</p>
        <div className="topology-key"><span className="good">正常</span><span className="warn">待生效 / 提醒</span>
          <span className="bad">异常</span><span className="idle">停用</span></div>
      </div>
      {!rows.length && !nodeCards.length ? <p className="workspace-empty">当前筛选没有匹配的链路</p> : (
        <div ref={board} className={'topology-board ' + (compact ? 'topology-dense' : '')}>
          <svg className="topology-links" width="100%" height="100%" aria-hidden="true">
            <defs>{types.map((flow) => <marker key={flow} id={marker + flow} className={flow}
              markerWidth="6" markerHeight="6" refX="5" refY="3" orient="auto" markerUnits="userSpaceOnUse">
              <path d="M0 0L6 3L0 6Z" /></marker>)}</defs>
            {[...links.values()].sort((a, b) => Number(activeEdges.has(a)) - Number(activeEdges.has(b))).map((edge) => {
              const from = positions[edge.from], to = positions[edge.to]
              if (!from || !to) return null
              const selected = activeEdges.has(edge)
              const fromX = from.right + 1, toX = to.left - 2, mid = (fromX + toX) / 2
              const d = `M ${fromX} ${from.y} C ${mid} ${from.y}, ${mid} ${to.y}, ${toX} ${to.y}`
              return <g key={edge.from + '>' + edge.to} className={edge.flow}
                opacity={selected ? 1 : dense ? 0.12 : active ? 0.22 : 1}
                data-topology-highlight={selected}>
                <path d={d} strokeWidth={selected ? 2.5 : 1.6} markerEnd={'url(#' + marker + edge.flow + ')'} />
                {edge.moving && (selected || !dense) && <path d={d} className="flow-motion" />}
              </g>
            })}
          </svg>
          <section className="topology-column">
            <h3><IconLink /> 公网入口</h3>
            <div className="topology-scroll">
              {rows.map((row) => {
                const site = row.entries[0].site
                const cert = health(site)
                const totals = row.entries.reduce((sum, entry) => {
                  const sample = reportMap.get(entry.id)
                  return {
                    count: sum.count + (sample?.requests || 0),
                    errors: sum.errors + (sample?.errors4xx || 0) + (sample?.errors5xx || 0),
                    errors5xx: sum.errors5xx + (sample?.errors5xx || 0),
                  }
                }, { count: 0, errors: 0, errors5xx: 0 })
                const metrics = totals.count > 0 ? <>
                  <span>{fmt(totals.count)} req</span>
                  <span className={totals.errors5xx ? 'danger-text' : totals.errors ? 'topology-pending' : undefined}>
                    {fmt(totals.errors * 100 / totals.count, 2)}%{totals.errors5xx ? ' · 5xx ' + fmt(totals.errors5xx) : ''}
                  </span>
                </> : <span>暂无流量</span>
                const soonest = Math.min(...row.entries.map((entry) => Date.parse(certMap.get(entry.site.certificateId || '')?.expiresAt || '') || Infinity))
                const expires = Number.isFinite(soonest) ? Math.max(0, Math.ceil((soonest - Date.now()) / 86400000)) : undefined
                const issues = row.entries.some((entry) => isIssue(entry))
                const href = '#services?tab=domains&' + (row.root ? 'root=' + ident(row.root) : 'domain=' + ident(row.label))
                const meta = row.root
                  ? <><span>{row.entries.length} 个入口</span>{metrics}{expires !== undefined && <span>{expires ? '最快到期 ' + expires + ' 天' : '有证书已过期'}</span>}</>
                  : <><span>{site.httpsPort ? 'HTTPS' + (site.http2 ? ' · H2' : '') : 'HTTP'}</span>
                    <span className={'domain-cert ' + cert.tone}>{cert.label}</span>{metrics}</>
                return <div key={row.key} {...card(row.key)}>
                  <div className="topology-entry-line">
                    <button type="button" title={row.label} aria-pressed={row.root ? undefined : pinned === row.key}
                      aria-expanded={row.root ? !!row.expanded : undefined} onClick={() => row.root ? openRoot(row) : (pin(row.key), inspectService(site.id))}>
                      <i className={'status-pin ' + (issues ? 'bad' : site.enabled ? 'good' : '')} />{row.label}
                    </button>
                    <a href={href} aria-label={'打开域名入口 ' + row.label} title="打开域名入口">↗</a>
                  </div>
                  {!compact && !row.root && <small>{site.name}</small>}
                  <div className="topology-entry-meta">{meta}</div>
                </div>
              })}
              {!rows.length && <p className="hint">暂无站点</p>}
              {!!hidden && <div className="topology-summary">
                <button className="link-button" type="button" onClick={() => setReveal(true)}>展开其余 {hidden} 个正常入口</button>
                <a className="link-button" href="#services?tab=domains">域名入口列表</a>
              </div>}
              {reveal && view === 'focus' && <button className="link-button topology-summary" type="button" onClick={() => setReveal(false)}>收回焦点视图</button>}
            </div>
          </section>
          <section className="topology-column">
            <h3><IconDesktop /> 机器</h3>
            <div className="topology-scroll">
              {nodeCards.map((node) => {
                const metric = freshMetrics(node)
                return <button key={node.id} type="button" {...card(nodeKey(node.id))}
                  onClick={() => { pin(nodeKey(node.id)); inspectNode(node.id) }}>
                  <strong><i className={node.status === 'online' ? 'good' : node.status === 'offline' ? 'bad' : 'warn'} />{node.name}</strong>
                  {!compact && <small>{node.hostname || node.address || '等待接入'}</small>}
                  <small className={node.applyError ? 'danger-text' : node.desiredRevision !== node.appliedRevision ? 'topology-pending' : ''}>
                    {node.applyError ? '发布失败 · ' : node.desiredRevision !== node.appliedRevision ? '待同步 · ' : ''}{rev(node.appliedRevision)}
                  </small>
                  <div className="meter-pair"><MeterBar label="CPU" value={metric?.cpuPercent} /><MeterBar label="MEM" value={metric?.memoryPercent} /></div>
                </button>
              })}
              {!nodeCards.length && <p className="hint">暂无节点</p>}
            </div>
          </section>
          <section className="topology-column">
            <h3><IconStorage /> 上游 / 静态</h3>
            <div className="topology-scroll">
              {targetCards.map((target) => <div key={target.id} {...card(target.id)}>
                <div className="topology-entry-line">
                  <button type="button" title={target.name} aria-pressed={pinned === target.id} onClick={() => pin(target.id)}>
                    <IconBranch />{target.name}
                  </button>
                  {target.kind === 'group' && <a href={routeURL('services', { tab: 'upstreams', q: target.name })} aria-label={'打开上游 ' + target.name}>↗</a>}
                </div>
                <small>{target.description}</small>
              </div>)}
              {!targetCards.length && <p className="hint">暂无路由目标</p>}
            </div>
          </section>
        </div>
      )}
    </>}
  </Panel>
}
