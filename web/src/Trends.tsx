import { useState } from 'react'
import { fmt, ident, request, time, useResource } from './api'
import type { Metric, NodeRow, Site } from './models'
import { ErrorBox, Panel } from './ui'

type Range = '1h' | '24h' | '7d' | '30d' | '90d'
type Series = 'qps' | 'requests' | 'e4' | 'e5' | 'latency' | 'bytes' | 'cpu' | 'mem' | 'connections'
const metricNames: Record<Series, string> = {
  qps: 'QPS（请求 / 秒）',
  requests: '请求量',
  e4: '4xx 请求',
  e5: '5xx 请求',
  latency: '平均延时（ms）',
  bytes: '响应流量（字节）',
  cpu: 'CPU 使用率（%）',
  mem: '内存使用率（%）',
  connections: '连接数',
}
type Point = { t: number; value: number }
function Chart({ points, kind }: { points: Point[]; kind: Series }) {
  if (!points.length)
    return (
      <div className="chart-empty">
        <span>此时间范围暂无可用采样</span>
      </div>
    )
  const max = Math.max(1, ...points.map((p) => p.value)),
    start = points[0].t,
    end = points[points.length - 1].t
  const pos = points.map((p) => ({
    x: start === end ? 365 : 44 + (650 * (p.t - start)) / (end - start),
    y: 160 - (138 * p.value) / max,
    ...p,
  }))
  // Keep the highest value in each horizontal pixel bucket so busy spikes stay visible.
  const display = pos.filter(
    (p, i) =>
      i === 0 ||
      i === pos.length - 1 ||
      Math.floor(p.x) !== Math.floor(pos[i - 1].x) ||
      p.value > pos[i - 1].value,
  )
  const line = display.map((p) => p.x.toFixed(1) + ',' + p.y.toFixed(1)).join(' ')
  return (
    <>
      <svg
        className="chart"
        viewBox="0 0 710 180"
        role="img"
        aria-label={metricNames[kind] + '趋势'}
        preserveAspectRatio="none"
      >
        <defs>
          <linearGradient id="chartwash" x1="0" y1="0" x2="0" y2="1">
            <stop stopColor="#49a894" stopOpacity=".26" />
            <stop offset="1" stopColor="#49a894" stopOpacity=".02" />
          </linearGradient>
        </defs>
        {[0, 1, 2, 3].map((i) => (
          <g key={i}>
            <line
              x1="44"
              x2="695"
              y1={160 - 46 * i}
              y2={160 - 46 * i}
              stroke="#e3e9eb"
              strokeDasharray="3 4"
            />
            <text x="36" y={164 - 46 * i} textAnchor="end" fontSize="10" fill="#74838e">
              {fmt((max * i) / 3, 1)}
            </text>
          </g>
        ))}
        <polygon
          fill="url(#chartwash)"
          points={pos[0].x + ',160 ' + line + ' ' + pos[pos.length - 1].x + ',160'}
        />
        <polyline
          fill="none"
          stroke="#278b79"
          strokeWidth="2"
          vectorEffect="non-scaling-stroke"
          points={line}
        />
        {pos.length === 1 && <circle cx={pos[0].x} cy={pos[0].y} r="3" fill="#278b79" />}
      </svg>
      <div className="chart-labels">
        <span>{time(start)}</span>
        <span>{time(end)}</span>
      </div>
    </>
  )
}

type Group = 'node' | 'machine' | 'service'
const machine = (n: NodeRow) => n.hostname || n.address || n.id
const duration = { '1h': 3600, '24h': 86400, '7d': 604800, '30d': 2592000, '90d': 7776000 }

