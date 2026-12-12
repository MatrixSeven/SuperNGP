import { fmt, ident, request, time, useResource } from './api'
import { bytes } from './models'
import type { NodeRow } from './models'
import { routeURL } from './router'
import { ErrorBox, Grid, Panel, Refresh } from './ui'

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
    const result = await request<Detail>('/nodes/' + ident(node.id) + '/logs?' + params, 'GET', undefined, signal)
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
      <a className="link-button push-right" href={routeURL('logs', { node: node?.id, service, minutes })}>打开日志中心</a>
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
