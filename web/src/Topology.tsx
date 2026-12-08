import { useId, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { IconBranch, IconDesktop, IconLink, IconStorage } from '@arco-design/web-react/icon'
import { fmt, ident } from './api'
import type { Cert, NodeRow, Report, Site, Upstream } from './models'
import { Chip, MeterBar, Panel, Segments } from './ui'
import { rev } from './node-ui'
import { certificateHealth, freshMetrics } from './service-health'
import { flowRank, topologyGraph } from './topology-graph'
import type { Flow } from './topology-graph'

type Link = { from: string; to: string; flow: Flow; moving: boolean }
const siteKey = (id: string) => 'site:' + id
const nodeKey = (id: string) => 'node:' + id
const abnormal = (flow: Flow) => flow === 'warn' || flow === 'bad'
const types: Flow[] = ['good', 'warn', 'bad', 'idle']

export default function Topology({
  sites, nodes, upstreams, certs, reports, ready, inspectNode,
}: {
  sites: Site[]
  nodes: NodeRow[]
  upstreams: Upstream[]
  certs: Cert[]
  reports: Report[]
  ready: boolean
  inspectNode: (id: string) => void
}) {
  const [show, setShow] = useState(true)
  const [expanded, setExpanded] = useState(false)
  const [filter, setFilter] = useState<'all' | 'issues'>('all')
  const [worker, setWorker] = useState('')
  const [hover, setHover] = useState('')
  const [focus, setFocus] = useState('')
  const active = hover || focus
  const [positions, setPositions] = useState<Record<string, [number, number, number]>>({})
  const board = useRef<HTMLDivElement>(null)
  const marker = useId().replace(/:/g, '')
  const certMap = useMemo(() => new Map(certs.map((cert) => [cert.id, cert])), [certs])
  const reportMap = useMemo(() => new Map(reports.map((report) => [report.id, report])), [reports])
  const { ingresses, egresses, targets, unassignedTargets } = useMemo(
    () => topologyGraph(sites, nodes, upstreams, certMap, reportMap),
    [sites, nodes, upstreams, certMap, reportMap],
  )
  const source = !worker || nodes.some((node) => node.id === worker) ? worker : ''
  const affected = new Set<string>()

  if (filter === 'issues') {
    for (const edge of ingresses) if (abnormal(edge.flow) && (!source || edge.worker.id === source))
      affected.add(JSON.stringify([edge.site.id, edge.worker.id]))
    for (const edge of egresses) if (!source || edge.worker.id === source)
      for (const [id, item] of edge.owners) if (abnormal(item.flow)) affected.add(JSON.stringify([id, edge.worker.id]))
  }

  const allows = (site: string, node: string) =>
    (!source || node === source) && (filter === 'all' || affected.has(JSON.stringify([site, node])))
  const incoming = ingresses.filter((edge) => allows(edge.site.id, edge.worker.id))
  const outgoing = egresses.flatMap((edge) => {
    const owners = [...edge.owners].filter(([id]) => allows(id, edge.worker.id))
    return owners.length ? [{ ...edge, owners }] : []
  })
  const relevantSites = new Set(incoming.map((edge) => edge.site.id))
  const relevantNodes = new Set(incoming.map((edge) => edge.worker.id))
  const relevantTargets = new Set(outgoing.map((edge) => edge.target.id))
  const activeFlow = outgoing.map((edge) => {
    const flow = edge.owners.reduce<Flow>((max, [, item]) => flowRank[item.flow] > flowRank[max] ? item.flow : max, 'idle')
    return { ...edge, flow, traffic: edge.owners.reduce((sum, [, item]) => sum + item.traffic, 0) }
  })
  const priority = new Map<string, number>()
  for (const edge of [...incoming.map((item) => ({
    ids: [siteKey(item.site.id), nodeKey(item.worker.id)], flow: item.flow, traffic: item.traffic,
  })), ...activeFlow.map((item) => ({
    ids: [nodeKey(item.worker.id), item.target.id], flow: item.flow, traffic: item.traffic,
  }))]) {
    const score = flowRank[edge.flow] * 100 + Math.min(99, Math.log2(1 + edge.traffic))
    for (const id of edge.ids) priority.set(id, Math.max(priority.get(id) || 0, score))
  }
  for (const node of nodes) {
    const key = nodeKey(node.id)
    if (node.applyError || node.status === 'offline') priority.set(key, Math.max(priority.get(key) || 0, 300))
  }
  for (const [id, report] of reportMap) if (report.errors5xx > 0)
    priority.set(siteKey(id), Math.max(priority.get(siteKey(id)) || 0, 300 + Math.min(99, report.errors5xx)))
  const sort = <T,>(items: T[], key: (item: T) => string) =>
    [...items].sort((a, b) => (priority.get(key(b)) || 0) - (priority.get(key(a)) || 0))
  const full = filter === 'all' && !source
  const shownSites = sort(sites.filter((site) => {
    if (full || relevantSites.has(site.id)) return true
    const tone = certificateHealth(site, certMap.get(site.certificateId || '')).tone
    return filter === 'issues' && !source && site.enabled && (tone === 'bad' || tone === 'warn')
  }), (site) => siteKey(site.id))
  const shownNodes = sort(nodes.filter((node) => full || relevantNodes.has(node.id) ||
    (source === node.id && filter === 'all') ||
    (filter === 'issues' && (!source || source === node.id) &&
      (node.status === 'offline' || node.applyError || node.desiredRevision !== node.appliedRevision))
  ), (node) => nodeKey(node.id))
  const shownTargets = sort(targets.filter((target) => full || relevantTargets.has(target.id)), (target) => target.id)
  const capped = [shownSites.length, shownNodes.length, shownTargets.length].some((size) => size > 8)
  const take = <T,>(items: T[]) => expanded ? items : items.slice(0, 8)
  const siteCards = take(shownSites)
  const nodeCards = take(shownNodes)
  const targetCards = take(shownTargets)
  const visible = new Set([...siteCards.map((site) => siteKey(site.id)), ...nodeCards.map((node) => nodeKey(node.id)), ...targetCards.map((target) => target.id)])
  const layoutKey = JSON.stringify([...visible])
  const highlighted = new Set<string>(active ? [active] : [])
  const paths = new Set<string>()

  function highlight(from: string, to: string) {
    highlighted.add(from)
    highlighted.add(to)
    paths.add(JSON.stringify([from, to]))
  }
  for (const edge of incoming) {
    const from = siteKey(edge.site.id)
    const to = nodeKey(edge.worker.id)
    if (active === from || active === to) highlight(from, to)
  }
  for (const edge of outgoing) {
    const from = nodeKey(edge.worker.id)
    const to = edge.target.id
    const owners = edge.owners.map(([id]) => siteKey(id))
    if (active === from || active === to || owners.includes(active)) {
      highlight(from, to)
      if (active === to) for (const owner of owners) highlight(owner, from)
    }
  }
  if (active.startsWith('site:')) {
    for (const id of unassignedTargets.get(active.slice(5)) || []) highlighted.add(id)
  } else {
    for (const [id, related] of unassignedTargets) if (related.has(active)) highlighted.add(siteKey(id))
  }

  useLayoutEffect(() => {
    const container = board.current
    if (!container) return
    const cards = Array.from(container.querySelectorAll<HTMLElement>('[data-topology-card]'))
    const measure = () => {
      const frame = container.getBoundingClientRect()
      const next: typeof positions = {}
      for (const card of cards) {
        const rect = card.getBoundingClientRect()
        next[card.dataset.topologyCard!] = [
          rect.left - frame.left, rect.right - frame.left, rect.top + rect.height / 2 - frame.top,
        ]
      }
      setPositions(next)
    }
    measure()
    const observer = new ResizeObserver(measure)
    observer.observe(container)
    cards.forEach((card) => observer.observe(card))
    return () => observer.disconnect()
  }, [layoutKey, show])

  const links: Link[] = [
    ...incoming.map((item) => ({
      from: siteKey(item.site.id), to: nodeKey(item.worker.id), flow: item.flow,
      moving: item.flow === 'good' && item.traffic > 0,
    })),
    ...activeFlow.map((item) => ({
      from: nodeKey(item.worker.id), to: item.target.id, flow: item.flow,
      moving: item.flow === 'good' && item.traffic > 0,
    })),
  ]
  const cardProps = (key: string) => ({
    'data-topology-card': key,
    className: 'topology-card' + (active ? highlighted.has(key) ? ' highlighted' : ' faded' : ''),
    onMouseEnter: () => setHover(key), onMouseLeave: () => setHover(''),
    onFocus: () => setFocus(key), onBlur: () => setFocus(''),
  })

  return (
    <Panel title="实时流量拓扑" tools={
      <button className="link-button" type="button" aria-expanded={show} onClick={() => {
        setShow(!show)
        setHover('')
        setFocus('')
      }}>{show ? '折叠' : '展开拓扑'}</button>
    }>
      {show && (!ready ? <p className="hint">正在读取链路…</p> : !sites.length && !nodes.length ? (
        <div className="topology-onboard">
          <a href="#nodes"><IconDesktop /> 登记 Worker</a>
          <a href="#services"><IconBranch /> 新建服务与路由</a>
          <a href="#services?tab=publish"><IconLink /> 发布生效</a>
        </div>
      ) : (
        <>
          <div className="topology-toolbar">
            <div className="actions">
              <Segments value={filter} onChange={(value) => { setFilter(value); setExpanded(false); setHover(''); setFocus('') }}
                items={ [['all','全部链路'], ['issues','仅看异常']] } />
              <select className="compact-select" aria-label="按 Worker 筛选拓扑" value={source}
                onChange={(e) => { setWorker(e.target.value); setExpanded(false); setHover(''); setFocus('') }}>
                <option value="">按 Worker 筛选</option>
                {nodes.map((node) => <option key={node.id} value={node.id}>{node.name}</option>)}
              </select>
            </div>
            <div className="topology-key">
              <span className="good">正常</span><span className="warn">待生效 / 提醒</span>
              <span className="bad">异常</span><span className="idle">停用</span>
            </div>
          </div>
          <p className="topology-source hint">链路按已保存配置绘制 · 流量为近 1 小时统计</p>
          {!visible.size ? <p className="workspace-empty">当前筛选没有匹配的链路</p> : (
            <div ref={board} className="topology-board">
              <svg className="topology-links" width="100%" height="100%" aria-hidden="true">
                <defs>
                  {types.map((flow) => <marker key={flow} id={marker + flow} className={flow}
                    markerWidth="6" markerHeight="6" refX="5" refY="3" orient="auto" markerUnits="userSpaceOnUse">
                    <path d="M0 0L6 3L0 6Z" />
                  </marker>)}
                </defs>
                {links.map((edge) => {
                  const key = JSON.stringify([edge.from, edge.to])
                  const from = positions[edge.from]
                  const to = positions[edge.to]
                  if (!from || !to || !visible.has(edge.from) || !visible.has(edge.to)) return null
                  const start = from[1] + 1
                  const end = to[0] - 2
                  const middle = (start + end) / 2
                  const d = `M ${start} ${from[2]} C ${middle} ${from[2]}, ${middle} ${to[2]}, ${end} ${to[2]}`
                  const selected = paths.has(key)
                  return <g key={key} className={edge.flow + (active && !selected ? ' faded' : '')}>
                    <path d={d} strokeWidth={selected ? 2.5 : 1.6} markerEnd={'url(#' + marker + edge.flow + ')'} />
                    {edge.moving && <path d={d} className="flow-motion" />}
                  </g>
                })}
              </svg>
              <section className="topology-column">
                <h3><IconLink /> 公网入口</h3>
                {siteCards.map((site) => {
                  const health = certificateHealth(site, certMap.get(site.certificateId || ''))
                  const report = reportMap.get(site.id)
                  return (
                    <a key={site.id} {...cardProps(siteKey(site.id))} href={'#services?q=' + ident(site.name) + '&site=' + ident(site.id)}>
                      <strong><i className={site.enabled ? 'good' : 'idle'} />{site.name}</strong>
                      <small>{site.domains[0]}{site.domains.length > 1 ? ' +' + (site.domains.length - 1) : ''}</small>
                      <div className="topology-tags">
                        {!!site.httpPort && <Chip>HTTP</Chip>}
                        {!!site.httpsPort && <Chip tone="blue">HTTPS{site.http2 ? ' · H2' : ''}</Chip>}
                        <Chip tone={health.tone}>{health.label}</Chip>
                        {!site.nodeIds?.length && <Chip tone="warn">未分配</Chip>}
                      </div>
                      {!!report?.requests && <small>{fmt(report.requests)} req{report.errors5xx ? <b className="danger-text"> · 5xx {fmt(report.errors5xx)}</b> : ''}</small>}
                    </a>
                  )
                })}
                {!siteCards.length && <p className="hint">暂无站点</p>}
              </section>
              <section className="topology-column">
                <h3><IconDesktop /> Worker 节点</h3>
                {nodeCards.map((node) => {
                  const metric = freshMetrics(node)
                  return (
                    <button key={node.id} type="button" {...cardProps(nodeKey(node.id))} onClick={() => inspectNode(node.id)}>
                      <strong><i className={node.status === 'online' ? 'good' : node.status === 'offline' ? 'bad' : 'warn'} />{node.name}</strong>
                      <small>{node.hostname || node.address || '等待接入'}</small>
                      <small className={node.applyError ? 'danger-text' : node.desiredRevision !== node.appliedRevision ? 'topology-pending' : ''}>
                        {node.applyError ? '发布失败 · ' : node.desiredRevision !== node.appliedRevision ? '待同步 · ' : ''}
                        {rev(node.appliedRevision)}
                      </small>
                      <div className="meter-pair"><MeterBar label="CPU" value={metric?.cpuPercent} /><MeterBar label="MEM" value={metric?.memoryPercent} /></div>
                    </button>
                  )
                })}
                {!nodeCards.length && <p className="hint">暂无节点</p>}
              </section>
              <section className="topology-column">
                <h3><IconStorage /> 上游 / 静态</h3>
                {targetCards.map((target) => {
                  const content = <><strong><IconBranch />{target.name}</strong><small>{target.description}</small></>
                  return target.kind === 'group' ? (
                    <a key={target.id} {...cardProps(target.id)} href="#services?tab=upstreams">{content}</a>
                  ) : <div key={target.id} tabIndex={0} {...cardProps(target.id)}>{content}</div>
                })}
                {!targetCards.length && <p className="hint">暂无路由目标</p>}
              </section>
            </div>
          )}
          {capped && <button className="link-button topology-expand" type="button" aria-expanded={expanded} onClick={() => setExpanded(!expanded)}>
            {expanded ? '收起，恢复每列前 8 项' : '展开全部 ' + (shownSites.length + shownNodes.length + shownTargets.length) + ' 项'}
          </button>}
        </>
      ))}
    </Panel>
  )
}
