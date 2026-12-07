import { useMemo, useState } from 'react'
import { IconBranch, IconDashboard, IconDesktop, IconThunderbolt } from '@arco-design/web-react/icon'
import { fmt, request, useResource } from './api'
import { bytes } from './models'
import type { Cert, NodeRow, Report, Site } from './models'
import { Chip, ErrorBox, Grid, Heading, LinkButton, Panel, Refresh, Segments } from './ui'
import { NodeSheet, NodeStatus, Revisions } from './node-ui'
import Trends from './Trends'

const windows = [
  ['1h', '近 1 小时'],
  ['24h', '近 24 小时'],
  ['7d', '近 7 天'],
  ['30d', '近 30 天'],
  ['90d', '近 90 天'],
] as const
type Range = (typeof windows)[number][0]
type SortKey = 'requests' | 'qps' | 'errorRate' | 'bytes' | 'latency'

function errorRate(r: Report) {
  return r.requests > 0 ? ((r.errors4xx + r.errors5xx) / r.requests) * 100 : 0
}

export default function Overview() {
  const [range, setRange] = useState<Range>('1h'),
    [group, setGroup] = useState<'node' | 'machine' | 'service'>('service'),
    [sortKey, setSortKey] = useState<SortKey>('requests'),
    [sortAsc, setSortAsc] = useState(false),
    [epoch, setEpoch] = useState(0),
    [focus, setFocus] = useState('')

  const inventory = useResource(
    async (s) => {
      const [nodes, sites, certs] = await Promise.all([
        request<NodeRow[]>('/nodes', 'GET', undefined, s),
        request<Site[]>('/services', 'GET', undefined, s),
        request<Cert[]>('/certificates', 'GET', undefined, s),
      ])
      return { nodes, sites, certs }
    },
    [],
    8000,
  )
  const reports = useResource(
    (s) => request<Report[]>('/reports?range=' + range + '&group=' + group, 'GET', undefined, s),
    [range, group],
    10000,
  )

  const nodes = inventory.data?.nodes.filter((n) => n.status !== 'retired') || [],
    online = nodes.filter((n) => n.status === 'online'),
    offline = nodes.filter((n) => n.status === 'offline'),
    sampled = online.filter((n) => n.metrics && Date.now() - Date.parse(n.metrics.time) < 120000),
    focused = nodes.find((n) => n.id === focus)
  const rates = sampled.map((n) => n.requestsPerSecond).filter((v): v is number => v != null)

  const refresh = () => {
    inventory.reload()
    reports.reload()
    setEpoch((v) => v + 1)
  }

  const certIssues =
    inventory.data?.certs.filter(
      (c) =>
        c.status === 'failed' ||
        (c.expiresAt &&
          !c.expiresAt.startsWith('0001-') &&
          Date.parse(c.expiresAt) < Date.now() + 30 * 86400000),
    ).length || 0
  const failed = nodes.filter((n) => n.applyError).length
  const syncing = nodes.filter((n) => !n.applyError && n.desiredRevision !== n.appliedRevision).length
  const totalIssues = certIssues + failed + offline.length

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
      title: '在线 Worker',
      value: inventory.data ? `${online.length} / ${nodes.length}` : '—',
      sub: offline.length ? `${offline.length} 台离线` : '全部在用节点在线',
      icon: IconDesktop,
    },
    {
      title: '启用服务',
      value: inventory.data ? inventory.data.sites.filter((s) => s.enabled).length : '—',
      sub: '共 ' + (inventory.data?.sites.length ?? '—') + ' 个受管服务',
      icon: IconBranch,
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
      <Heading
        title="运行总览"
        description="统一时间窗口下查看集群健康态势、黄金信号趋势与各维度访问统计。"
      >
        <Segments value={range} onChange={setRange} items={windows} />
        <Refresh click={refresh} loading={inventory.loading} />
      </Heading>
      <ErrorBox error={inventory.error || reports.error} />

      <div
        className={
          'health-banner ' +
          (failed > 0 || offline.length > 0 ? 'bad' : certIssues > 0 || syncing > 0 ? 'warn' : '')
        }
      >
        <span className="health-banner-title">
          <i className="pulse-dot" />
          {totalIssues === 0 && syncing === 0
            ? '集群运行健康'
            : failed > 0 || offline.length > 0
              ? '发现需立即处理的异常'
              : '存在待关注事项'}
        </span>
        {totalIssues === 0 && syncing === 0 ? (
          <span>所有在线 Worker 配置已同步，受管证书均在有效期内。</span>
        ) : (
          <>
            {offline.length > 0 && (
              <a href="#nodes">
                离线节点 <b>{offline.length}</b>
              </a>
            )}
            {failed > 0 && (
              <a href="#services?tab=publish">
                配置发布失败 <b>{failed}</b>
              </a>
            )}
            {syncing > 0 && (
              <a href="#services?tab=publish">
                等待配置生效 <b>{syncing}</b>
              </a>
            )}
            {certIssues > 0 && (
              <a href="#certificates">
                证书即将到期或签发失败 <b>{certIssues}</b>
              </a>
            )}
          </>
        )}
      </div>

      <div className="stats">
        {stats.map((s) => (
          <div key={s.title} className="stat">
            <div className="stat-title">
              {s.title}
              <s.icon />
            </div>
            <b className="stat-value">{s.value}</b>
            <small>{s.sub}</small>
          </div>
        ))}
      </div>

      <div className="split">
        <Trends
          nodes={inventory.data?.nodes || []}
          sites={inventory.data?.sites || []}
          range={range}
          epoch={epoch}
        />
        <Panel
          title="节点状态"
          tools={
            <a className="link-button" href="#nodes">
              全部节点 ({nodes.length}) →
            </a>
          }
          flush
        >
          <Grid
            rows={nodes.slice(0, 8)}
            empty="登记并接入 Worker 后显示运行状态"
            rowKey={(n) => n.id}
            columns={[
              {
                title: 'Worker',
                cell: (n) => (
                  <>
                    <LinkButton onClick={() => setFocus(n.id)}>{n.name}</LinkButton>
                    {n.metrics && (
                      <small className="subline num-cell">
                        CPU {fmt(n.metrics.cpuPercent, 0)}% · 内存 {fmt(n.metrics.memoryPercent, 0)}%
                      </small>
                    )}
                  </>
                ),
              },
              { title: '状态', cell: (n) => <NodeStatus node={n} /> },
              { title: '目标 / 生效', cell: (n) => <Revisions node={n} /> },
            ]}
          />
        </Panel>
      </div>

      <Panel
        title="访问统计报表"
        tools={
          <Segments
            value={group}
            onChange={setGroup}
            items={[
              ['service', '按服务'],
              ['node', '按 Worker'],
              ['machine', '按机器'],
            ]}
          />
        }
        flush
      >
        <div className="report-period">
          <Chip tone="blue">{windows.find(([id]) => id === range)?.[1]}</Chip>
          <span>点击列标题可按请求量、错误率、流量或延时排序</span>
          <a
            className="link-button push-right"
            href={'/api/reports?format=csv&group=' + group + '&range=' + range}
            download
          >
            导出 CSV
          </a>
        </div>
        <Grid
          rows={sortedReports}
          rowKey={(r) => r.id}
          empty="此维度尚无访问统计"
          columns={[
            {
              title: group === 'node' ? 'Worker' : group === 'machine' ? '机器' : '服务',
              cell: (r) => <strong>{r.name || r.id}</strong>,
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
                    <span className={r.errors5xx > 0 ? 'danger-text' : ''}>{fmt(r.errors5xx)}</span>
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
              cell: (r) => <span className="num-cell">{r.sampleCount ? bytes(r.bytes) : '—'}</span>,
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
      {focused && (
        <NodeSheet
          node={focused}
          sites={inventory.data?.sites || []}
          close={() => setFocus('')}
          saved={refresh}
        />
      )}
    </>
  )
}
