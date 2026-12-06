import { useState } from 'react'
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
export default function Overview() {
  const [range, setRange] = useState<Range>('1h'),
    [group, setGroup] = useState<'node' | 'machine' | 'service'>('node'),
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
    sampled = online.filter((n) => n.metrics && Date.now() - Date.parse(n.metrics.time) < 120000),
    focused = nodes.find((n) => n.id === focus)
  const rates = sampled.map((n) => n.requestsPerSecond).filter((v): v is number => v != null)
  const refresh = () => {
    inventory.reload()
    reports.reload()
    setEpoch((v) => v + 1)
  }
  const certIssues = inventory.data?.certs.filter(
    (c) =>
      c.status === 'failed' ||
      (c.expiresAt &&
        !c.expiresAt.startsWith('0001-') &&
        Date.parse(c.expiresAt) < Date.now() + 30 * 86400000),
  ).length
  const failed = nodes.filter((n) => n.applyError).length
  const stats = [
    {
      title: '在线 Worker',
      value: inventory.data ? online.length : '—',
      sub: '已登记 ' + (inventory.data ? nodes.length : '—') + ' 个节点',
      icon: IconDesktop,
    },
    {
      title: '启用服务',
      value: inventory.data ? inventory.data.sites.filter((s) => s.enabled).length : '—',
      sub: '共 ' + (inventory.data?.sites.length ?? '—') + ' 个受管服务',
      icon: IconBranch,
    },
    {
      title: '请求速率',
      value: rates.length
        ? fmt(
            rates.reduce((sum, v) => sum + v, 0),
            2,
          )
        : '—',
      sub: '在线节点 · 请求 / 秒',
      icon: IconThunderbolt,
    },
    {
      title: '活跃连接',
      value: sampled.length ? fmt(sampled.reduce((v, n) => v + n.metrics!.connections, 0)) : '—',
      sub: '最近一次 Nginx 采样',
      icon: IconDashboard,
    },
  ]
  return (
    <>
      <Heading title="运行总览" description="查看集群负载、节点配置状态和各维度的访问统计。">
        <Refresh click={refresh} loading={inventory.loading} />
      </Heading>
      <ErrorBox error={inventory.error || reports.error} />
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
      <div className="attention-line">
        <span>待处理</span>
        <a href="#certificates">
          证书到期或签发失败 <b>{certIssues ?? '—'}</b>
        </a>
        <a href="#services">
          节点配置发布失败 <b>{inventory.data ? failed : '—'}</b>
        </a>
      </div>
      <div className="split">
        <Trends
          nodes={inventory.data?.nodes || []}
          sites={inventory.data?.sites || []}
          range={range}
          setRange={setRange}
          epoch={epoch}
        />
        <Panel
          title="节点状态"
          tools={
            <a className="link-button" href="#nodes">
              全部节点 →
            </a>
          }
          flush
        >
          <Grid
            rows={nodes.slice(0, 6)}
            empty="登记并接入 Worker 后显示运行状态"
            rowKey={(n) => n.id}
            columns={[
              {
                title: 'Worker',
                cell: (n) => <LinkButton onClick={() => setFocus(n.id)}>{n.name}</LinkButton>,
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
              ['node', 'Worker'],
              ['machine', '机器'],
              ['service', '服务'],
            ]}
          />
        }
        flush
      >
        <div className="report-period">
          <Chip>{windows.find(([id]) => id === range)?.[1]}</Chip>
          <span>统计周期内的请求、错误与平均延时</span>
          <a
            className="link-button push-right"
            href={'/api/reports?format=csv&group=' + group + '&range=' + range}
            download
          >
            导出 CSV
          </a>
        </div>
        <Grid
          rows={reports.data}
          rowKey={(r) => r.id}
          empty="此维度尚无访问统计"
          columns={[
            {
              title: group === 'node' ? 'Worker' : group === 'machine' ? '机器' : '服务',
              cell: (r) => r.name || r.id,
            },
            { title: '请求总数', cell: (r) => (r.sampleCount ? fmt(r.requests) : '—') },
            {
              title: '4xx / 5xx',
              cell: (r) => (r.sampleCount ? fmt(r.errors4xx) + ' / ' + fmt(r.errors5xx) : '—'),
            },
            { title: '响应流量', cell: (r) => (r.sampleCount ? bytes(r.bytes) : '—') },
            {
              title: '平均延时',
              cell: (r) => (r.sampleCount && r.requests ? fmt(r.avgLatencyMs, 1) + ' ms' : '—'),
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
