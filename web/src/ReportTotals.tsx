import { fmt } from './api'
import { bytes, type HostReport, type Report, type ReportCoverage } from './models'

export function coverageLabel(row?: ReportCoverage) {
  if (!row?.requestedSeconds) return ''
  const details = []
  if (row.windowSeconds && row.windowSeconds < row.requestedSeconds) details.push('仅覆盖最近 ' + row.windowSeconds / 86400 + ' 天')
  if (row.incomplete) details.push(row.firstSample ? '机器采样不完整，均 QPS 已隐藏' : '未采集')
  if (row.pendingBytes) details.push('积压 ' + bytes(row.pendingBytes))
  if (row.skippedBytes) details.push('统计跳过 ' + bytes(row.skippedBytes))
  return details.join(' · ')
}

export default function ReportTotals({ report, host, hostStats, minutes }: {
  report?: Report
  host?: string
  hostStats?: HostReport
  minutes: number
}) {
  const row = host ? hostStats : report
  const stats = row?.firstSample || report?.sampleCount || (hostStats && !hostStats.requestedSeconds) ? row : undefined
  const errors = stats ? stats.errors4xx + stats.errors5xx : 0
  const rate = stats?.requests ? fmt(errors * 100 / stats.requests, 2) + '%' : '—'
  return <section className="cluster-rollup" aria-label="时段访问统计">
    <div><span className="cluster-stat-label">请求总数</span><strong>{fmt(stats?.requests)}</strong>
      {stats && !stats.incomplete && <small>平均 QPS {fmt(stats.requests / (stats.windowSeconds || minutes * 60), 2)}</small>}
      {coverageLabel(row) && <small>{coverageLabel(row)}</small>}</div>
    <div><span className="cluster-stat-label">4xx / 5xx</span><strong>{stats ? `${fmt(stats.errors4xx)} / ${fmt(stats.errors5xx)}` : '—'}</strong>
      <small>错误率 {rate}</small></div>
    {!host && <>
      <div><span className="cluster-stat-label">响应流量</span><strong title={stats && report ? fmt(report.bytes) + ' 字节' : undefined}>{bytes(stats ? report?.bytes : undefined)}</strong></div>
      <div><span className="cluster-stat-label">平均响应延时</span><strong>{stats?.requests ? fmt(report?.avgLatencyMs, 1) + ' ms' : '—'}</strong></div>
    </>}
  </section>
}
