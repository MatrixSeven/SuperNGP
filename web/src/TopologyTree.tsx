import { useLayoutEffect, useRef, useState } from 'react'
import { Button } from '@arco-design/web-react'
import { IconApps, IconCloud, IconDesktop, IconDown, IconEye, IconEyeInvisible, IconFolder,
  IconLink, IconMinus, IconOriginalSize, IconPlus, IconRight, IconStorage } from '@arco-design/web-react/icon'
import { fmt, request, useResource } from './api'
import { bytes, type Cert, type NodeRow, type Report, type Site, type Upstream } from './models'
import { routeURL, useHashRoute } from './router'
import { certificateHealth, freshMetrics } from './service-health'
import { topologyBranches } from './topology-graph'
import { backendsFor, usable } from './upstream-editor'
import { InteractiveChart, type SeriesPoint } from './Trends'
import { ErrorBox } from './ui'
import { layout, layouts, isTree, type Layout, type Graph, type Item, type Weight } from './topology-layout'

type Inventory = {
  sites: Site[]; nodes: NodeRow[]; certs: Cert[]; upstreams: Upstream[]; reports: (Report & { nodeId: string })[]; updatedAt?: number
}

const ports = (s: Site) => [s.httpPort, s.httpsPort].filter(Boolean).join(s.redirectHttps ? '→' : ' / ')
const domains = (s: Site) => [...s.domains, ...(s.serverNamePatterns || [])]
const qps = (n: NodeRow) => freshMetrics(n) ? n.requestsPerSecond : undefined
const related = (a: string, b: string) => a === b || a.startsWith(b + '/') || b.startsWith(a + '/')
const clampZoom = (value: number) => Math.max(.02, Math.min(value, 3))

function TrafficShapes({ graph, selected, active, weight, pick, hover }: {
  graph: Graph; selected: Item; active: string; weight: Weight
  pick: (i: Item) => void; hover: (key: string) => void
}) {
  return graph.shapes.map(({ item, x, y, w, h, path, r, value, color, anchor, container }) => {
    const amount = weight === 'bytes' ? bytes(value) : fmt(value) + ' 次'
    const available = anchor ? 198 : container && r ? 0 : w - 12
    const max = Math.floor(available / 14)
    const name = item.name.length <= max ? item.name : item.name.slice(0, max - 1) + '…'
    const showValue = !!anchor || (!container && h > 46 && available > Math.max(56, amount.length * 7))
    const labelY = container ? y - h / 2 + 23 : y + (showValue ? -4 : 5)
    const lit = related(item.key, active)
    return <g key={item.key} className={'flow-shape' + (lit ? ' lit' : '')} tabIndex={0} role="button"
      aria-pressed={item.key === selected.key} aria-label={item.name + ' · ' + amount}
      onMouseEnter={() => hover(item.key)} onMouseLeave={() => hover('')}
      onClick={() => pick(item)} onKeyDown={e => {
        if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); pick(item) }
      }} fill={color} fillOpacity={anchor ? 1 : container ? .14 : lit ? .93 : .7}>
      <title>{item.name} · {amount}</title>
      {path ? <path d={path} /> : r ? <circle cx={x} cy={y} r={r} /> :
        <rect x={x - w / 2} y={y - h / 2} width={w} height={h} rx={anchor ? 3 : 8} />}
      {(anchor || (max >= 2 && h > 24)) && <text x={anchor ? x + 16 : x} y={labelY} textAnchor={anchor || 'middle'}
        fill={anchor || container ? 'var(--ink)' : '#fff'}>
        {name}{showValue && <tspan x={anchor ? x + 16 : x} dy="18">{amount}</tspan>}
      </text>}
    </g>
  })
}

