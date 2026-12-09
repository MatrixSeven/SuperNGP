import { fmt } from './api'
import { bytes, type HostReport, type Report } from './models'

export default function ReportTotals({ report, host, hostStats, minutes }: {
  report?: Report
  host?: string
  hostStats?: HostReport
  minutes: number
}) {
  const stats = host ? hostStats : report?.sampleCount ? report : undefined
  const errors = stats ? stats.errors4xx + stats.errors5xx : 0
  const rate = stats?.requests ? fmt(errors * 100 / stats.requests, 2) + '%' : '—'
  return <section className="cluster-rollup" aria-label="时段访问统计">
    <div><span className="cluster-stat-label">请求总数</span><strong>{fmt(stats?.requests)}</strong>
      {stats && <small>平均 QPS {fmt(stats.requests / (minutes * 60), 2)}</small>}</div>
    <div><span className="cluster-stat-label">4xx / 5xx</span><strong>{stats ? `${fmt(stats.errors4xx)} / ${fmt(stats.errors5xx)}` : '—'}</strong>
      <small>错误率 {rate}</small></div>
    {!host && <>
      <div><span className="cluster-stat-label">响应流量</span><strong title={stats && report ? fmt(report.bytes) + ' 字节' : undefined}>{bytes(stats ? report?.bytes : undefined)}</strong></div>
      <div><span className="cluster-stat-label">平均响应延时</span><strong>{stats?.requests ? fmt(report?.avgLatencyMs, 1) + ' ms' : '—'}</strong></div>
    </>}
  </section>
}
