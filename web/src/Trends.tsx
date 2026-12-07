import { useState } from 'react'
import { fmt, ident, request, time, useResource } from './api'
import { bytes } from './models'
import type { NodeRow, Site } from './models'
import { ErrorBox, Panel, Segments } from './ui'

type Range = '1h' | '24h' | '7d' | '30d' | '90d'
type Group = 'cluster' | 'node' | 'machine' | 'service'

interface SeriesPoint {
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

function InteractiveChart({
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
  const w = 640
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

  const allVals = points.flatMap((p) => lines.map((l) => l.get(p)))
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
          className="chart"
          style={{ height }}
          viewBox={`0 0 ${w} ${h}`}
          role="img"
          aria-label={title}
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
                  stroke="#e6ecef"
                  strokeDasharray={i === 0 ? undefined : '3 4'}
                />
                <text x={padL - 7} y={y + 3} textAnchor="end" fontSize="10" fill="#778793">
                  {formatAxis((maxVal * i) / 3, unit)}
                </text>
              </g>
            )
          })}

          {lines.map((line, li) => {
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
              {lines.map((line) => (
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
            {lines.map((line) => (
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
      {lines.length > 1 && (
        <div className="chart-legend">
          {lines.map((l) => (
            <span key={l.label} className="chart-legend-item">
              <i className="chart-swatch" style={{ background: l.color }} />
              {l.label}
            </span>
          ))}
        </div>
      )}
    </div>
  )
}

const machine = (n: NodeRow) => n.hostname || n.address || n.id

export default function Trends({
  nodes,
  sites,
  range,
  epoch,
}: {
  nodes: NodeRow[]
  sites: Site[]
  range: Range
  epoch: number
}) {
  const [group, setGroup] = useState<Group>('cluster')
  const [id, setId] = useState('')
  const [viewMode, setViewMode] = useState<'golden' | 'resource'>('golden')

  const choices: [string, string][] =
    group === 'service'
      ? sites.map((s) => [s.id, s.name])
      : group === 'machine'
        ? [...new Set(nodes.map(machine))].map((m) => [m, m])
        : group === 'node'
          ? [...nodes]
              .sort((a, b) => Number(b.status === 'online') - Number(a.status === 'online'))
              .map((n) => [n.id, n.name])
          : []

  const chosen = group === 'cluster' ? '' : choices.find(([k]) => k === id)?.[0] || choices[0]?.[0] || ''

  const query = useResource(
    (signal) => {
      const params = new URLSearchParams({ range, group })
      if (chosen) params.set('id', chosen)
      return request<SeriesPoint[]>('/metrics/series?' + params.toString(), 'GET', undefined, signal)
    },
    [range, group, chosen, epoch],
    10000,
  )

  const points = query.data || []
  const totalReqs = points.reduce((s, p) => s + p.requests, 0)
  const total4xx = points.reduce((s, p) => s + p.errors4xx, 0)
  const total5xx = points.reduce((s, p) => s + p.errors5xx, 0)
  const totalBytes = points.reduce((s, p) => s + p.bytes, 0)
  const peakQps = points.length ? Math.max(...points.map((p) => p.qps)) : 0
  const avgLat = points.length
    ? points.reduce((s, p) => s + p.avgLatencyMs, 0) / Math.max(1, points.filter((p) => p.avgLatencyMs > 0).length)
    : 0
  const last = points[points.length - 1]

  return (
    <Panel
      title="黄金信号与负载趋势"
      tools={
        group !== 'service' ? (
          <Segments
            value={viewMode}
            onChange={setViewMode}
            items={[
              ['golden', '流量与错误'],
              ['resource', '系统资源'],
            ]}
          />
        ) : undefined
      }
    >
      <div className="toolbar">
        <select
          aria-label="趋势维度"
          value={group}
          onChange={(e) => {
            const next = e.target.value as Group
            setGroup(next)
            setId('')
            if (next === 'service') setViewMode('golden')
          }}
        >
          <option value="cluster">全集群汇总</option>
          <option value="node">按 Worker</option>
          <option value="machine">按机器</option>
          <option value="service">按服务</option>
        </select>
        {group !== 'cluster' && (
          <select aria-label="趋势对象" value={chosen} onChange={(e) => setId(e.target.value)}>
            {!choices.length && <option value="">暂无对象</option>}
            {choices.map(([k, name]) => (
              <option key={k} value={k}>
                {name}
              </option>
            ))}
          </select>
        )}
        <span className="hint push-right">
          {points.length ? `累计 ${fmt(totalReqs)} 请求 · 峰值 ${fmt(peakQps, 2)} req/s` : '悬停图表可查看精确数值'}
        </span>
      </div>
      <ErrorBox error={query.error} />

      {viewMode === 'golden' || group === 'service' ? (
        <div className="trends-grid">
          <InteractiveChart
            title="请求速率（QPS）"
            summary={points.length ? `峰值 ${fmt(peakQps, 2)} /s` : '—'}
            points={points}
            lines={[
              {
                label: 'QPS',
                color: '#1b7f72',
                get: (p) => p.qps,
                format: (v) => fmt(v, 2) + ' req/s',
              },
            ]}
          />
          <InteractiveChart
            title="错误分布（4xx / 5xx）"
            summary={points.length ? `${fmt(total4xx)} / ${fmt(total5xx)}` : '—'}
            points={points}
            lines={[
              {
                label: '5xx 服务端错误',
                color: '#d64e3d',
                get: (p) => p.errors5xx,
                format: (v) => fmt(v) + ' 次',
              },
              {
                label: '4xx 客户端错误',
                color: '#e09a2b',
                get: (p) => p.errors4xx,
                format: (v) => fmt(v) + ' 次',
              },
            ]}
          />
          <InteractiveChart
            title="平均响应延时"
            summary={avgLat > 0 ? `${fmt(avgLat, 1)} ms` : '—'}
            points={points}
            unit="ms"
            lines={[
              {
                label: '平均延时',
                color: '#3f78b5',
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
                color: '#5a6bc2',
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
                color: '#1b7f72',
                get: (p) => p.cpuPercent,
                format: (v) => fmt(v, 1) + '%',
              },
              {
                label: '内存',
                color: '#4a89c7',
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
                color: '#d17b2c',
                get: (p) => p.connections,
                format: (v) => fmt(v) + ' 连接',
              },
            ]}
          />
        </div>
      )}
    </Panel>
  )
}
