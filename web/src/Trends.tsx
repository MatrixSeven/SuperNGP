import { useEffect, useRef, useState } from 'react'
import { fmt, request, time, useResource } from './api'
import { bytes } from './models'
import type { NodeRow, Site } from './models'
import { ErrorBox, Panel, Refresh, Segments } from './ui'

type Range = '1h' | '24h' | '7d' | '30d' | '90d'
type Group = 'cluster' | 'node' | 'service'
type TrendView = 'traffic' | 'errors' | 'latency' | 'resource'

export interface SeriesPoint {
  t: number
  qps: number
  requests: number
  errors4xx: number
  errors5xx: number
  avgLatencyMs: number
  bytes: number
  cpuPercent: number
  memoryPercent: number
  connections: number
}

interface LineDef {
  label: string
  color: string
  get: (p: SeriesPoint) => number
  format: (v: number) => string
}

function formatAxis(v: number, unit: 'num' | 'bytes' | 'ms' | 'pct') {
  if (unit === 'bytes') return bytes(v)
  if (unit === 'pct') return fmt(v, 0) + '%'
  if (unit === 'ms') return fmt(v, 0) + 'ms'
  if (v >= 1000000) return (v / 1000000).toFixed(1) + 'M'
  if (v >= 1000) return (v / 1000).toFixed(1) + 'k'
  return fmt(v, v < 10 ? 1 : 0)
}

