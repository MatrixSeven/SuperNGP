import { fmt, request, useResource } from './api'
import { InteractiveChart, type SeriesPoint } from './Trends'
import type { ReportRange } from './report-windows'
import { ErrorBox, Panel } from './ui'

export function DetailTrends({ id, range, host, machine }: { id: string; range: ReportRange; host?: string; machine?: boolean }) {
  const group = host ? 'host' : machine ? 'node' : 'service'
  const query = useResource((signal) => request<SeriesPoint[]>('/metrics/series?' + new URLSearchParams({
    group, range, id, ...(host ? { host } : {}),
  }), 'GET', undefined, signal), [group, range, id, host])
  const points = query.data || []
  return <Panel title={machine ? '机器指标' : '访问趋势'}>
    <ErrorBox error={query.error} />
    {query.loading ? <p className="hint">正在读取采样…</p> : <div className="trends-grid">
      <InteractiveChart title={machine ? '请求 / 秒' : '请求'} summary="按采样区间计数" points={points} lines={[
        { label: machine ? 'QPS' : '请求', color: 'var(--primary, #176c63)', get: (p) => machine ? p.qps : p.requests, format: (v) => fmt(v, machine ? 2 : 0) },
      ]} />
      {machine ? <>
        <InteractiveChart title="活跃连接" summary="采样值" points={points} lines={[
          { label: '连接', color: 'var(--primary, #176c63)', get: (p) => p.connections, format: (v) => fmt(v) },
        ]} />
        <InteractiveChart title="CPU 与内存使用率" summary="采样值" unit="pct" points={points} lines={[
          { label: 'CPU', color: 'var(--primary, #176c63)', get: (p) => p.cpuPercent, format: (v) => fmt(v, 1) + '%' },
          { label: '内存', color: 'var(--blue, #3f78b5)', get: (p) => p.memoryPercent, format: (v) => fmt(v, 1) + '%' },
        ]} />
      </> : <InteractiveChart title="错误率" summary="4xx + 5xx" unit="pct" points={points} lines={[
        { label: '错误率', color: 'var(--danger, #c54637)', get: (p) => p.requests ? 100 * (p.errors4xx + p.errors5xx) / p.requests : 0, format: (v) => fmt(v, 2) + '%' },
      ]} />}
    </div>}
  </Panel>
}