function Canvas({ graph, selected, pick, folded, toggle, mode, weight }: {
  graph: Graph; mode: Layout; weight: Weight; selected: Item; pick: (item: Item) => void
  folded: Set<string>; toggle: (item: Item) => void
}) {
  const board = useRef<HTMLDivElement>(null)
  const viewport = useRef<HTMLDivElement>(null)
  const sheet = useRef<HTMLDivElement>(null)
  const cursor = useRef<{ x: number; y: number; left: number; top: number }>()
  const { width, height } = graph
  const [size, setSize] = useState({ w: 858, h: 560 })
  const [zoom, setZoom] = useState<number | 'fit'>('fit')
  const [hover, setHover] = useState('')
  const active = hover || (selected.target && !isTree(mode) ? selected.key.slice(0, selected.key.lastIndexOf('/')) : selected.key)
  const drag = useRef<{ x: number; y: number }>()
  useLayoutEffect(() => {
    const observer = new ResizeObserver(([entry]) => setSize({ w: entry.contentRect.width, h: entry.contentRect.height }))
    const el = viewport.current!
    setSize({ w: el.clientWidth, h: el.clientHeight })
    observer.observe(el)
    return () => observer.disconnect()
  }, [])
  const scale = zoom === 'fit' ? Math.min(size.w / width, size.h / height, 1.3) : zoom
  useLayoutEffect(() => {
    const el = board.current!
    function wheel(event: WheelEvent) {
      if (!event.ctrlKey || !event.deltaY) return
      event.preventDefault()
      const view = viewport.current!.getBoundingClientRect()
      const content = sheet.current!.getBoundingClientRect()
      const delta = event.deltaMode === 0 ? event.deltaY / 100 : event.deltaY
      const factor = 1.2 ** -Math.max(-1, Math.min(delta, 1))
      cursor.current = {
        x: (event.clientX - content.left) / scale, y: (event.clientY - content.top) / scale,
        left: event.clientX - view.left, top: event.clientY - view.top,
      }
      setZoom(previous => clampZoom((previous === 'fit' ? scale : previous) * factor))
    }
    // React delegates wheel events passively. Only this canvas needs to cancel browser zoom.
    el.addEventListener('wheel', wheel, { passive: false })
    return () => el.removeEventListener('wheel', wheel)
  }, [scale])
  useLayoutEffect(() => {
    const el = viewport.current!
    const anchor = cursor.current
    cursor.current = undefined
    if (zoom === 'fit') el.scrollTo(0, 0)
    else if (anchor) el.scrollTo(anchor.x * scale - anchor.left, anchor.y * scale - anchor.top)
  }, [zoom, scale, size, width, height])
  function changeScale(value: number, focus = false) {
    const el = viewport.current!
    const card = focus && graph.cards.find(c => c.item === selected)
    const shape = focus && graph.shapes.find(s => s.item === selected)
    const x = card ? card.x + card.w / 2 : shape ? shape.x : Math.min(width / 2, size.w / scale / 2) + el.scrollLeft / scale
    const y = card ? card.y : shape ? shape.y : Math.min(height / 2, size.h / scale / 2) + el.scrollTop / scale
    const next = clampZoom(value)
    cursor.current = undefined
    setZoom(next)
    requestAnimationFrame(() => el.scrollTo(x * next - size.w / 2, y * next - size.h / 2))
  }
  return <div className={'flow-board mode-' + mode} ref={board}>
    <div className="flow-viewport" ref={viewport}
      onPointerDown={e => {
        if (e.pointerType !== 'mouse' || e.button || (e.target as Element).closest('button, [role=button]')) return
        const el = e.currentTarget
        drag.current = { x: e.clientX + el.scrollLeft, y: e.clientY + el.scrollTop }
        el.setPointerCapture(e.pointerId)
      }}
      onPointerMove={e => {
        if (drag.current) e.currentTarget.scrollTo(drag.current.x - e.clientX, drag.current.y - e.clientY)
      }}
      onLostPointerCapture={() => { drag.current = undefined }}>
      {!graph.cards.length && !graph.shapes.length && <div className="flow-no-data">近 1 小时没有可绘制的{weight === 'requests' ? '请求' : '响应流量'}，可切换到树形查看路由。</div>}
      <div className="flow-sheet" ref={sheet} style={{ width: width * scale, height: graph.height * scale }}>
        <div className="flow-scene" style={{ width, height: graph.height, transform: 'scale(' + scale + ')' }}>
          <svg width={width} height={graph.height}>
            {graph.links.map(link => <path key={link.key} d={link.d} strokeWidth={link.thickness} className={related(link.key, active) ? 'lit' : ''} />)}
            <TrafficShapes graph={graph} active={active} selected={selected} weight={weight} pick={pick} hover={setHover} />
          </svg>
          {graph.cards.map(({ item, x, w, y, level }) => {
            const { key, name, note, site, target, flow } = item
            const expandable = level === 1 && item.children.length > 0
            return <div key={key} style={{ left: x, width: w, top: y }}
              className={'flow-node level-' + level + (related(key, active) ? ' lit' : ' dim')}
              onMouseEnter={() => setHover(key)} onMouseLeave={() => setHover('')}>
              <button type="button" aria-pressed={key === selected.key} onClick={() => pick(item)} title={[name, note].join(' · ')}>
                <span className="flow-symbol">{level === 0 ? <IconCloud /> : level === 1 ? <IconDesktop /> : level === 2 ? <IconApps />
                  : target?.kind === 'static' ? <IconFolder /> : target?.kind === 'direct' ? <IconLink /> : <IconStorage />}</span>
                <span className="flow-copy"><strong>{name}</strong>{note && <small>{note}</small>}</span>
                {level === 2 && site && mode !== 'radial' && <small className="flow-port">{ports(site)}</small>}
                {level > 0 && <i className={'flow-dot ' + flow} />}
              </button>
              {expandable && <button type="button" className="flow-fold" aria-expanded={!folded.has(key)}
                aria-label={(folded.has(key) ? '展开 ' : '收起 ') + name} onClick={() => toggle(item)}>
                {item.children.length}{folded.has(key) ? <IconRight /> : <IconDown />}
              </button>}
            </div>
          })}
        </div>
      </div>
    </div>
    <div className="flow-zoom" title="按住 Ctrl 滚动鼠标滚轮缩放画布">
      <button title="缩小" onClick={() => changeScale(scale / 1.2)}><IconMinus /></button>
      <span>{Math.round(scale * 100)}%</span>
      <button title="放大" onClick={() => changeScale(scale * 1.2)}><IconPlus /></button>
      <button title="1:1 原始大小" aria-pressed={zoom === 1} onClick={() => changeScale(1, true)}><IconOriginalSize /></button>
      <button title="适应画布" aria-pressed={zoom === 'fit'} onClick={() => setZoom('fit')}>自适应</button>
    </div>
  </div>
}