export function InteractiveChart({
  title,
  summary,
  points,
  lines,
  unit = 'num',
  height = 155,
}: {
  title: string
  summary: string
  points: SeriesPoint[]
  lines: LineDef[]
  unit?: 'num' | 'bytes' | 'ms' | 'pct'
  height?: number
}) {
  const [hoverIdx, setHoverIdx] = useState<number | null>(null)
  const [hidden, setHidden] = useState<string[]>([])
  const visible = lines.filter((line) => !hidden.includes(line.label))
  const [w, setWidth] = useState(640)
  const chart = useRef<SVGSVGElement>(null)
  const needsPlot = points.length > 0
  useEffect(() => {
    const svg = chart.current
    if (!svg) return
    const observer = new ResizeObserver(([entry]) => setWidth(Math.max(220, Math.round(entry.contentRect.width))))
    observer.observe(svg)
    return () => observer.disconnect()
  }, [needsPlot])
  const h = height
  const padL = 52
  const padR = 14
  const padT = 14
  const padB = 20
  const plotW = w - padL - padR
  const plotH = h - padT - padB

  if (!points.length) {
    return (
      <div className="mini-chart-card">
        <div className="mini-chart-head">
          <strong>{title}</strong>
          <span>—</span>
        </div>
        <div className="chart-empty" style={{ height: height - 20 }}>
          <span>此时间范围暂无可用采样</span>
        </div>
      </div>
    )
  }

  const allVals = points.flatMap((p) => visible.map((l) => l.get(p)))
  const maxVal = Math.max(unit === 'pct' ? 10 : 1, ...allVals)
  const start = points[0].t
  const end = points[points.length - 1].t
  const xOf = (t: number) => (start === end ? padL + plotW / 2 : padL + (plotW * (t - start)) / (end - start))
  const yOf = (v: number) => padT + plotH - (plotH * v) / maxVal

  const activePoint = hoverIdx != null ? points[hoverIdx] : null
  const activeX = activePoint ? xOf(activePoint.t) : 0
  const tooltipRight = activePoint ? activeX > w * 0.58 : false

  return (
    <div className="mini-chart-card">
      <div className="mini-chart-head">
        <strong>{title}</strong>
        <span>{summary}</span>
      </div>
      <div className="chart-wrap">
        <svg
          ref={chart}
          className="chart"
          style={{ height }}
          viewBox={`0 0 ${w} ${h}`}
          role="img"
          aria-label={title}
          tabIndex={0}
          onBlur={() => setHoverIdx(null)}
          onKeyDown={(event) => {
            if (event.key !== 'ArrowLeft' && event.key !== 'ArrowRight') return
            event.preventDefault()
            setHoverIdx((index) => Math.max(0, Math.min(points.length - 1,
              index == null ? 0 : index + (event.key === 'ArrowRight' ? 1 : -1))))
          }}
          onMouseLeave={() => setHoverIdx(null)}
          onMouseMove={(e) => {
            const rect = e.currentTarget.getBoundingClientRect()
            const relX = ((e.clientX - rect.left) / rect.width) * w
            if (relX < padL || relX > w - padR) {
              setHoverIdx(null)
              return
            }
            const ratio = (relX - padL) / plotW
            const targetT = start + ratio * (end - start)
            let best = 0
            let bestDist = Infinity
            for (let i = 0; i < points.length; i++) {
              const dist = Math.abs(points[i].t - targetT)
              if (dist < bestDist) {
                bestDist = dist
                best = i
              }
            }
            setHoverIdx(best)
          }}
        >
          {[0, 1, 2, 3].map((i) => {
            const y = padT + (plotH * (3 - i)) / 3
            return (
              <g key={i}>
                <line
                  x1={padL}
                  x2={w - padR}
                  y1={y}
                  y2={y}
                  stroke="var(--line-soft)"
                  strokeDasharray={i === 0 ? undefined : '3 4'}
                />
                <text x={padL - 7} y={y + 3} textAnchor="end" fontSize="12" fill="var(--muted)">
                  {formatAxis((maxVal * i) / 3, unit)}
                </text>
              </g>
            )
          })}

          {visible.map((line, li) => {
            const coords = points.map((p) => `${xOf(p.t).toFixed(1)},${yOf(line.get(p)).toFixed(1)}`).join(' ')
            return (
              <g key={line.label}>
                {li === 0 && points.length > 1 && (
                  <polygon
                    fill={line.color}
                    fillOpacity="0.11"
                    points={`${xOf(points[0].t).toFixed(1)},${padT + plotH} ${coords} ${xOf(points[points.length - 1].t).toFixed(1)},${padT + plotH}`}
                  />
                )}
                <polyline
                  fill="none"
                  stroke={line.color}
                  strokeWidth="2"
                  strokeLinejoin="round"
                  vectorEffect="non-scaling-stroke"
                  points={coords}
                />
                {points.length === 1 && <circle cx={xOf(start)} cy={yOf(line.get(points[0]))} r="3" fill={line.color} />}
              </g>
            )
          })}

          {activePoint && (
            <g>
              <line
                x1={activeX}
                x2={activeX}
                y1={padT}
                y2={padT + plotH}
                stroke="#8aa0ad"
                strokeDasharray="2 2"
              />
              {visible.map((line) => (
                <circle
                  key={line.label}
                  cx={activeX}
                  cy={yOf(line.get(activePoint))}
                  r="3.5"
                  fill={line.color}
                  stroke="#fff"
                  strokeWidth="1.5"
                />
              ))}
            </g>
          )}
        </svg>

        {activePoint && (
          <div
            className="chart-tooltip"
            style={tooltipRight ? { right: '16px' } : { left: '58px' }}
          >
            <div>{time(activePoint.t)}</div>
            {visible.map((line) => (
              <div key={line.label}>
                {line.label}：<b>{line.format(line.get(activePoint))}</b>
              </div>
            ))}
          </div>
        )}
      </div>

      <div className="chart-labels">
        <span>{time(start)}</span>
        <span>{time(end)}</span>
      </div>
      {lines.length > 0 && (
        <div className="chart-legend">
          {lines.map((l) => (
            <button type="button" key={l.label} className="chart-legend-item" aria-pressed={!hidden.includes(l.label)}
              onClick={() => setHidden((current) => current.includes(l.label)
                ? current.filter((label) => label !== l.label) : [...current, l.label])}>
              <i className="chart-swatch" style={{ background: l.color }} />
              {l.label}
            </button>
          ))}
        </div>
      )}
    </div>
  )
}


