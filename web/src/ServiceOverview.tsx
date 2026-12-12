import { fmt, request, time, useResource } from './api'
import { DetailTrends } from './DetailTrends'
import { domainEnabled } from './domains'
import type { HostReport, LogRow, NodeRow, Report, Site } from './models'
import { readReportRange, recentServerErrors, reportMinutes, reportWindows } from './report-windows'
import { routeURL, useHashRoute } from './router'
import ReportTotals from './ReportTotals'
import TrafficDetail from './TrafficDetail'
import { Chip, ErrorBox, Grid, Panel, Segments } from './ui'

export function ServiceOverview({ site, nodes }: { site: Site; nodes: NodeRow[] }) {
  const { params, setParams } = useHashRoute()
  const range = readReportRange(params.get('range'))
  const reports = useResource(async (signal) => {
    const [services, hosts] = await Promise.all([
      request<Report[]>('/reports?group=service&range=' + range, 'GET', undefined, signal),
      request<HostReport[]>('/reports?group=host&range=' + range, 'GET', undefined, signal),
    ])
    return {
      report: services.find((row) => row.id === site.id),
      hosts: new Map(hosts.filter((row) => row.siteId === site.id).map((row) => [row.host, row])),
    }
  }, [site.id, range])
  const rows = [...site.domains].sort((a, b) =>
    (reports.data?.hosts.get(b.toLowerCase())?.requests || 0) - (reports.data?.hosts.get(a.toLowerCase())?.requests || 0))
  const traffic = params.get('view') === 'traffic'
  const machines = nodes.filter((node) => site.nodeIds?.includes(node.id))
  const selected = machines.find((node) => node.id === params.get('trafficNode')) ||
    machines.find((node) => node.status === 'online') || machines[0]
  if (traffic) return <>
    <Panel title="响应流量明细" tools={<button type="button" className="link-button" onClick={() => setParams({ view: undefined, trafficNode: undefined })}>返回流量概览</button>}>
      <div className="actions">
        <select className="compact-select" aria-label="统计机器" value={selected?.id || ''} onChange={(event) => setParams({ trafficNode: event.target.value })}>
          {machines.map((node) => <option key={node.id} value={node.id}>{node.name}</option>)}
        </select>
        <Segments items={reportWindows} value={range} onChange={(range) => setParams({ range })} />
      </div>
    </Panel>
    <TrafficDetail node={selected} service={site.id} minutes={reportMinutes[range]} />
  </>
  return <>
    <Panel title="访问统计" tools={<Segments items={reportWindows} value={range} onChange={(range) => setParams({ range })} />}>
      <ErrorBox error={reports.error} />
      {reports.loading ? <p className="hint">正在读取访问采样…</p> : <><ReportTotals report={reports.data?.report} minutes={reportMinutes[range]} />
        <button type="button" className="link-button gap-top" onClick={() => setParams({ view: 'traffic' })}>查看响应流量明细</button></>}
    </Panel>
    <DetailTrends id={site.id} range={range} />
    <Panel title="域名访问排行" flush>
      <Grid rows={rows.map((host) => ({ host }))} rowKey={(row) => row.host} loading={reports.loading} empty="还没有绑定域名" columns={[
        { title: '域名', cell: ({ host }) => <a className="link-button mono" href={routeURL('domains/detail', { site: site.id, host, range, from: location.hash })}>{host}</a> },
        { title: '入口状态', cell: ({ host }) => domainEnabled(site, host) ? <Chip tone="good">已启用</Chip> : <Chip>已停用</Chip> },
        { title: '请求', cell: ({ host }) => {
          const row = reports.data?.hosts.get(host.toLowerCase())
          return row?.requestedSeconds && !row.firstSample ? '未采集' : fmt(row?.requests)
        } },
        { title: '4xx / 5xx', cell: ({ host }) => {
          const row = reports.data?.hosts.get(host.toLowerCase())
          return row && (!row.requestedSeconds || row.firstSample) ? fmt(row.errors4xx) + ' / ' + fmt(row.errors5xx) : '—'
        } },
      ]} />
    </Panel>
    {!!reports.data?.report?.errors5xx && <RecentFailures site={site.id} minutes={reportMinutes[range]} />}
  </>
}

function RecentFailures({ site, minutes }: { site: string; minutes: number }) {
  const { setParams } = useHashRoute()
  const result = useResource((signal) => request<{ entries: LogRow[]; partial?: boolean }>('/logs/query', 'POST', {
    siteId: site, kind: 'access', preset: '5xx', limit: 8, since: new Date(Date.now() - minutes * 60000).toISOString(),
  }, signal), [site, minutes])
  return <Panel title="最近 5xx" tools={<button type="button" className="link-button" onClick={() => setParams(recentServerErrors(minutes))}>查看日志</button>} flush>
    <ErrorBox error={result.error} />
    {result.data?.partial && <p className="panel-toolbar hint">部分机器日志未返回。</p>}
    <Grid rows={result.data?.entries.map((row, index) => ({ ...row, index }))} rowKey={(row) => String(row.index)}
      loading={result.loading} empty="已扫描日志中暂无匹配" columns={[
        { title: '时间', cell: (row) => time(row.time) },
        { title: '域名与请求', cell: (row) => <span>{row.host} {row.method} {row.path}</span> },
        { title: '状态', cell: (row) => <Chip tone="bad">{row.status}</Chip> },
      ]} />
  </Panel>
}