function Trend({ id, machine, nodeId = '' }: { id: string; machine: boolean; nodeId?: string }) {
  const query = useResource(signal => request<SeriesPoint[]>('/metrics/series?' + new URLSearchParams({
    id, nodeId, group: machine ? 'node' : 'service', range: '1h',
  }), 'GET', undefined, signal), [id, machine, nodeId], 30000)
  if (query.error) return <ErrorBox error={query.error} />
  if (query.loading) return <small>正在读取趋势…</small>
  return <InteractiveChart title={machine ? '请求 / 秒' : '请求趋势'} summary="近 1 小时" height={112}
    points={query.data || []} lines={[{ label: machine ? 'QPS' : '请求数', color: 'var(--brand)',
      get: p => machine ? p.qps : p.requests, format: v => fmt(v, machine ? 2 : 0) }]} />
}

function Stats({ values }: { values: [string, string][] }) {
  return <div className="flow-stats">{values.map(([name, value]) => <div key={name}><small>{name}</small><strong>{value}</strong></div>)}</div>
}

function Inspector({ item, masked, cert, pick }: {
  item: Item; masked: boolean; cert?: Cert; pick: (item: Item) => void
}) {
  const { node, site, target, group, children, paths, report } = item
  const metrics = node && freshMetrics(node)
  const from = location.hash
  const link = (tab: string) => routeURL('services/detail', { id: site?.id, tab, from })
  const health = site && certificateHealth(site, cert)
  const kind = target ? target.kind === 'static' ? '静态目录' : target.kind === 'group' ? '上游服务' : '直连地址'
    : site ? 'Web 服务' : item.key === 'root' ? '拓扑概览' : '接入机器'
  return <aside className="flow-info" aria-label="链路详情">
    <div className="flow-kind"><i className={'flow-dot ' + item.flow} />{kind}</div>
    <h2>{item.name}</h2>
    {target ? <>
      <div className="flow-meta">{item.note}</div>
      {!masked && <p className="flow-meta">{node?.name || '未分配'} · {site?.name}</p>}
      <h3>匹配路径</h3>
      {paths?.map((path, i) => <code key={i}>{masked ? '路径 ' + (i + 1) : path}</code>)}
      {group && node && <><h3>本机后端</h3>
        {usable(group, [node.id]) ? backendsFor(group, node.id).map((b, i) =>
          <code key={i}>{masked ? '后端 ' + (i + 1) : b.address}{b.backup && ' · 备用'}</code>) : <small>此机器没有可用后端</small>}
      </>}
      {!masked && <div className="flow-actions">
        {group && <a href={routeURL('upstreams', { q: group.name })}>上游服务</a>}
        <a href={link('routing')}>查看路由</a>
      </div>}
    </> : site ? <>
      <div className="flow-meta">{!site.enabled ? '已停用 · ' : ''}{ports(site)} · {health?.label}</div>
      {site.enabled && !children.length && <small>暂无结构化路由目标</small>}
      <h3>{node ? masked ? '本机' : node.name : '未分配'} · 近 1 小时</h3>
      {report ? <Stats values={[['请求数', fmt(report.requests)], ['响应流量', bytes(report.bytes)],
        ['4xx', fmt(report.errors4xx)], ['5xx', fmt(report.errors5xx)], ['平均耗时', fmt(report.avgLatencyMs, 1) + ' ms'],
        ['绑定机器', fmt(site.nodeIds?.length || 0)]]} /> : <small>暂无访问统计</small>}
      {report?.incomplete && <small>部分采样缺失</small>}
      {!masked && <div className="flow-actions"><a href={link('overview')}>服务详情</a><a href={link('routing')}>域名与路由</a><a href={link('logs')}>访问日志</a></div>}
      {node && <Trend id={site.id} nodeId={node.id} machine={false} />}
      <h3>绑定域名 · {domains(site).length}</h3>
      {domains(site).map((d, i) => masked ? <code key={i}>域名 {i + 1}</code> :
        <a className="flow-row" key={d} href={routeURL('domains/detail', { site: site.id, host: d, from })}>
          {d}{site.disabledDomains?.includes(d) && '（停用）'}<IconRight /></a>)}
    </> : node ? <>
      <div className="flow-meta">{node.status === 'online' ? '在线' : node.status === 'offline' ? '离线' : '待接入'}
        {!masked && ' · ' + (node.address || node.hostname || '—')}</div>
      <h3>最近采样 · 整机</h3>
      <Stats values={[['QPS', fmt(qps(node), 2)], ['活跃连接', fmt(metrics?.connections)],
        ['CPU %', fmt(metrics?.cpuPercent)], ['内存 %', fmt(metrics?.memoryPercent)]]} />
      {node.applyError && <small>配置应用失败</small>}
      {!masked && <div className="flow-actions"><a href={routeURL('nodes/detail', { id: node.id, from })}>机器详情</a>
        <a href={routeURL('nodes/detail', { id: node.id, tab: 'logs', from })}>机器日志</a></div>}
      <Trend id={node.id} machine />
    </> : <p className="flow-meta">{item.note}</p>}
    {!!children.length && <><h3>{site ? '路由目标' : item.key === 'root' ? '接入机器' : '关联服务'} · {children.length}</h3>
      {children.map(child => <button className="flow-row" key={child.key} onClick={() => pick(child)}>{child.name}<IconRight /></button>)}
    </>}
  </aside>
}

