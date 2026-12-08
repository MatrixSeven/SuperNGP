import { useState } from 'react'
import { fmt, ident, request, time, useResource } from './api'
import { bytes } from './models'
import type { NodeRow, Report } from './models'
import { ErrorBox, Grid, Panel, Refresh, Sheet } from './ui'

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

export default function TrafficDetail({ row, group, nodes, assigned, minutes, close }: {
  row: Report
  group: 'service' | 'node' | 'machine'
  nodes: NodeRow[]
  assigned?: string[]
  minutes: number
  close: () => void
}) {
  const candidates = nodes.filter((node) => group === 'service' ||
    (group === 'node' ? node.id === row.id : (node.hostname || node.address || node.id) === row.id))
  candidates.sort((a, b) => Number(!!assigned?.includes(b.id)) - Number(!!assigned?.includes(a.id)))
  const [id, setId] = useState(() => candidates.find((node) => node.status === 'online')?.id || candidates[0]?.id || '')
  const [until] = useState(() => Date.now())
  const since = until - minutes * 60000
  const node = candidates.find((node) => node.id === id)
  const params = new URLSearchParams({
    kind: 'access', detail: 'traffic', since: new Date(since).toISOString(),
    until: new Date(until).toISOString(), limit: '20',
  })
  if (group === 'service') params.set('service', row.id)
  const detail = useResource<Detail | undefined>(
    (signal) => node?.status === 'online'
      ? request<Detail>('/nodes/' + ident(node.id) + '/logs?' + params, 'GET', undefined, signal)
      : Promise.resolve(undefined),
    [id, node?.status],
  )
  const coverage = detail.data?.first
  const logParams = new URLSearchParams({ node: id, minutes: String(minutes) })
  if (group === 'service') logParams.set('service', row.id)
  return <Sheet title="响应流量明细" close={close}>
    <header className="traffic-detail-overview">
      <div><h2>{row.name || row.id}</h2><small className="hint">{time(since)} 至 {time(until)}</small></div>
      <div><strong title={fmt(row.bytes) + ' 字节'}>{bytes(row.bytes)}</strong><small className="hint">报表合计 · {fmt(row.requests)} 请求</small></div>
    </header>
    <p className="hint">响应流量来自 Nginx 访问日志的实际发送字节，包含响应头。报表按 Worker 上报的样本汇总，长连接结束后计入。</p>
    <Panel title="响应流量最多的请求路径" tools={<div className="actions">
      {candidates.length > 1 && <select className="compact-select" aria-label="流量明细 Worker" value={id} onChange={(e) => setId(e.target.value)}>
        {candidates.map((item) => <option key={item.id} value={item.id}>{item.name}{item.status === 'online' ? '' : '（离线）'}</option>)}
      </select>}
      <Refresh click={detail.reload} loading={detail.loading} />
    </div>} flush>
      <div className="panel-toolbar">
        <span>{node?.name || '无可查询的 Worker'}</span>
        {detail.data && <span title={fmt(detail.data.bytes) + ' 字节'}>日志合计 {bytes(detail.data.bytes)} / {fmt(detail.data.requests)} 请求</span>}
        {id && <a className="link-button push-right" href={'#logs?' + logParams}>查看访问日志</a>}
      </div>
      {node && node.status !== 'online' && <p className="panel-toolbar hint">Worker 离线，恢复连接后可查询本地日志。</p>}
      {detail.error && <div className="panel-toolbar"><ErrorBox error={detail.error} /></div>}
      {detail.data && (!coverage || Date.parse(coverage) > since || detail.data.limited) && <p className="panel-toolbar hint">
        {coverage ? '本次读取的日志最早记录于 ' + time(coverage) + '。' : '本次未读到已保留的访问日志。'}
        历史滚动和单次读取上限可能使明细只覆盖部分报表时段。
      </p>}
      {node?.status === 'online' && !detail.error && <Grid loading={detail.loading} className="traffic-path-table" paginate={false}
        rows={detail.data?.paths} rowKey={(path) => JSON.stringify([path.host, path.method, path.path])} empty="已读取的日志中没有匹配请求"
        columns={[
          { title: '请求地址', cell: (path) => <div className="entry-cell">
            <small className="entry-secondary entry-clip" title={path.host}>{path.host}</small>
            <code className="entry-clip" title={path.method + ' ' + path.path}>{path.method} {path.path}</code>
          </div> },
          { title: '请求数', width: 88, cell: (path) => <span className="num-cell">{fmt(path.requests)}</span> },
          { title: '响应流量', width: 115, cell: (path) => <span className="num-cell" title={fmt(path.bytes) + ' 字节'}>{bytes(path.bytes)}</span> },
        ]} />}
    </Panel>
  </Sheet>
}
