import { fmt, ident, request, time, useResource } from './api'
import { bytes } from './models'
import type { LogRow, NodeRow } from './models'
import { routeURL } from './router'
import { Chip, ErrorBox, Grid, Panel, Refresh } from './ui'

interface TrafficPath {
  host: string
  method: string
  path: string
  requests: number
  bytes: number
}

interface Detail {
  requests: number
  bytes: number
  first?: string
  limited?: boolean
  paths: TrafficPath[]
}

interface LogScope {
  node?: NodeRow
  service?: string
  minutes: number
}

function logPath(node: string, params: URLSearchParams) {
  return '/nodes/' + ident(node) + '/logs?' + params
}

function hostKeyword(host?: string) {
  if (!host || host.startsWith('*.')) return host
  return '"host":' + JSON.stringify(host)
}

export function reportLogsURL({ node, service, minutes, host }: LogScope & { host?: string }) {
  return routeURL('logs', { node: node?.id, service, minutes, q: hostKeyword(host) })
}

export default function TrafficDetail({ node, service, minutes }: LogScope) {
  const online = node?.status === 'online'
  const supported = node?.capabilities?.includes('traffic-detail')
  const detail = useResource(async (signal) => {
    if (!node || !online || !supported) return
    const until = Date.now()
    const since = until - minutes * 60000
    const params = new URLSearchParams({
      kind: 'access', detail: 'traffic', since: new Date(since).toISOString(),
      until: new Date(until).toISOString(), limit: '20',
    })
    if (service) params.set('service', service)
    const result = await request<Detail>(logPath(node.id, params), 'GET', undefined, signal)
    return { result, since, until }
  }, [node?.id, online, supported, service, minutes])
  const result = detail.data?.result
  const partial = detail.data && (!result?.first || Date.parse(result.first) > detail.data.since || result.limited)

  return <Panel title="响应流量最多的请求路径" tools={online && supported && <Refresh click={detail.reload} loading={detail.loading} />} flush>
    <div className="panel-toolbar">
      {!node ? <span>暂无可查询的机器</span> : !online ? <span>机器恢复在线后可查询本地日志</span>
        : !supported ? <span>升级机器后可查询响应流量明细</span> : <span>按所选机器的保留日志统计，最多显示 20 条路径</span>}
      {result && <span title={fmt(result.bytes) + ' 字节'}>日志合计 {bytes(result.bytes)} / {fmt(result.requests)} 请求</span>}
      {detail.data && <span className="hint">{time(detail.data.since)} 至 {time(detail.data.until)}</span>}
      <a className="link-button push-right" href={reportLogsURL({ node, service, minutes })}>打开日志中心</a>
    </div>
    {detail.error && <div className="panel-toolbar"><ErrorBox error={detail.error} /></div>}
    {partial && result && <p className="panel-toolbar hint">
      {result.first ? '本次读取的日志最早记录于 ' + time(result.first) + '。' : '本次未读到已保留的访问日志。'}
      历史滚动和单次读取上限可能使明细只覆盖部分报表时段。
    </p>}
    {online && supported && !detail.error && <Grid loading={detail.loading} className="traffic-path-table" paginate={false}
      rows={result?.paths} rowKey={(path) => JSON.stringify([path.host, path.method, path.path])} empty="已读取的日志中没有匹配请求"
      columns={[
        { title: '请求地址', cell: (path) => <div className="entry-cell">
          <small className="entry-secondary entry-clip" title={path.host}>{path.host}</small>
          <code className="entry-clip" title={path.method + ' ' + path.path}>{path.method} {path.path}</code>
        </div> },
        { title: '请求数', width: 96, cell: (path) => <span className="num-cell">{fmt(path.requests)}</span> },
        { title: '响应流量', width: 120, cell: (path) => <span className="num-cell" title={fmt(path.bytes) + ' 字节'}>{bytes(path.bytes)}</span> },
      ]} />}
  </Panel>
}

export function RecentAccessLogs({ node, service, minutes, host, domains }: LogScope & { host?: string; domains?: string[] }) {
  const online = node?.status === 'online'
  const logs = useResource(async (signal) => {
    if (!node || !online) return
    const query = new URLSearchParams({ kind: 'access', limit: '25', since: new Date(Date.now() - minutes * 60000).toISOString() })
    if (service) query.set('service', service)
    const keyword = hostKeyword(host)
    if (keyword) query.set('search', keyword)
    const entries = await request<LogRow[]>(logPath(node.id, query), 'GET', undefined, signal)
    return entries.slice().reverse().map((entry, index) => ({ ...entry, index }))
  }, [node?.id, online, service, host, minutes])
  // Exact host names and longer wildcards have precedence over a matching wildcard in the domain report.
  const rows = logs.data?.filter((row) => {
    if (!host?.startsWith('*.')) return true
    const observed = row.host?.toLowerCase()
    return observed?.endsWith(host.slice(1)) && !domains?.some((domain) => domain !== host && (domain === observed ||
      domain.startsWith('*.') && domain.length > host.length && observed.endsWith(domain.slice(1))))
  })

  return <Panel title="最近访问日志" tools={online && <Refresh click={logs.reload} loading={logs.loading} />} flush>
    <div className="panel-toolbar">
      {!node ? <span>暂无可查询的机器</span> : !online ? <span>机器恢复在线后可查询本地日志</span>
        : <span>读取所选机器近期保留的日志，最多显示 25 条</span>}
      <a className="link-button push-right" href={reportLogsURL({ node, service, minutes, host })}>打开日志中心</a>
    </div>
    {logs.error && <div className="panel-toolbar"><ErrorBox error={logs.error} /></div>}
    {online && !logs.error && <Grid loading={logs.loading} className="traffic-path-table" paginate={false}
      rows={rows} rowKey={(row) => String(row.index)} empty="已读取的日志中没有匹配请求"
      columns={[
        { title: '时间', width: 156, cell: (row) => <span className="num-cell">{time(row.time)}</span> },
        { title: '请求地址', cell: (row) => <div className="entry-cell">
          {row.host && <small className="entry-secondary entry-clip" title={row.host}>{row.host}</small>}
          <code className="entry-clip" title={row.path}>{row.method} {row.path}</code>
        </div> },
        { title: '状态', width: 76, cell: (row) => row.status ? <Chip tone={row.status >= 500 ? 'bad' : row.status >= 400 ? 'warn' : 'neutral'}>{row.status}</Chip> : '—' },
        { title: '响应耗时', width: 98, cell: (row) => row.durationMs == null ? '—' : `${fmt(row.durationMs, 1)} ms` },
        { title: '响应流量', width: 106, cell: (row) => bytes(row.bytes) },
      ]} />}
  </Panel>
}
