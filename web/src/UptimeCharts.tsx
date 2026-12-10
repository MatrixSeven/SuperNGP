import { useId, useState } from 'react'

export interface Beat {
  ts: number
  status: 0 | 1 | 2
  latencyMs: number
  code: number
  msg?: string
}
export interface Bucket {
  ts: number
  avgLatency?: number
  maxLatency?: number
  downCount: number
  pendingCount: number
}
export interface Incident {
  id: string
  startedAt: number
  resolvedAt: number
  reason: string
}
export interface UptimeHistory {
  from: number
  to: number
  buckets: Bucket[]
  recent: Beat[]
  incidents: Incident[]
  avgLatency?: number
  maxLatency?: number
  p95?: number
  availability?: number
}
export const checkNames = { 0: '故障', 1: '正常', 2: '重试中' }
export const uptimeTime = (ts?: number) => ts ? new Date(ts * 1000).toLocaleString('zh-CN', { hour12: false }) : '—'
const hour = (ts: number, withSeconds = false) => new Date(ts * 1000).toLocaleTimeString('zh-CN', {
  hour: '2-digit', minute: '2-digit', ...(withSeconds ? { second: '2-digit' } : {}), hour12: false,
})
export const latency = (value?: number) => value == null ? '—' : Math.round(value) + ' ms'
export const rate = (value?: number) => value == null ? '—' : value.toFixed(2) + '%'

export function HeartbeatBar({ beats, large = false }: { beats: Beat[]; large?: boolean }) {
  const count = large ? 60 : 30
  const recent = beats.slice(-count)
  return <div className={'uptime-beats' + (large ? ' large' : '')} aria-label={'最近 ' + count + ' 次探测'}>
    {Array.from({ length: count }, (_, i) => {
      const beat = recent[i - count + recent.length]
      const details = beat && [hour(beat.ts, true), beat.code && 'HTTP ' + beat.code, beat.status === 1 ? latency(beat.latencyMs) : checkNames[beat.status]].filter(Boolean).join(' · ')
      return <span key={i} className={'uptime-beat beat-' + (beat?.status ?? 'empty')} tabIndex={beat && large ? 0 : undefined}
        aria-label={beat ? [details, beat.msg].filter(Boolean).join(' · ') : undefined} aria-hidden={!beat ? true : undefined}>
        {beat && <span className="uptime-beat-tip" role="tooltip">{details}{beat.msg && <span>{beat.msg}</span>}</span>}
      </span>
    })}
  </div>
}

export function LatencyChart({ history }: { history?: UptimeHistory }) {
  const grad = useId()
  const [selected, setSelected] = useState<number>()
  if (!history?.buckets.length || !history.recent.length) return <p className="uptime-chart-empty">暂无探测数据</p>
  const { buckets } = history
  const width = 720, height = 230, left = 40, right = 10, top = 12, bottom = 192
  const ceiling = Math.max(10, Math.ceil((history.maxLatency || 0) / 10) * 10)
  const step = (width - left - right) / buckets.length
  const x = (i: number) => left + (i + 0.5) * step
  const y = (value: number) => bottom - value / ceiling * (bottom - top)
  const segments: { x: number; y: number }[][] = []
  for (let i = 0; i < buckets.length; i++) {
    const avg = buckets[i].avgLatency
    if (avg == null) continue
    if (i === 0 || buckets[i - 1].avgLatency == null) segments.push([])
    segments.at(-1)!.push({ x: x(i), y: y(avg) })
  }
  const paths = segments.map((seg) => {
    const start = seg[0], end = seg[seg.length - 1]
    const line = seg.reduce((path, point, i) => {
      if (!i) return 'M ' + point.x + ' ' + point.y
      const before = seg[i - 1], mid = (before.x + point.x) / 2
      return path + ' C ' + mid + ' ' + before.y + ' ' + mid + ' ' + point.y + ' ' + point.x + ' ' + point.y
    }, '')
    return { start, end, line, fill: line + ' L ' + end.x + ' ' + bottom + ' L ' + start.x + ' ' + bottom + ' Z' }
  })
  const current = selected !== undefined ? buckets[selected] : undefined
  return <div className="uptime-chart">
    <svg viewBox={`0 0 ${width} ${height}`} role="img" aria-label="24 小时响应延迟趋势，按左右方向键查看时间桶"
      tabIndex={0} onBlur={() => setSelected(undefined)} onPointerLeave={() => setSelected(undefined)}
      onPointerMove={(e) => {
        const rect = e.currentTarget.getBoundingClientRect()
        const at = ((e.clientX - rect.left) * width / rect.width - left) / step
        setSelected(Math.max(0, Math.min(buckets.length - 1, Math.floor(at))))
      }}
      onKeyDown={(e) => {
        if (e.key !== 'ArrowLeft' && e.key !== 'ArrowRight') return
        e.preventDefault()
        setSelected((v) => Math.max(0, Math.min(buckets.length - 1, (v ?? buckets.length - 1) + (e.key === 'ArrowLeft' ? -1 : 1))))
      }}>
      <defs><linearGradient id={grad} x1="0" x2="0" y1="0" y2="1"><stop stopColor="#147c72" stopOpacity=".22" /><stop offset="1" stopColor="#147c72" stopOpacity=".025" /></linearGradient></defs>
      {[0, 1, 2, 3, 4].map((n) => {
        const value = ceiling * n / 4
        return <g key={n}><line x1={left} x2={width - right} y1={y(value)} y2={y(value)} className="uptime-chart-grid" />
          <text x={left - 8} y={y(value) + 4} textAnchor="end">{Math.round(value)}</text></g>
      })}
      {buckets.map((b, i) => b.downCount > 0 && <rect key={b.ts} x={left + i * step} y={top}
        width={step} height={bottom - top} fill="rgba(220,38,38,.12)" />)}
      {paths.map(({ start, end, line, fill }) => <g key={start.x}>
        <path d={fill} fill={'url(#' + grad + ')'} />
        {start === end ? <circle cx={start.x} cy={start.y} r={2.5} fill="#147c72" /> : <path d={line} stroke="#147c72" strokeWidth={2} fill="none" />}
      </g>)}
      {[0, 0.25, .5, .75, 1].map((part) => <text key={part} y={bottom + 20} x={left + (width - left - right) * part}
        textAnchor={part === 0 ? 'start' : part === 1 ? 'end' : 'middle'}>{hour(history.from + (history.to - history.from) * part)}</text>)}
      {current && selected !== undefined && <g>
        <line x1={x(selected)} x2={x(selected)} y1={top} y2={bottom} stroke="#6b7d91" strokeDasharray="4 3" />
        {current.avgLatency != null && <circle cx={x(selected)} cy={y(current.avgLatency)} r={4} stroke="white" fill="#147c72" />}
      </g>}
    </svg>
    {current && <div className="uptime-chart-tip" role="tooltip" style={{ left: Math.min(76, Math.max(2, (x(selected!) / width) * 100)) + '%' }}>
      <strong>{uptimeTime(current.ts)}</strong>
      <span>平均 {latency(current.avgLatency)} · 峰值 {latency(current.maxLatency)}</span>
      <span>故障 {current.downCount} 次 · 重试中 {current.pendingCount} 次</span>
    </div>}
  </div>
}
