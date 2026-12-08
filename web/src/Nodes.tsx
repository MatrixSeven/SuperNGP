import { useEffect, useState } from 'react'
import { Button } from '@arco-design/web-react'
import { IconPlus } from '@arco-design/web-react/icon'
import { ago, fmt, ident, request, time, useResource } from './api'
import { Chip, ErrorBox, Grid, Heading, LinkButton, MeterBar, Panel, Refresh, Segments } from './ui'
import { JoinCommands } from './JoinCommands'
import { NodeForm, NodeSheet, NodeStatus, rev } from './node-ui'
import Migrations from './Migrations'
import Releases from './Releases'
import { hasUpgradePlatform, upgradeActive, WorkerUpgradeDialog } from './worker-upgrade'
import type { Join, NodeRow, Site } from './models'
import { freshMetrics } from './service-health'

type NodeTab = 'list' | 'migrations' | 'releases'
type StatusFilter = 'all' | 'online' | 'offline' | 'pending' | 'error'

function resolveNodeTab(): NodeTab {
  const [route, qs] = location.hash.slice(1).split('?')
  if (route === 'migrations') return 'migrations'
  if (route === 'releases') return 'releases'
  const t = new URLSearchParams(qs).get('tab')
  if (t === 'migrations' || t === 'releases') return t
  return 'list'
}