export default function Trends({
  nodes,
  sites,
  range,
  epoch,
  onRange,
}: {
  nodes: NodeRow[]
  sites: Site[]
  range: Range
  epoch: number
  onRange: (range: Range) => void
}) {
  const [group, setGroup] = useState<Group>('cluster')
  const [id, setId] = useState('')
  const [viewMode, setViewMode] = useState<TrendView>('traffic')
  const panel = useRef<HTMLDivElement>(null)
  const [opened, setOpened] = useState(false)

  useEffect(() => {
    if (opened || !panel.current) return
    const observer = new IntersectionObserver(([entry]) => {
      if (entry.isIntersecting) setOpened(true)
    })
    observer.observe(panel.current)
    return () => observer.disconnect()
  }, [opened])

  const choices: [string, string][] =
    group === 'service'
      ? sites.map((s) => [s.id, s.name])
      : group === 'node'
        ? [...nodes]
            .sort((a, b) => Number(b.status === 'online') - Number(a.status === 'online'))
            .map((n) => [n.id, n.name])
        : []

  const chosen = group === 'cluster' ? '' : choices.find(([k]) => k === id)?.[0] || choices[0]?.[0] || ''

  const query = useResource(
    (signal) => {
      if (!opened || (group !== 'cluster' && !chosen)) return Promise.resolve([])
      const params = new URLSearchParams({ range, group })
      if (chosen) params.set('id', chosen)
      return request<SeriesPoint[]>('/metrics/series?' + params.toString(), 'GET', undefined, signal)
    },
    [opened, range, group, chosen, epoch],
  )

  const points = query.data || []
  const totalReqs = points.reduce((s, p) => s + p.requests, 0)
  const total4xx = points.reduce((s, p) => s + p.errors4xx, 0)
  const total5xx = points.reduce((s, p) => s + p.errors5xx, 0)
  const totalBytes = points.reduce((s, p) => s + p.bytes, 0)
  const peakQps = points.length ? Math.max(...points.map((p) => p.qps)) : 0
  const latencyPoints = points.filter((p) => p.avgLatencyMs > 0 && p.requests > 0)
  const latencyRequests = latencyPoints.reduce((sum, p) => sum + p.requests, 0)
  const avgLat = latencyRequests
    ? latencyPoints.reduce((sum, p) => sum + p.avgLatencyMs * p.requests, 0) / latencyRequests
    : 0
  const last = points[points.length - 1]

  return (
    <div ref={panel} className="overview-trends">
    <Panel title="流量与错误趋势" tools={
      <Refresh click={() => opened ? query.reload() : setOpened(true)} loading={opened && query.loading} />
    }>
      <div className="trend-toolbar">
        <div className="actions">
          <select aria-label="趋势维度" value={group} onChange={(e) => {
            const next = e.target.value as Group
            setGroup(next)
            setId('')
            if (next === 'service' && viewMode === 'resource') setViewMode('traffic')
          }}>
            <option value="cluster">全集群汇总</option>
            <option value="node">按机器</option>
            <option value="service">按服务</option>
          </select>
          {group !== 'cluster' && (
            <select aria-label="趋势对象" value={chosen} onChange={(e) => setId(e.target.value)}>
              {!choices.length && <option value="">暂无对象</option>}
              {choices.map(([k, name]) => <option key={k} value={k}>{name}</option>)}
            </select>
          )}
        </div>
        <Segments<TrendView>
          value={viewMode}
          onChange={setViewMode}
          items={[
            ['traffic', '请求与 5xx'],
            ['errors', '错误明细'],
            ['latency', '延时与流量'],
            ...(group !== 'service' ? [['resource', '系统资源'] as const] : []),
          ]}
        />
      </div>
      <ErrorBox error={query.error} />
      {!opened ? null : !points.length ? (
        <section className="traffic-empty">
          <p>{query.error ? '暂时无法读取趋势' : query.loading ? '正在读取访问采样…' :
            '所选时间范围暂无访问采样。有流量经过受管机器后会自动绘制请求、错误、延时和带宽趋势。'}</p>
          {!query.error && range !== '24h' && <button className="link-button" type="button" onClick={() => onRange('24h')}>查看近 24 小时</button>}
          {!query.error && range !== '7d' && <button className="link-button" type="button" onClick={() => onRange('7d')}>查看近 7 天</button>}
        </section>
      ) : <>
      <dl className="traffic-totals">
        <div><dt>请求</dt><dd>{points.length ? fmt(totalReqs) : '—'}</dd></div>
        <div><dt>5xx 错误</dt><dd className={total5xx > 0 ? 'danger-text' : ''}>{points.length ? fmt(total5xx) : '—'}</dd></div>
        <div><dt>峰值 QPS</dt><dd>{points.length ? fmt(peakQps, 2) : '—'}</dd></div>
        <div><dt>响应流量</dt><dd>{points.length ? bytes(totalBytes) : '—'}</dd></div>
      </dl>
      {viewMode === 'traffic' ? (
        <div className="trends-grid">
          <InteractiveChart title="请求趋势" summary={fmt(totalReqs) + ' 次'} points={points} height={230}
            lines={[{ label: '请求', color: 'var(--chart-requests)', get: (p) => p.requests, format: (v) => fmt(v) + ' 次' }]} />
          <InteractiveChart title="5xx 趋势" summary={fmt(total5xx) + ' 次'} points={points} height={230}
            lines={[{ label: '5xx 错误', color: 'var(--chart-errors)', get: (p) => p.errors5xx, format: (v) => fmt(v) + ' 次' }]} />
        </div>
      ) : viewMode === 'errors' ? (
        <InteractiveChart
          title="错误分布（4xx / 5xx）"
          summary={points.length ? fmt(total4xx) + ' / ' + fmt(total5xx) : '—'}
          points={points}
          height={230}
          lines={[
            { label: '5xx 服务端错误', color: 'var(--chart-errors)', get: (p) => p.errors5xx, format: (v) => fmt(v) + ' 次' },
            { label: '4xx 客户端错误', color: 'var(--chart-client-errors)', get: (p) => p.errors4xx, format: (v) => fmt(v) + ' 次' },
          ]}
        />
      ) : viewMode === 'latency' ? (
        <div className="trends-grid">
          <InteractiveChart
            title="平均响应延时"
            summary={avgLat > 0 ? `${fmt(avgLat, 1)} ms` : '—'}
            points={points}
            unit="ms"
            lines={[
              {
                label: '平均延时',
                color: 'var(--chart-latency)',
                get: (p) => p.avgLatencyMs,
                format: (v) => fmt(v, 1) + ' ms',
              },
            ]}
          />
          <InteractiveChart
            title="响应流量"
            summary={points.length ? bytes(totalBytes) : '—'}
            points={points}
            unit="bytes"
            lines={[
              {
                label: '响应字节',
                color: 'var(--chart-bytes)',
                get: (p) => p.bytes,
                format: (v) => bytes(v),
              },
            ]}
          />
        </div>
      ) : (
        <div className="trends-grid">
          <InteractiveChart
            title="CPU 与内存使用率"
            summary={last ? `${fmt(last.cpuPercent, 1)}% / ${fmt(last.memoryPercent, 1)}%` : '—'}
            points={points}
            unit="pct"
            lines={[
              {
                label: 'CPU',
                color: 'var(--chart-cpu)',
                get: (p) => p.cpuPercent,
                format: (v) => fmt(v, 1) + '%',
              },
              {
                label: '内存',
                color: 'var(--chart-memory)',
                get: (p) => p.memoryPercent,
                format: (v) => fmt(v, 1) + '%',
              },
            ]}
          />
          <InteractiveChart
            title="活跃连接数"
            summary={last ? fmt(last.connections) : '—'}
            points={points}
            lines={[
              {
                label: '活跃连接',
                color: 'var(--chart-connections)',
                get: (p) => p.connections,
                format: (v) => fmt(v) + ' 连接',
              },
            ]}
          />
        </div>
      )}
      </>}
    </Panel>
    </div>
  )
}
