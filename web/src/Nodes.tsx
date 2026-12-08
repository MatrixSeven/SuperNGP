import { useState } from 'react'
import { Button } from '@arco-design/web-react'
import { IconPlus } from '@arco-design/web-react/icon'
import { ago, fmt, ident, request, time, useResource } from './api'
import { Chip, ErrorBox, Grid, Heading, LinkButton, MeterBar, Panel, Refresh, RowMenu, Segments } from './ui'
import { JoinCommands } from './JoinCommands'
import { NodeSheet, type NodeTab as SheetTab } from './NodeSheet'
import { NodeForm, rejoinNode, RetirementDialog, type ExitMode } from './node-dialogs'
import { NodeStatus, rev } from './node-ui'
import Migrations from './Migrations'
import Releases, { BatchRollout, newerUpgradeTargets } from './Releases'
import { hasUpgradePlatform, upgradeActive, WorkerUpgradeDialog } from './worker-upgrade'
import type { Join, NodeRow, Release, Site } from './models'
import { freshMetrics } from './service-health'
import { availableUpgrade, displayVersion, latestCompatible, matchesWorker, nodeRecovering, normalizeVersion } from './release-version'
import { navigate, routeURL, useHashRoute } from './router'

type NodeTab = 'list' | 'migrations' | 'releases'
type StatusFilter = 'all' | 'online' | 'offline' | 'pending' | 'error'