export default function Nodes() {
  const [tab, setTab] = useState<NodeTab>(resolveNodeTab)
  const [view, setView] = useState<'worker' | 'machine'>('worker'),
    [scope, setScope] = useState<'active' | 'retired'>('active'),
    [statusFilter, setStatusFilter] = useState<StatusFilter>('all'),
    [search, setSearch] = useState(''),
    [focus, setFocus] = useState(() => new URLSearchParams(location.hash.split('?')[1]).get('focus') || ''),
    [upgrading, setUpgrading] = useState(''),
    [edit, setEdit] = useState<NodeRow | null>(),
    [info, setInfo] = useState<Join>()

  useEffect(() => {
    const sync = () => {
      setTab(resolveNodeTab())
      const id = new URLSearchParams(location.hash.split('?')[1]).get('focus')
      if (id) setFocus(id)
    }
    window.addEventListener('hashchange', sync)
    return () => window.removeEventListener('hashchange', sync)
  }, [])

  const siteCatalog = useResource((signal) => request<Site[]>('/services?view=summary', 'GET', undefined, signal), [])
  const { data, error, loading, reload: reloadLive } = useResource(
    async (s) => {
      const [nodes] = await Promise.all([
        request<NodeRow[]>('/nodes?view=summary', 'GET', undefined, s),
      ])
      return { nodes }
    },
    [],
    7000,
  )
  const reload = () => {
    reloadLive()
    siteCatalog.reload()
  }
  const scopedNodes = (data?.nodes || []).filter((n) => (scope === 'retired') === (n.status === 'retired'))
  const counts = {
    all: scopedNodes.length,
    online: scopedNodes.filter((n) => n.status === 'online').length,
    offline: scopedNodes.filter((n) => n.status === 'offline').length,
    pending: scopedNodes.filter((n) => n.status === 'pending').length,
    error: scopedNodes.filter((n) => !!n.applyError || n.desiredRevision !== n.appliedRevision).length,
  }
  const nodes = scopedNodes
    .filter((n) => {
      if (scope === 'retired') return true
      if (statusFilter === 'online') return n.status === 'online'
      if (statusFilter === 'offline') return n.status === 'offline'
      if (statusFilter === 'pending') return n.status === 'pending'
      if (statusFilter === 'error') return !!n.applyError || n.desiredRevision !== n.appliedRevision
      return true
    })
    .filter((n) =>
      [n.name, n.hostname, n.address, n.id].some((t) =>
        t?.toLowerCase().includes(search.trim().toLowerCase()),
      ),
    )

  const upgradeNode = data?.nodes.find((n) => n.id === upgrading)
  const focused = data?.nodes.find((n) => n.id === focus),
    groups = Object.values(
      nodes.reduce<Record<string, NodeRow[]>>((o, n) => {
        ;(o[n.hostname || n.address || n.id] ??= []).push(n)
        return o
      }, {}),
    )

  return (
    <>
      <Heading
        title="机器与 Worker"
        description="统一管理受管节点接入、运行状态、跨节点服务迁移与 Worker 版本升级。"
      >
        {tab === 'list' && <Refresh click={reload} loading={loading} />}
        {tab === 'list' && (
          <Button type="primary" icon={<IconPlus />} onClick={() => setEdit(null)}>
            登记 Worker
          </Button>
        )}
      </Heading>
      <ErrorBox error={error || siteCatalog.error} />
      <div className="tabs-line">
        <Segments
          value={tab}
          onChange={setTab}
          items={[
            ['list', '节点清单'],
            ['migrations', '节点迁移'],
            ['releases', '版本与升级'],
          ]}
        />
      </div>

      {tab === 'migrations' ? (
        <Migrations embedded />
      ) : tab === 'releases' ? (
        <Releases embedded />
      ) : (
        <Panel
          title="节点清单"
          tools={
            <Segments
              value={view}
              onChange={setView}
              items={[
                ['worker', '按 Worker'],
                ['machine', '按机器'],
              ]}
            />
          }
          flush
        >
          <div className="panel-toolbar">
            {scope === 'active' && (
              <div className="filter-pills" role="group" aria-label="状态筛选">
                {(
                  [
                    ['all', `全部 ${counts.all}`],
                    ['online', `在线 ${counts.online}`],
                    ['offline', `离线 ${counts.offline}`],
                    ['pending', `待接入 ${counts.pending}`],
                    ['error', `待同步/异常 ${counts.error}`],
                  ] as const
                ).map(([k, label]) => (
                  <button
                    key={k}
                    type="button"
                    className={'pill' + (statusFilter === k ? ' active' : '') + (k === 'error' && counts.error > 0 ? ' warn' : '')}
                    onClick={() => setStatusFilter(k)}
                  >
                    {label}
                  </button>
                ))}
              </div>
            )}
            <div className="actions push-right">
              <select
                aria-label="节点使用状态"
                className="compact-select"
                value={scope}
                onChange={(e) => {
                  setScope(e.target.value as 'active' | 'retired')
                  setStatusFilter('all')
                }}
              >
                <option value="active">在用节点</option>
                <option value="retired">退役记录</option>
              </select>
              <input
                type="search"
                className="compact-select"
                aria-label="搜索节点"
                placeholder="搜索名称、主机或地址"
                value={search}
                onChange={(e) => setSearch(e.target.value)}
              />
            </div>
          </div>
          {view === 'worker' ? (
            <Grid
              rows={nodes}
              className="worker-inventory"
              rowKey={(n) => n.id}
              empty="尚无匹配的 Worker"
              columns={[
                {
                  title: 'Worker / 主机',
                  cell: (n) => (
                    <>
                      <div className="inline-badges worker-line">
                        <i className={'status-pin ' + (n.status === 'online' ? 'good' : n.status === 'offline' ? 'bad' : n.status === 'pending' ? 'warn' : 'idle')} />
                        <LinkButton onClick={() => setFocus(n.id)}>{n.name}</LinkButton>
                      </div>
                      <small className="subline mono">{[n.hostname, n.address].filter(Boolean).join(' · ') || '—'}</small>
                      {n.os && <Chip>{n.os}/{n.arch}{n.version ? ' · ' + n.version : ''}</Chip>}
                    </>
                  ),
                },
                { title: '状态', cell: (n) => <><NodeStatus node={n} /><small className="subline" title={time(n.lastSeen)}>{ago(n.lastSeen)}</small></> },
                {
                  title: '资源水位',
                  cell: (n) => {
                    const sample = freshMetrics(n)
                    return <div className="meter-pair" title={time(sample?.time)}>
                      <MeterBar label="CPU" value={sample?.cpuPercent} />
                      <MeterBar label="MEM" value={sample?.memoryPercent} />
                    </div>
                  },
                },
                {
                  title: '实时负载',
                  cell: (n) => {
                    const sample = freshMetrics(n)
                    return <><strong className="mono">{fmt(sample ? n.requestsPerSecond : undefined, 2)}</strong> QPS
                      <small className="subline">活跃连接 {fmt(sample?.connections)}</small></>
                  },
                },
                {
                  title: '承载服务',
                  cell: (n) => {
                    const sites = (siteCatalog.data || []).filter((site) => site.enabled && site.nodeIds?.includes(n.id))
                    return <div className="worker-services">
                      <a className="link-button" href={'#services?worker=' + ident(n.id)}><Chip tone="blue">{sites.length} 个服务</Chip></a>
                      <div className="inline-badges">
                        {sites.slice(0, 2).map((site) => <Chip key={site.id}>{site.name}</Chip>)}
                      </div>
                    </div>
                  },
                },
                {
                  title: '目标 / 生效',
                  cell: (n) => <div className="worker-revision">
                    <span className="mono">{rev(n.desiredRevision)} / {rev(n.appliedRevision)}</span>
                    <div title={n.applyError || undefined}>
                      {n.applyError ? <Chip tone="bad">失败</Chip>
                        : n.desiredRevision !== n.appliedRevision ? <Chip tone="warn">待生效</Chip>
                        : n.appliedRevision ? <Chip tone="good">已同步</Chip> : <Chip>未发布</Chip>}
                    </div>
                  </div>,
                },
                {
                  title: '操作',
                  cell: (n) => (
                    <div className="actions">
                      <LinkButton onClick={() => setFocus(n.id)}>详情与发布</LinkButton>
                      {n.status !== 'retired' && <a className="link-button" href={'#logs?node=' + ident(n.id)}>日志</a>}
                      {hasUpgradePlatform(n) && (
                        <LinkButton onClick={() => setUpgrading(n.id)}>
                          {upgradeActive(n) ? '跟踪升级' : '升级'}
                        </LinkButton>
                      )}
                      {n.status !== 'retired' && (
                        <LinkButton onClick={() => setEdit(n)}>编辑</LinkButton>
                      )}
                    </div>
                  ),
                },
              ]}
            />
          ) : (
            <Grid
              rows={groups}
              rowKey={(g) => g[0].id}
              empty="暂无受管机器"
              columns={[
                { title: '主机', cell: (g) => g[0].hostname || g[0].address || g[0].name },
                {
                  title: '地址',
                  cell: (g) => (
                    <span className="mono">
                      {[...new Set(g.map((n) => n.address).filter(Boolean))].join('、') || '—'}
                    </span>
                  ),
                },
                {
                  title: '在线 / 总数',
                  cell: (g) => g.filter((n) => n.status === 'online').length + ' / ' + g.length,
                },
                {
                  title: '资源水位',
                  cell: (g) => {
                    const newest = g.flatMap((n) => freshMetrics(n) || []).sort((a, b) => Date.parse(b.time) - Date.parse(a.time))[0]
                    return <div className="meter-pair" title={time(newest?.time)}>
                      <MeterBar label="CPU" value={newest?.cpuPercent} />
                      <MeterBar label="MEM" value={newest?.memoryPercent} />
                    </div>
                  },
                },
                {
                  title: '实时负载',
                  cell: (g) => {
                    const rates = g.filter((node) => freshMetrics(node) && node.requestsPerSecond != null)
                    return <strong className="mono">{fmt(rates.length ? rates.reduce((sum, node) => sum + node.requestsPerSecond!, 0) : undefined, 2)} QPS</strong>
                  },
                },
                {
                  title: 'Worker',
                  cell: (g) => (
                    <div className="actions">
                      {g.map((n) => (
                        <LinkButton key={n.id} onClick={() => setFocus(n.id)}>
                          {n.name}
                        </LinkButton>
                      ))}
                    </div>
                  ),
                },
              ]}
            />
          )}
        </Panel>
      )}
      {edit !== undefined && (
        <NodeForm
          node={edit || undefined}
          close={() => setEdit(undefined)}
          saved={reload}
          joined={setInfo}
        />
      )}
      {info && <JoinCommands info={info} close={() => setInfo(undefined)} />}
      {upgradeNode && (
        <WorkerUpgradeDialog key={upgradeNode.id} node={upgradeNode} track={false} saved={reload}
          close={() => setUpgrading('')}
          manage={() => {
            setUpgrading('')
            location.hash = '#nodes?tab=releases&view=packages'
          }}
        />
      )}
      {focused && (
        <NodeSheet
          node={focused}
          sites={siteCatalog.data || []}
          saved={reload}
          close={() => setFocus('')}
        />
      )}
    </>
  )
}