export default function TopologyTree({ sites, nodes, certs, upstreams, reports, updatedAt }: Inventory) {
  const { params, setParams } = useHashRoute()
  const worker = params.get('worker') || '', search = params.get('q') || '', issues = params.get('filter') === 'issues'
  const [masked, setMasked] = useState(false)
  const [choice, setChoice] = useState('')
  const [folded, setFolded] = useState(() => {
    const initial = new Set<string>()
    if (sites.length > 12 && nodes.length > 1 && !worker && !search && !issues && !params.has('layout')) {
      for (const n of nodes) {
        if (sites.filter(s => s.nodeIds?.includes(n.id)).length > 4) initial.add('root/' + n.id)
      }
    }
    return initial
  })
  const certificates = new Map(certs.map(c => [c.id, c]))
  const mode = (Object.keys(layouts) as Layout[]).find(m => m === params.get('layout')) || 'tree'
  const [weight, setWeight] = useState<Weight>('requests')
  const stats = new Map(reports.map(r => [r.nodeId + '/' + r.id, r]))
  const branches = topologyBranches(sites, nodes, upstreams, certificates)
  const matches = new Set<string>()
  const machines = new Map<string, Item>()
  const query = search.trim().toLowerCase()
  const machineName = (n: NodeRow) => masked ? '机器 ' + (nodes.indexOf(n) + 1) : n.name
  const root: Item = { key: 'root', name: '访问入口', note: '', flow: 'idle', children: [] }
  for (const { site, worker: node, destinations, flow } of branches) {
    if (worker && node?.id !== worker) continue
    const name = masked ? '服务 ' + (sites.indexOf(site) + 1) : site.name
    const machine = node ? machineName(node) : '未分配'
    const key = 'root/' + (node?.id || '-') + '/' + site.id
    const targets: Item[] = destinations.map(({ target, paths, flow, group }, i) => ({
      key: key + '/' + i, target, paths, flow, site, node, group, children: [],
      name: masked ? '目标 ' + (i + 1) : target.name, note: masked ? paths.length + ' 条路径' : target.description,
    }))
    const sample = stats.get(node?.id + '/' + site.id)
    const report = sample?.firstSample || sample?.sampleCount ? sample : undefined
    const status = targets.some(t => t.flow === 'bad') ? 'bad' : flow === 'good' && report?.errors5xx ? 'warn' : flow
    if (issues && status !== 'bad' && status !== 'warn' && !(site.enabled && !node)) continue
    const hosts = domains(site)
    if (query) {
      const fields = [machine, name, ports(site), ...targets.map(t => t.name)]
      if (!masked) {
        fields.push(node?.address || '', node?.hostname || '', ...hosts)
        for (const t of targets) {
          fields.push(t.note, ...(t.paths || []))
          if (node && t.group) fields.push(...backendsFor(t.group, node.id).map(b => b.address))
        }
      }
      if (!fields.some(s => s.toLowerCase().includes(query))) continue
    }
    matches.add(site.id)
    const id = node?.id || '-'
    if (!machines.has(id)) machines.set(id, {
      key: 'root/' + id, name: machine, node, children: [],
      note: node ? node.status === 'offline' ? '离线' : node.status !== 'online' ? '待接入' : fmt(qps(node), 2) + ' QPS'
        : '暂无接入机器',
      flow: !node ? 'idle' : node.applyError || node.status === 'offline' ? 'bad' : node.status === 'online' ? 'good' : 'warn',
    })
    const note = masked ? hosts.length + ' 个域名' : (hosts[0] || '默认入口') + (hosts.length > 1 ? ' +' + (hosts.length - 1) : '')
    machines.get(id)!.children.push({ key, name, node, site, report, note: (!site.enabled ? '已停用 · ' : '') + note, flow: status, children: targets })
  }
  root.children = [...machines.values()]
  root.note = matches.size + ' 个服务'
  const totals = root.children.flatMap(m => m.children.flatMap(s => s.report ? [s.report] : []))
  const total = (field: 'requests' | 'bytes' | 'errors5xx') => totals.length ? totals.reduce((sum, r) => sum + r[field], 0) : undefined
  const graph = layout(root, folded, mode, weight)
  const visible = root.children.flatMap(m => folded.has(m.key) ? [m] : [m, ...m.children.flatMap(s => [s, ...s.children])])
  const selected = choice === root.key && visible.length ? root : visible.find(i => i.key === choice)
    || visible.find(i => i.site && !i.target && (isTree(mode) || i.report?.[weight])) || visible[0]
  const hasFolded = root.children.some(m => folded.has(m.key))
  function filter(patch: Record<string, string | undefined>) {
    setChoice('')
    setFolded(new Set())
    setParams(patch, { replace: true })
  }
  function toggle(item: Item) {
    const next = new Set(folded)
    if (!next.delete(item.key)) {
      next.add(item.key)
      if (selected?.key.startsWith(item.key + '/')) setChoice(item.key)
    }
    setFolded(next)
  }
  return <>
    <div className="flow-tools">
      <input className="compact-select" type="search" aria-label="搜索链路" value={search}
        placeholder={masked ? '搜索编号或端口' : '搜索域名、服务、路径或后端'} onChange={e => filter({ q: e.target.value })} />
      <select className="compact-select" aria-label="筛选机器" value={worker} onChange={e => filter({ worker: e.target.value })}>
        <option value="">全部机器</option>{nodes.map(n => <option key={n.id} value={n.id}>{machineName(n)}</option>)}
      </select>
      <Button title="筛选未分配、同步异常、证书预警、上游不可用或有 5xx 的服务" type={issues ? 'primary' : 'secondary'} aria-pressed={issues} onClick={() => filter({ filter: issues ? undefined : 'issues' })}>仅异常</Button>
      <span className="flow-spacer" />
      <select className="compact-select" aria-label="拓扑布局" value={mode}
        onChange={e => setParams({ layout: e.target.value }, { replace: true })}>
        {Object.entries(layouts).map(([id, label]) => <option key={id} value={id}>{label}</option>)}
      </select>
      {!isTree(mode) && <select className="compact-select" aria-label="流量指标" value={weight} onChange={e => setWeight(e.target.value as Weight)}>
        <option value="requests">请求数</option><option value="bytes">响应流量</option>
      </select>}
      <Button icon={masked ? <IconEyeInvisible /> : <IconEye />} aria-pressed={masked}
        onClick={() => { setMasked(!masked); filter({ q: undefined }) }}>{masked ? '取消脱敏' : '脱敏'}</Button>
      <Button disabled={!selected} onClick={() => {
        setFolded(new Set(hasFolded ? [] : root.children.map(m => m.key)))
        setChoice('')
      }}>{hasFolded && selected ? '全部展开' : '全部收起'}</Button>
    </div>
    {!selected ? <div className="flow-empty">{sites.length ? <>没有匹配的链路 <Button onClick={() => filter({ worker: undefined, q: undefined, filter: undefined })}>重置筛选</Button></> : '暂无 Web 服务'}</div> :
      <div className="flow-layout">
        <section className="flow-main">
          <div className="flow-summary">
            <span>已保存路由 · <b>{matches.size}</b> 个服务</span>
            <span title="按筛选命中的机器和服务汇总">近 1 小时 · 匹配合计</span>
            <span><b>{fmt(total('requests'))}</b> 次请求</span>
            <span><b>{bytes(total('bytes'))}</b></span>
            <span>5xx <b>{fmt(total('errors5xx'))}</b></span>
            {totals.some(r => r.incomplete) && <span>采样不完整</span>}
            {updatedAt && <small>{new Date(updatedAt).toLocaleTimeString('zh-CN')} 更新</small>}
          </div>
          <Canvas key={[worker, search, issues, mode].join('|')} mode={mode} weight={weight} graph={graph} selected={selected} pick={i => setChoice(i.key)} folded={folded} toggle={toggle} />
        </section>
        <Inspector key={selected.key} item={selected} masked={masked}
          pick={i => { setChoice(i.key); if (folded.has(selected.key)) toggle(selected) }}
          cert={certificates.get(selected.site?.certificateId || '')} />
      </div>}
  </>
}
