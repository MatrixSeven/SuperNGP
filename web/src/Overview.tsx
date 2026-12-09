import { useMemo, useState } from 'react'
import { IconBranch, IconDashboard, IconDesktop, IconThunderbolt } from '@arco-design/web-react/icon'
import { fmt, request, useResource } from './api'
import { bytes } from './models'
import type { Cert, NodeRow, Report, Site } from './models'
import { Chip, ErrorBox, Grid, Heading, Panel, Refresh, Segments } from './ui'
import Trends from './Trends'
import OverviewAttention from './OverviewAttention'
import { routeURL, useHashRoute } from './router'
import { readReportRange, reportMinutes, reportWindows } from './report-windows'
import type { ReportRange } from './report-windows'
import { certificateHealth, freshMetrics } from './service-health'

type SortKey = 'requests' | 'qps' | 'errorRate' | 'bytes' | 'latency'

function errorRate(r: Report) {
  return r.requests > 0 ? ((r.errors4xx + r.errors5xx) / r.requests) * 100 : 0
}

export default function Overview() {
  const { params, setParams, navigate } = useHashRoute()
  const range = readReportRange(params.get('range'))
  const group = params.get('group') === 'node' ? 'node' : 'service'
  const setRange = (range: ReportRange) => setParams({ range })
  const [sortKey, setSortKey] = useState<SortKey>('requests'),
    [sortAsc, setSortAsc] = useState(false),
    [epoch, setEpoch] = useState(0)
  const reportLink = (row: Report, view?: 'traffic') => group === 'service'
    ? routeURL('services/detail', { id: row.id, range, view, from: location.hash })
    : routeURL('nodes/detail', { id: row.id, range, view, from: location.hash })

  const inventory = useResource(
    async (s) => {
      const [sites, certs] = await Promise.all([
        request<Site[]>('/services?view=summary', 'GET', undefined, s),
        request<Cert[]>('/certificates', 'GET', undefined, s),
      ])
      return { sites, certs }
    },
    [],
  )
  const workerState = useResource(
    (signal) => request<NodeRow[]>('/nodes?view=summary', 'GET', undefined, signal),
    [],
    20000,
  )
  const serviceReports = useResource(
    (signal) => request<Report[]>('/reports?range=' + range + '&group=service', 'GET', undefined, signal),
    [range], 60000,
  )
  const machineReports = useResource(
    (signal) => group === 'node' ? request<Report[]>('/reports?range=' + range + '&group=node', 'GET', undefined, signal) : Promise.resolve(undefined),
    [range, group], group === 'node' ? 60000 : 0,
  )
  const reports = group === 'service' ? serviceReports : machineReports

  const nodes = workerState.data?.filter((n) => n.status !== 'retired') || [],
    online = nodes.filter((n) => n.status === 'online'),
    offline = nodes.filter((n) => n.status === 'offline'),
    pending = nodes.length - online.length - offline.length,
    sampled = online.filter((n) => freshMetrics(n))
  const rates = sampled.map((n) => n.requestsPerSecond).filter((v): v is number => v != null)
  const certById = new Map((inventory.data?.certs || []).map((cert) => [cert.id, cert]))
  const failedMachines = nodes.filter((node) => node.applyError).length
  const missingPlacement = inventory.data?.sites.filter((site) => site.enabled && !site.nodeIds?.length).length || 0
  const hasFailed = nodes.some((node) => node.applyError || (node.status === 'offline' &&
    inventory.data?.sites.some((site) => site.enabled && site.nodeIds?.includes(node.id)))) ||
    inventory.data?.sites.some((site) => site.enabled && certificateHealth(site, certById.get(site.certificateId || '')).tone === 'bad')
  const hasWarnings = !!(offline.length || pending || nodes.some((node) => node.desiredRevision !== node.appliedRevision) ||
    inventory.data?.sites.some((site) => site.enabled &&
      certificateHealth(site, certById.get(site.certificateId || '')).tone === 'warn'))

  const refresh = () => {
    inventory.reload()
    workerState.reload()
    serviceReports.reload()
    if (group === 'node') machineReports.reload()
    setEpoch((v) => v + 1)
  }

  const sortedReports = useMemo(() => {
    const list = [...(reports.data || [])]
    const dir = sortAsc ? 1 : -1
    list.sort((a, b) => {
      const val = (r: Report) =>
        sortKey === 'requests'
          ? r.requests
          : sortKey === 'qps'
            ? r.requestsPerSecond
            : sortKey === 'errorRate'
              ? errorRate(r)
              : sortKey === 'bytes'
                ? r.bytes
                : r.avgLatencyMs
      return (val(a) - val(b)) * dir
    })
    return list
  }, [reports.data, sortKey, sortAsc])

  function toggleSort(key: SortKey) {
    if (sortKey === key) setSortAsc((v) => !v)
    else {
      setSortKey(key)
      setSortAsc(false)
    }
  }
  const sortMark = (key: SortKey) => (sortKey === key ? (sortAsc ? ' ↑' : ' ↓') : '')

  const stats = [
    {
      title: '在线机器',
      value: workerState.data ? `${online.length} / ${nodes.length}` : '—',
      sub: !workerState.data ? '正在读取' : offline.length || pending ? [offline.length ? offline.length + ' 台离线' : '', pending ? pending + ' 台待接入' : ''].filter(Boolean).join(' · ') : nodes.length ? '全部在用节点在线' : '尚未接入节点',
      icon: IconDesktop,
      href: '#nodes?status=online',
    },
    {
      title: '启用服务',
      value: inventory.data ? inventory.data.sites.filter((s) => s.enabled).length : '—',
      sub: inventory.data ? (inventory.data.sites.filter((s) => !s.enabled).length + ' 个已停用') : '正在读取',
      icon: IconBranch,
      href: '#services',
    },
    {
      title: '实时请求速率',
      value: rates.length
        ? fmt(
            rates.reduce((sum, v) => sum + v, 0),
            2,
          )
        : '—',
      sub: '全集群在线节点 · req/s',
      icon: IconThunderbolt,
    },
    {
      title: '当前活跃连接',
      value: sampled.length ? fmt(sampled.reduce((v, n) => v + n.metrics!.connections, 0)) : '—',
      sub: '最近一次 Nginx 采样',
      icon: IconDashboard,
    },
  ]

  return (
    <>
      <Heading title="运行总览">
        <Segments value={range} onChange={setRange} items={reportWindows} />
        <a className="link-button" href="#topology">流量拓扑 ↗</a>
        <Refresh click={refresh} loading={inventory.loading || workerState.loading} />
      </Heading>
      <ErrorBox error={inventory.error || workerState.error || serviceReports.error || reports.error} />
      <div className={'health-banner overview-health' + (hasFailed ? ' bad' : hasWarnings ? ' warn' : '')}>
        <span className="health-banner-title"><i className="pulse-dot" />
          {!inventory.data || !workerState.data ? (inventory.error || workerState.error) ? '无法读取集群状态' : '正在读取集群状态' : hasFailed ? '运行有失败' : hasWarnings ? '运行需要关注' : '集群运行正常'}
        </span>
        {!!failedMachines && <a href="#nodes?status=failed">{failedMachines} 台发布失败</a>}
        {!!offline.length && <a href="#nodes?status=offline">{offline.length} 台机器离线</a>}
        {!!pending && <a href="#nodes?status=pending">{pending} 台机器待接入</a>}
      </div>

      {missingPlacement > 0 && <p className="hint"><a href="#services">{missingPlacement} 个服务待分配机器</a></p>}

      <section className="cluster-rollup" aria-label="当前集群状态">
        {stats.map(({ title, sub, value, icon: Icon, href }) => {
          const content = <>
            <span className="cluster-stat-label"><Icon /> {title}</span>
            <strong>{value}</strong>
            <small>{sub}</small>
          </>
          return href ? <a key={title} href={href}>{content}</a> : <div key={title}>{content}</div>
        })}
      </section>

      <div className="operations-overview">
        <OverviewAttention
          nodes={nodes}
          sites={inventory.data?.sites || []}
          certificates={inventory.data?.certs || []}
          reports={serviceReports.data || []}
          minutes={reportMinutes[range]}
          ready={!!inventory.data && !!workerState.data && !!serviceReports.data && !inventory.error && !workerState.error && !serviceReports.error}
          inspectNode={(id) => navigate('nodes/detail', { id, from: location.hash })}
        />
        <Trends nodes={nodes} sites={inventory.data?.sites || []} range={range} epoch={epoch} onRange={setRange} />
      </div>

      <Panel
        title="访问统计报表"
        tools={
          <Segments
            value={group}
            onChange={(value) => setParams({ group: value })}
            items={[
              ['service', '按服务'],
              ['node', '按机器'],
            ]}
          />
        }
        flush
      >
        <div className="report-period">
          <Chip tone="blue">{reportWindows.find(([id]) => id === range)?.[1]}</Chip>
        </div>
        <Grid
          rows={sortedReports}
          loading={reports.loading}
          rowKey={(r) => r.id}
          empty="此维度尚无访问统计"
          columns={[
            {
              title: group === 'node' ? '机器' : '服务',
              cell: (r) => <a className="link-button" href={reportLink(r)}>{r.name || r.id}</a>,
            },
            {
              title: (
                <button type="button" className="sort-th" onClick={() => toggleSort('requests')}>
                  请求总数{sortMark('requests')}
                </button>
              ),
              cell: (r) => <span className="num-cell">{r.sampleCount ? fmt(r.requests) : '—'}</span>,
            },
            {
              title: (
                <button type="button" className="sort-th" onClick={() => toggleSort('qps')}>
                  均 QPS{sortMark('qps')}
                </button>
              ),
              cell: (r) => (
                <span className="num-cell">{r.sampleCount ? fmt(r.requestsPerSecond, 2) : '—'}</span>
              ),
            },
            {
              title: '4xx / 5xx',
              cell: (r) =>
                r.sampleCount ? (
                  <span className="num-cell">
                    {fmt(r.errors4xx)} /{' '}
                    {r.errors5xx > 0 ? <a className="link-button danger-text"
                      href={routeURL('logs', { [group === 'service' ? 'service' : 'node']: r.id, preset: '5xx', minutes: reportMinutes[range] })}>
                      {fmt(r.errors5xx)}
                    </a> : fmt(r.errors5xx)}
                  </span>
                ) : (
                  '—'
                ),
            },
            {
              title: (
                <button type="button" className="sort-th" onClick={() => toggleSort('errorRate')}>
                  错误率{sortMark('errorRate')}
                </button>
              ),
              cell: (r) => {
                if (!r.sampleCount || !r.requests) return '—'
                const rate = errorRate(r)
                return (
                  <Chip tone={r.errors5xx > 0 || rate >= 5 ? 'bad' : rate >= 1 ? 'warn' : 'good'}>
                    {fmt(rate, 2)}%
                  </Chip>
                )
              },
            },
            {
              title: (
                <button type="button" className="sort-th" onClick={() => toggleSort('bytes')}>
                  响应流量{sortMark('bytes')}
                </button>
              ),
              cell: (r) => r.sampleCount ? <a className="link-button num-cell" href={reportLink(r, 'traffic')}
                title={fmt(r.bytes) + ' 字节 · 查看响应流量明细'}>{bytes(r.bytes)}</a> : '—',
            },
            {
              title: (
                <button type="button" className="sort-th" onClick={() => toggleSort('latency')}>
                  平均延时{sortMark('latency')}
                </button>
              ),
              cell: (r) => (
                <span className="num-cell">
                  {r.sampleCount && r.requests ? fmt(r.avgLatencyMs, 1) + ' ms' : '—'}
                </span>
              ),
            },
          ]}
        />
      </Panel>
    </>
  )
}
