import { useMemo, useState } from 'react'
import { IconBranch, IconDashboard, IconDesktop, IconThunderbolt } from '@arco-design/web-react/icon'
import { fmt, ident, request, useResource } from './api'
import { bytes } from './models'
import type { Cert, HostReport, NodeRow, Report, Site, Upstream } from './models'
import { Chip, ErrorBox, Grid, Heading, Panel, Refresh, Segments } from './ui'
import { NodeSheet } from './node-ui'
import Trends from './Trends'
import OverviewAttention from './OverviewAttention'
import Topology from './Topology'
import TrafficDetail from './TrafficDetail'
import { certificateHealth, freshMetrics } from './service-health'

const windows = [
  ['1h', '近 1 小时'],
  ['24h', '近 24 小时'],
  ['7d', '近 7 天'],
  ['30d', '近 30 天'],
  ['90d', '近 90 天'],
] as const
type Range = (typeof windows)[number][0]
const rangeMinutes: Record<Range, number> = { '1h': 60, '24h': 1440, '7d': 10080, '30d': 43200, '90d': 129600 }
type SortKey = 'requests' | 'qps' | 'errorRate' | 'bytes' | 'latency'

function errorRate(r: Report) {
  return r.requests > 0 ? ((r.errors4xx + r.errors5xx) / r.requests) * 100 : 0
}