export default function Nodes() {
  const { params, setParams } = useHashRoute()
  const tab = (['migrations', 'releases'].includes(params.get('tab') || '') ? params.get('tab') : 'list') as NodeTab
  const scope = params.get('scope') === 'retired' ? 'retired' : 'active'
  const statusFilter = (params.get('status') || 'all') as StatusFilter
  const search = params.get('q') || ''
  const focus = params.get('focus') || ''
  const [upgrading, setUpgrading] = useState('')
  const [bulkUpgrade, setBulkUpgrade] = useState(false)
  const [edit, setEdit] = useState<NodeRow | null>()
  const [retiring, setRetiring] = useState<{ node: NodeRow; mode: ExitMode }>()
  const [info, setInfo] = useState<Join>()
  const [joining, setJoining] = useState('')

  const siteCatalog = useResource((signal) => tab === 'list' ? request<Site[]>('/services?view=summary', 'GET', undefined, signal)
    : Promise.resolve(undefined), [tab])
  const catalog = useResource((signal) => tab === 'list' ? request<Release[]>('/releases', 'GET', undefined, signal)
    : Promise.resolve(undefined), [tab])
  const { data, error, loading, reload: reloadLive } = useResource((signal) => tab === 'list'
    ? request<NodeRow[]>('/nodes?view=summary', 'GET', undefined, signal) : Promise.resolve(undefined), [tab], tab === 'list' ? 7000 : 0)
  const open = (node: NodeRow, nodeTab: SheetTab = 'overview', nodeAction?: 'reapply') =>
    setParams({ focus: node.id, nodeTab, nodeAction })
  const close = () => setParams({ focus: undefined, nodeTab: undefined, nodeAction: undefined })
  async function join(node: NodeRow) {
    if (joining) return
    setJoining(node.id)
    try {
      const commands = await rejoinNode(node)
      if (commands) setInfo(commands)
    } finally { setJoining('') }
  }
  const reload = () => {
    reloadLive()
    siteCatalog.reload()
    catalog.reload()
  }
  const scopedNodes = (data || []).filter((n) => (scope === 'retired') === (n.status === 'retired'))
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

  const upgradeTargets = newerUpgradeTargets(catalog.data || [], nodes)
  const upgradeNode = data?.find((n) => n.id === upgrading)
  const focused = data?.find((n) => n.id === focus)

  return (
    <>
      <Heading
        title="机器管理"
        description="统一管理受管节点接入、运行状态、跨节点服务迁移与机器版本升级。"
      >
        {tab === 'list' && <Refresh click={reload} loading={loading} />}
        {tab === 'list' && upgradeTargets.length > 0 && (
          <Button onClick={() => setBulkUpgrade(true)}>一键升级落后机器 ({upgradeTargets.length})</Button>
        )}
        {tab === 'list' && (
          <Button type="primary" icon={<IconPlus />} onClick={() => setEdit(null)}>
            接入机器
          </Button>
        )}
      </Heading>
      <ErrorBox error={error || siteCatalog.error || catalog.error} />
      <div className="tabs-line">
        <Segments
          value={tab}
          onChange={(tab) => setParams({ tab, focus: undefined, nodeTab: undefined, nodeAction: undefined, q: undefined })}
          items={[
            ['list', '机器清单'],
            ['migrations', '机器迁移'],
            ['releases', '版本与升级'],
          ]}
        />
      </div>

      {tab === 'migrations' ? (
        <Migrations embedded />
      ) : tab === 'releases' ? (
        <Releases embedded />
      ) : (
        <Panel title="机器清单" flush>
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
                    onClick={() => setParams({ status: k })}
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
                onChange={(e) => setParams({ scope: e.target.value, status: 'all' })}
              >
                <option value="active">在用节点</option>
                <option value="retired">退出记录</option>
              </select>
              <input
                type="search"
                className="compact-select"
                aria-label="搜索节点"
                placeholder="搜索名称、主机或地址"
                value={search}
                onChange={(e) => setParams({ q: e.target.value }, { replace: true })}
              />
            </div>
          </div>
            <Grid
              rows={nodes}
              className="worker-inventory"
              rowKey={(n) => n.id}
              empty="尚无匹配的机器"
              columns={[
                {
                  title: '机器 / 主机名', width: '22%',
                  cell: (n) => {
                    const latest = latestCompatible(catalog.data || [], n)
                    const next = availableUpgrade(catalog.data || [], n)
                    const current = latest && normalizeVersion(latest.version) === normalizeVersion(n.version)
                    return <>
                      <div className="inline-badges worker-line">
                        <i className={'status-pin ' + (n.status === 'online' ? 'good' : n.status === 'offline' ? 'bad' : n.status === 'pending' ? 'warn' : 'idle')} />
                        <LinkButton onClick={() => open(n)}>{n.name}</LinkButton>
                        {n.version && <small className="hint mono" title={'接入程序 · ' + [n.os, n.arch].join('/')}>{displayVersion(n.version)}</small>}
                      </div>
                      <div className="worker-line"><small className="subline mono" title={[n.hostname, n.address].filter(Boolean).join(' · ')}>{[n.hostname, n.address].filter(Boolean).join(' · ') || '—'}</small>
                        {n.status !== 'retired' && !n.detachPending && (next && hasUpgradePlatform(n) && !upgradeActive(n)
                          ? <button type="button" className="link-button machine-upgrade-link" onClick={() => setUpgrading(n.id)}>
                              <Chip tone="blue">升级到 {displayVersion(next.version)}</Chip>
                            </button>
                          : current && <Chip tone="good">已是最新</Chip>)}
                      </div>
                    </>
                  },
                },
                { title: '状态', width: '11%', cell: (n) => <><NodeStatus node={n} /><small className="subline" title={time(n.lastSeen)}>{ago(n.lastSeen)}</small></> },
                {
                  title: '资源水位', width: '16%',
                  cell: (n) => {
                    const sample = freshMetrics(n)
                    return <div className="meter-pair" title={time(sample?.time)}>
                      <MeterBar label="CPU" value={sample?.cpuPercent} />
                      <MeterBar label="MEM" value={sample?.memoryPercent} />
                    </div>
                  },
                },
                {
                  title: '实时负载', width: '11%',
                  cell: (n) => {
                    const sample = freshMetrics(n)
                    return <><strong className="mono">{fmt(sample ? n.requestsPerSecond : undefined, 2)}</strong> QPS
                      <small className="subline">活跃连接 {fmt(sample?.connections)}</small></>
                  },
                },
                {
                  title: '承载服务', width: '10%',
                  cell: (n) => {
                    const sites = (siteCatalog.data || []).filter((site) => site.enabled && site.nodeIds?.includes(n.id))
                    return <a className="link-button" href={routeURL('services', { tab: 'sites', worker: n.id, from: 'nodes' })}
                      title={sites.map((site) => site.name).join('、')}><Chip tone="blue">{sites.length} 个服务</Chip></a>
                  },
                },
                {
                  title: 'Nginx 配置版本', width: '13%',
                  cell: (n) => <div className="worker-revision" title={n.applyError || undefined}>
                    {n.appliedRevision > 0 && <Chip tone="good">{rev(n.appliedRevision)} 已生效</Chip>}
                    {n.desiredRevision !== n.appliedRevision || !!n.applyError
                      ? <small className={'subline' + (n.applyError ? ' danger-text' : '')}>
                          发布 {rev(n.desiredRevision)} · {n.applyError ? '失败' : '待生效'}
                        </small>
                      : !n.appliedRevision ? <Chip>未发布</Chip> : null}
                  </div>,
                },
                {
                  title: '操作', width: 152,
                  cell: (n) => {
                    if (n.status === 'retired') return <div className="row-actions">
                      {n.detached && <Button type="text" size="mini" loading={joining === n.id} onClick={() => void join(n)}>重新接入</Button>}
                      <LinkButton onClick={() => open(n, 'history')}>配置历史</LinkButton>
                      {n.detached && <RowMenu items={[{ label: '彻底移除…', danger: true, run: () => setRetiring({ node: n, mode: 'remove' }) }]} />}
                    </div>
                    if (n.detachPending) return <LinkButton onClick={() => open(n)}>查看详情</LinkButton>
                    const pending = n.status === 'pending', offline = n.status === 'offline'
                    const recovering = nodeRecovering(n)
                    const problem = !!n.applyError || n.desiredRevision !== n.appliedRevision
                    const candidates = (catalog.data || []).filter((r) => matchesWorker(r, n))
                    const hasOther = candidates.some((r) => normalizeVersion(r.version) !== normalizeVersion(n.version))
                    const upgrade = hasUpgradePlatform(n) && (hasOther || upgradeActive(n))
                      ? [{ label: upgradeActive(n) ? '查看程序升级' : '接入程序版本', run: () => setUpgrading(n.id) }]
                      : []
                    const history = { label: 'Nginx 配置历史', run: () => open(n, 'history') }
                    const migration = { label: '机器迁移', run: () => navigate('nodes', { tab: 'migrations', source: n.id }) }
                    const rejoin = { label: '重新生成接入命令', run: () => void join(n) }
                    const remove = { label: '彻底移除…', danger: true, run: () => setRetiring({ node: n, mode: 'remove' }) }
                    const detach = { label: '解除管理…', danger: true, run: () => setRetiring({ node: n, mode: 'detach' }) }
                    return <div className="row-actions">
                      {pending || offline ? <><Button type="text" size="mini" loading={joining === n.id} onClick={() => void join(n)}>
                        {pending ? '接入命令' : '重新接入'}</Button>
                        <LinkButton onClick={() => pending ? setEdit(n) : open(n)}>{pending ? '编辑' : '详情'}</LinkButton>
                      </> : <>
                        <Button size="mini" type={problem ? 'primary' : 'text'} disabled={recovering}
                          onClick={() => open(n, 'publish')}>{problem ? '去发布' : '发布'}</Button>
                        <a className="link-button" href={routeURL('logs', { node: n.id })}>日志</a>
                      </>}
                      <RowMenu items={pending
                        ? [{ label: '查看详情', run: () => open(n) }, remove]
                        : [
                          ...(offline ? [{ label: '查看配置与发布', run: () => open(n, 'publish') }, history] : []),
                          ...upgrade, migration,
                          ...(!offline ? [{ label: '编辑机器', run: () => setEdit(n) },
                            ...(n.desiredRevision ? [{ label: '重应用已发布配置', disabled: recovering, run: () => open(n, 'danger', 'reapply') }] : []), rejoin] : []),
                          detach, remove,
                        ]} />
                    </div>
                  },
                },
              ]}
            />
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
      {retiring && <RetirementDialog {...retiring} close={() => setRetiring(undefined)} saved={() => { setRetiring(undefined); reload() }} />}
      {info && <JoinCommands info={info} defaultOS={data?.find((node) => node.id === info.id)?.os} close={() => setInfo(undefined)} />}
      {bulkUpgrade && <BatchRollout targets={upgradeTargets} preselect
        close={() => setBulkUpgrade(false)} saved={reload} />}
      {upgradeNode && (
        <WorkerUpgradeDialog key={upgradeNode.id} node={upgradeNode} track={false} saved={reload}
          close={() => setUpgrading('')}
          manage={() => {
            setUpgrading('')
            navigate('nodes', { tab: 'releases', view: 'packages' })
          }}
        />
      )}
      {focused && <NodeSheet key={focused.id + (params.get('nodeAction') || '')} node={focused}
        sites={siteCatalog.data || []} saved={reload} close={close}
        initialAction={params.get('nodeAction') === 'reapply' ? 'reapply' : undefined} />}
    </>
  )
}