function series(histories: Metric[][], range: Range, kind: Series, service: string): Point[] {
  const buckets = new Map<number, { total: number; weight: number; time: number }>()
  const step = (duration[range] * 1000) / 600
  for (const history of histories) {
    for (let i = 0; i < history.length; i++) {
      const sample = history[i],
        end = Date.parse(sample.time)
      if (!Number.isFinite(end)) continue
      const sites = (sample.sites || []).filter((s) => !service || s.siteId === service)
      if (service && !sites.length) continue
      const logged = sites.reduce((a, s) => a + s.requests, 0),
        count = service ? logged : sample.requests
      let value = 0,
        weight = 1
      switch (kind) {
        case 'requests':
          value = count
          break
        case 'qps': {
          const seconds = i ? (end - Date.parse(history[i - 1].time)) / 1000 : 0
          if (seconds <= 0) continue
          value = count / seconds
          break
        }
        case 'e4':
          value = sites.reduce((a, s) => a + s.errors4xx, 0)
          break
        case 'e5':
          value = sites.reduce((a, s) => a + s.errors5xx, 0)
          break
        case 'latency':
          value = sites.reduce((a, s) => a + s.sumLatencyMs, 0)
          weight = logged
          if (!weight) continue
          break
        case 'bytes':
          value = sites.reduce((a, s) => a + s.bytes, 0)
          break
        case 'cpu':
          value = sample.cpuPercent
          break
        case 'mem':
          value = sample.memoryPercent
          break
        case 'connections':
          value = sample.connections
          break
      }
      const k = Math.floor(end / step),
        bucket = buckets.get(k) || { total: 0, weight: 0, time: end }
      bucket.total += value
      bucket.weight += weight
      bucket.time = Math.max(bucket.time, end)
      buckets.set(k, bucket)
    }
  }
  return Array.from(buckets.values())
    .sort((a, b) => a.time - b.time)
    .map((b) => ({
      t: b.time,
      value: ['cpu', 'mem', 'latency'].includes(kind) ? b.total / b.weight : b.total,
    }))
}

export default function Trends({
  nodes,
  sites,
  range,
  setRange,
  epoch,
}: {
  nodes: NodeRow[]
  sites: Site[]
  range: Range
  setRange: (r: Range) => void
  epoch: number
}) {
  const [group, setGroup] = useState<Group>('node'),
    [id, setId] = useState(''),
    [kind, setKind] = useState<Series>('qps')
  const choices =
    group === 'service'
      ? sites.map((s) => [s.id, s.name])
      : group === 'machine'
        ? [...new Set(nodes.map(machine))].map((id) => [id, id])
        : [...nodes]
            .sort((a, b) => Number(b.status === 'online') - Number(a.status === 'online'))
            .map((n) => [n.id, n.name])
  const chosen = choices.find(([k]) => k === id)?.[0] || choices[0]?.[0] || ''
  // Services can move between Workers within the selected period, so include their former hosts.
  const ids = (
    !chosen
      ? []
      : group === 'service'
        ? nodes
        : group === 'machine'
          ? nodes.filter((n) => machine(n) === chosen)
          : nodes.filter((n) => n.id === chosen)
  )
    .map((n) => n.id)
    .sort()
  const query = useResource(
    async (signal) => {
      const out: Metric[][] = []
      for (let i = 0; i < ids.length; i += 4)
        out.push(
          ...(await Promise.all(
            ids
              .slice(i, i + 4)
              .map((id) =>
                request<Metric[]>(
                  '/nodes/' + ident(id) + '/metrics?range=' + range,
                  'GET',
                  undefined,
                  signal,
                ),
              ),
          )),
        )
      return out
    },
    [ids.join(','), range, epoch],
    10000,
  )
  const chartKind =
    group === 'service' && ['cpu', 'mem', 'connections'].includes(kind) ? 'requests' : kind
  return (
    <Panel
      title="负载趋势"
      tools={
        <select aria-label="时间范围" value={range} onChange={(e) => setRange(e.target.value as Range)}>
          <option value="1h">近 1 小时</option>
          <option value="24h">近 24 小时</option>
          <option value="7d">近 7 天</option>
          <option value="30d">近 30 天</option>
          <option value="90d">近 90 天</option>
        </select>
      }
    >
      <div className="toolbar">
        <select
          aria-label="趋势维度"
          value={group}
          onChange={(e) => {
            setGroup(e.target.value as Group)
            setId('')
          }}
        >
          <option value="node">Worker</option>
          <option value="machine">机器</option>
          <option value="service">服务</option>
        </select>
        <select aria-label="趋势对象" value={chosen} onChange={(e) => setId(e.target.value)}>
          {!choices.length && <option value="">暂无数据源</option>}
          {choices.map(([id, name]) => (
            <option key={id} value={id}>
              {name}
            </option>
          ))}
        </select>
        <select
          aria-label="趋势指标"
          value={chartKind}
          onChange={(e) => setKind(e.target.value as Series)}
        >
          {Object.entries(metricNames)
            .filter(([id]) => group !== 'service' || !['cpu', 'mem', 'connections'].includes(id))
            .map(([id, label]) => (
              <option key={id} value={id}>
                {label}
              </option>
            ))}
        </select>
      </div>
      <ErrorBox error={query.error} />
      <Chart
        points={series(query.data || [], range, chartKind, group === 'service' ? chosen : '')}
        kind={chartKind}
      />
    </Panel>
  )
}