export default function Overview() {
  const [range, setRange] = useState<Range>('1h'),
    [group, setGroup] = useState<'node' | 'machine' | 'service'>('service'),
    [sortKey, setSortKey] = useState<SortKey>('requests'),
    [sortAsc, setSortAsc] = useState(false),
    [epoch, setEpoch] = useState(0),
    [focus, setFocus] = useState(''),
    [traffic, setTraffic] = useState<Report>()

  const inventory = useResource(
    async (s) => {
      const [sites, certs, upstreams] = await Promise.all([
        request<Site[]>('/services?view=summary', 'GET', undefined, s),
        request<Cert[]>('/certificates', 'GET', undefined, s),
        request<Upstream[]>('/upstreams', 'GET', undefined, s),
      ])
      return { sites, certs, upstreams }
    },
    [],
  )
  const workerState = useResource(
    (signal) => request<NodeRow[]>('/nodes?view=summary', 'GET', undefined, signal),
    [],
    20000,
  )
  const hourly = useResource(
    (signal) => request<Report[]>('/reports?range=1h&group=service', 'GET', undefined, signal),
    [],
    30000,
  )
  const hostReports = useResource(
    (signal) => request<HostReport[]>('/reports?range=1h&group=host', 'GET', undefined, signal),
    [],
    30000,
  )
  const otherRange = useResource<Report[]>(
    (signal) => range === '1h' ? Promise.resolve([]) : request('/reports?range=' + range + '&group=service', 'GET', undefined, signal),
    [range],
    range === '1h' ? 0 : 30000,
  )
  const serviceReports = range === '1h' ? hourly : otherRange
  const groupedReports = useResource<Report[]>(
    (signal) => group === 'service' ? Promise.resolve([]) : request('/reports?range=' + range + '&group=' + group, 'GET', undefined, signal),
    [range, group],
    group === 'service' ? 0 : 30000,
  )
  const reports = group === 'service' ? serviceReports : groupedReports

  const nodes = workerState.data?.filter((n) => n.status !== 'retired') || [],
    online = nodes.filter((n) => n.status === 'online'),
    offline = nodes.filter((n) => n.status === 'offline'),
    pending = nodes.length - online.length - offline.length,
    sampled = online.filter((n) => freshMetrics(n)),
    focused = nodes.find((n) => n.id === focus)
  const rates = sampled.map((n) => n.requestsPerSecond).filter((v): v is number => v != null)
  const certById = new Map((inventory.data?.certs || []).map((cert) => [cert.id, cert]))
  const hasFailed = nodes.some((node) => node.applyError || (node.status === 'offline' &&
    inventory.data?.sites.some((site) => site.enabled && site.nodeIds?.includes(node.id)))) ||
    inventory.data?.sites.some((site) => site.enabled && certificateHealth(site, certById.get(site.certificateId || '')).tone === 'bad')
  const hasWarnings = !!(offline.length || pending || nodes.some((node) => node.desiredRevision !== node.appliedRevision) ||
    inventory.data?.sites.some((site) => site.enabled &&
      (!site.nodeIds?.length || certificateHealth(site, certById.get(site.certificateId || '')).tone === 'warn')))

  const refresh = () => {
    inventory.reload()
    workerState.reload()
    hourly.reload()
    hostReports.reload()
    if (range !== '1h') otherRange.reload()
    if (group !== 'service') groupedReports.reload()
    setEpoch((v) => v + 1)
  }

  const sortedReports = useMemo(() => {
    const list = [...(reports.data || [])]
    const dir = sortAsc ? 1 : -1
    list.sort((a, b) => {
      const val = (r: Report) =>
        sortKey === 'requests'
          ? r.requests
          : sortKey === 'qps'
            ? r.requestsPerSecond
            : sortKey === 'errorRate'
              ? errorRate(r)
              : sortKey === 'bytes'
                ? r.bytes
                : r.avgLatencyMs
      return (val(a) - val(b)) * dir
    })
    return list
  }, [reports.data, sortKey, sortAsc])

  function toggleSort(key: SortKey) {
    if (sortKey === key) setSortAsc((v) => !v)
    else {
      setSortKey(key)
      setSortAsc(false)
    }
  }
  const sortMark = (key: SortKey) => (sortKey === key ? (sortAsc ? ' ↑' : ' ↓') : '')

  const stats = [
    {
      title: '在线 Worker',
      value: workerState.data ? `${online.length} / ${nodes.length}` : '—',
      sub: !workerState.data ? '正在读取' : offline.length || pending ? [offline.length ? offline.length + ' 台离线' : '', pending ? pending + ' 台待接入' : ''].filter(Boolean).join(' · ') : nodes.length ? '全部在用节点在线' : '尚未接入节点',
      icon: IconDesktop,
      href: '#nodes',
    },
    {
      title: '启用服务',
      value: inventory.data ? inventory.data.sites.filter((s) => s.enabled).length : '—',
      sub: inventory.data ? (inventory.data.sites.filter((s) => !s.enabled).length + ' 个已停用') : '正在读取',
      icon: IconBranch,
      href: '#services',
    },
    {
      title: '实时请求速率',
      value: rates.length
        ? fmt(
            rates.reduce((sum, v) => sum + v, 0),
            2,
          )
        : '—',
      sub: '全集群在线节点 · req/s',
      icon: IconThunderbolt,
    },
    {
      title: '当前活跃连接',
      value: sampled.length ? fmt(sampled.reduce((v, n) => v + n.metrics!.connections, 0)) : '—',
      sub: '最近一次 Nginx 采样',
      icon: IconDashboard,
    },
  ]

  return (
    <>
      <Heading title="运行总览">
        <Segments value={range} onChange={setRange} items={windows} />
        <Refresh click={refresh} loading={inventory.loading || workerState.loading} />
      </Heading>
      <ErrorBox error={inventory.error || workerState.error || hostReports.error || hourly.error || serviceReports.error || reports.error} />
      <div className={'health-banner overview-health' + (hasFailed ? ' bad' : hasWarnings ? ' warn' : '')}>
        <span className="health-banner-title"><i className="pulse-dot" />
          {!inventory.data || !workerState.data ? (inventory.error || workerState.error) ? '无法读取集群状态' : '正在读取集群状态' : hasFailed ? '集群有异常' : hasWarnings ? '集群有待关注事项' : '集群运行正常'}
        </span>
        {!!offline.length && <a href="#nodes">{offline.length} 台 Worker 离线</a>}
        {!!pending && <a href="#nodes">{pending} 台 Worker 待接入</a>}
      </div>

      <section className="cluster-rollup" aria-label="当前集群状态">
        {stats.map(({ title, sub, value, icon: Icon, href }) => {
          const content = <>
            <span className="cluster-stat-label"><Icon /> {title}</span>
            <strong>{value}</strong>
            <small>{sub}</small>
          </>
          return href ? <a key={title} href={href}>{content}</a> : <div key={title}>{content}</div>
        })}
      </section>

      <Topology nodes={nodes} sites={inventory.data?.sites || []} upstreams={inventory.data?.upstreams || []}
        certs={inventory.data?.certs || []} reports={hostReports.data || []} ready={!!inventory.data && !!workerState.data} inspectNode={setFocus} />
      <div className="operations-overview">
        <OverviewAttention
          nodes={nodes}
          sites={inventory.data?.sites || []}
          certificates={inventory.data?.certs || []}
          reports={serviceReports.data || []}
          minutes={rangeMinutes[range]}
          ready={!!inventory.data && !!workerState.data && !!serviceReports.data && !inventory.error && !workerState.error && !serviceReports.error}
          inspectNode={setFocus}
        />
        <Trends nodes={nodes} sites={inventory.data?.sites || []} range={range} epoch={epoch} onRange={setRange} />
      </div>

      <Panel
        title="访问统计报表"
        tools={
          <Segments
            value={group}
            onChange={(value) => { setGroup(value); setTraffic(undefined) }}
            items={[
              ['service', '按服务'],
              ['node', '按 Worker'],
              ['machine', '按机器'],
            ]}
          />
        }
        flush
      >
        <div className="report-period">
          <Chip tone="blue">{windows.find(([id]) => id === range)?.[1]}</Chip>
          <a
            className="link-button push-right"
            href={'/api/reports?format=csv&group=' + group + '&range=' + range}
            download
          >
            导出 CSV
          </a>
        </div>
        <Grid
          rows={sortedReports}
          rowKey={(r) => r.id}
          empty="此维度尚无访问统计"
          columns={[
            {
              title: group === 'node' ? 'Worker' : group === 'machine' ? '机器' : '服务',
              cell: (r) => group === 'service' && inventory.data?.sites.some((site) => site.id === r.id)
                ? <a className="link-button" href={'#services?site=' + ident(r.id)}>{r.name || r.id}</a>
                : <strong>{r.name || r.id}</strong>,
            },
            {
              title: (
                <button type="button" className="sort-th" onClick={() => toggleSort('requests')}>
                  请求总数{sortMark('requests')}
                </button>
              ),
              cell: (r) => <span className="num-cell">{r.sampleCount ? fmt(r.requests) : '—'}</span>,
            },
            {
              title: (
                <button type="button" className="sort-th" onClick={() => toggleSort('qps')}>
                  均 QPS{sortMark('qps')}
                </button>
              ),
              cell: (r) => (
                <span className="num-cell">{r.sampleCount ? fmt(r.requestsPerSecond, 2) : '—'}</span>
              ),
            },
            {
              title: '4xx / 5xx',
              cell: (r) =>
                r.sampleCount ? (
                  <span className="num-cell">
                    {fmt(r.errors4xx)} /{' '}
                    <span className={r.errors5xx > 0 ? 'danger-text' : ''}>{fmt(r.errors5xx)}</span>
                  </span>
                ) : (
                  '—'
                ),
            },
            {
              title: (
                <button type="button" className="sort-th" onClick={() => toggleSort('errorRate')}>
                  错误率{sortMark('errorRate')}
                </button>
              ),
              cell: (r) => {
                if (!r.sampleCount || !r.requests) return '—'
                const rate = errorRate(r)
                return (
                  <Chip tone={r.errors5xx > 0 || rate >= 5 ? 'bad' : rate >= 1 ? 'warn' : 'good'}>
                    {fmt(rate, 2)}%
                  </Chip>
                )
              },
            },
            {
              title: (
                <button type="button" className="sort-th" onClick={() => toggleSort('bytes')}>
                  响应流量{sortMark('bytes')}
                </button>
              ),
              cell: (r) => r.sampleCount ? <button type="button" className="link-button num-cell"
                title={fmt(r.bytes) + ' 字节 · 查看响应流量明细'} onClick={() => setTraffic(r)}>{bytes(r.bytes)}</button> : '—',
            },
            {
              title: (
                <button type="button" className="sort-th" onClick={() => toggleSort('latency')}>
                  平均延时{sortMark('latency')}
                </button>
              ),
              cell: (r) => (
                <span className="num-cell">
                  {r.sampleCount && r.requests ? fmt(r.avgLatencyMs, 1) + ' ms' : '—'}
                </span>
              ),
            },
          ]}
        />
      </Panel>
      {traffic && <TrafficDetail row={traffic} group={group} nodes={nodes}
        assigned={inventory.data?.sites.find((site) => site.id === traffic.id)?.nodeIds}
        minutes={rangeMinutes[range]} close={() => setTraffic(undefined)} />}
      {focused && (
        <NodeSheet
          node={focused}
          sites={inventory.data?.sites || []}
          close={() => setFocus('')}
          saved={refresh}
        />
      )}
    </>
  )
}
