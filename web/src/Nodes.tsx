import { useState } from 'react'
import { Button, Message, Modal } from '@arco-design/web-react'
import { IconPlus } from '@arco-design/web-react/icon'
import { ago, fmt, ident, message, request, time, useResource } from './api'
import { Chip, ErrorBox, FilterBar, FilterPills, FloatingBulkBar, FormDialog, Grid, Heading, LinkButton, MeterBar, PageTabs, Panel, Refresh, RowMenu } from './ui'
import { JoinCommands } from './JoinCommands'
import { NodeDetail, type NodeTab as DetailTab } from './NodeSheet'
import { NodeForm, rejoinNode, RetirementDialog, type ExitMode } from './node-dialogs'
import { NodeStatus, rev } from './node-ui'
import Migrations from './Migrations'
import Releases, { BatchRollout, newerUpgradeTargets, NginxQuickUpgrade } from './Releases'
import { hasUpgradePlatform, nginxUpgradeActive, upgradeActive, WorkerUpgradeDialog } from './worker-upgrade'
import { NginxVersion, useNginxUpgrades } from './nginx-upgrade'
import type { Join, NodeRow, Release, Site } from './models'
import { freshMetrics } from './service-health'
import { availableUpgrade, displayVersion, dockerWorker, matchesWorker, nodeRecovering, normalizeVersion } from './release-version'
import { navigate, routeURL, useHashRoute } from './router'
import PublishCenter from './PublishCenter'
import { canPublish, PublishDialog, usePublication } from './Publishing'

type NodeTab = 'list' | 'migrations' | 'releases' | 'publish'
type StatusFilter = 'all' | 'online' | 'offline' | 'pending' | 'error' | 'waiting'

export default function Nodes() {
  const { page, params, setParams } = useHashRoute()
  const detail = page === 'nodes/detail'
  const tab = (detail ? 'list' : ['migrations', 'releases', 'publish'].includes(params.get('tab') || '') ? params.get('tab') : 'list') as NodeTab
  const scope = params.get('scope') === 'retired' ? 'retired' : 'active'
  const statusFilter = (params.get('status') || 'all') as StatusFilter
  const search = params.get('q') || ''
  const focus = detail ? params.get('id') || '' : ''
  const [upgrading, setUpgrading] = useState('')
  const [bulkUpgrade, setBulkUpgrade] = useState<'all' | 'selected'>()
  const [selected, setSelected] = useState<string[]>([])
  const [batchDetach, setBatchDetach] = useState(false)
  const [edit, setEdit] = useState<NodeRow | null>()
  const [retiring, setRetiring] = useState<{ node: NodeRow; mode: ExitMode }>()
  const [info, setInfo] = useState<Join>()
  const [joining, setJoining] = useState('')
  const [publish, setPublish] = useState<{ title: string; nodeIds: string[] }>()
  const showPublication = tab === 'publish' || selected.length > 0
  const publication = usePublication(showPublication && params.get('publishCenter') !== '1')
  const publishable = publication.error ? [] : (publication.data || []).filter(canPublish)

  const siteCatalog = useResource((signal) => tab === 'list' ? request<Site[]>('/services?view=summary', 'GET', undefined, signal)
    : Promise.resolve(undefined), [tab])
  const catalog = useResource((signal) => tab === 'list' ? request<Release[]>('/releases', 'GET', undefined, signal)
    : Promise.resolve(undefined), [tab])
  const machines = useResource((signal) => (tab === 'list' || tab === 'publish')
    ? request<NodeRow[]>('/nodes?view=summary', 'GET', undefined, signal) : Promise.resolve(undefined), [tab], tab === 'list' ? 7000 : 0)
  const nginx = useNginxUpgrades(machines, tab === 'list' && scope === 'active')
  const { data, error, loading, reload: reloadLive } = machines
  const open = (node: NodeRow, nodeTab: DetailTab = 'overview', nodeAction?: 'reapply') =>
    navigate('nodes/detail', { id: node.id, tab: nodeTab, nodeAction, from: location.hash })
  const close = () => {
    if (detail) navigate('nodes')
    else setParams({ focus: undefined, nodeTab: undefined, nodeAction: undefined })
  }
  function join(node: NodeRow) {
    if (joining) return
    Modal.confirm({
      title: '重新生成接入命令',
      content: '将使「' + node.name + '」尚未使用的接入令牌失效。使用新命令接入后会继续使用该机器身份。',
      okText: '生成命令',
      okButtonProps: { status: 'danger' },
      cancelText: '取消',
      onOk: async () => {
        setJoining(node.id)
        try {
          const commands = await rejoinNode(node)
          if (commands) setInfo(commands)
        } finally { setJoining('') }
      },
    })
  }
  const reload = () => {
    reloadLive()
    siteCatalog.reload()
    catalog.reload()
    nginx.catalog.reload()
    if (showPublication) publication.reload()
  }
  const scopedNodes = (data || []).filter((n) => (scope === 'retired') === (n.status === 'retired'))
  const counts = {
    all: scopedNodes.length,
    online: scopedNodes.filter((n) => n.status === 'online').length,
    offline: scopedNodes.filter((n) => n.status === 'offline').length,
    pending: scopedNodes.filter((n) => n.status === 'pending').length,
    waiting: scopedNodes.filter((n) => !n.applyError && n.desiredRevision !== n.appliedRevision).length,
    error: scopedNodes.filter((n) => !!n.applyError).length,
  }
  const nodes = scopedNodes
    .filter((n) => {
      if (scope === 'retired') return true
      if (statusFilter === 'online') return n.status === 'online'
      if (statusFilter === 'offline') return n.status === 'offline'
      if (statusFilter === 'pending') return n.status === 'pending'
      if (statusFilter === 'waiting') return !n.applyError && n.desiredRevision !== n.appliedRevision
      if (statusFilter === 'error') return !!n.applyError
      return true
    })
    .filter((n) =>
      [n.name, n.hostname, n.address, n.id].some((t) =>
        t?.toLowerCase().includes(search.trim().toLowerCase()),
      ),
    )

  const upgradeTargets = newerUpgradeTargets(catalog.data || [], data || [])
  const chosen = nodes.filter((node) => selected.includes(node.id))
  const chosenPublish = publishable.filter((plan) => chosen.some((node) => node.id === plan.nodeId))
  const chosenUpgrade = newerUpgradeTargets(catalog.data || [], chosen)
  const canDetach = chosen.length > 0 && chosen.every((node) => node.status !== 'retired' && !node.detachPending &&
    !nodeRecovering(node) && node.capabilities?.includes('detach'))

  const upgradeNode = data?.find((n) => n.id === upgrading)
  const focused = data?.find((n) => n.id === focus)

  const upgradeDialog = nginx.dialog || (upgradeNode && <WorkerUpgradeDialog key={upgradeNode.id} node={upgradeNode}
    track={detail && params.get('tab') === 'tasks'} machines={machines} releases={catalog}
    close={() => setUpgrading('')} manage={() => {
      setUpgrading('')
      navigate('nodes', { tab: 'releases', view: 'packages' })
    }} />)

  if (detail) return <>
    <ErrorBox error={error || siteCatalog.error} />
    {focused ? <NodeDetail key={focused.id} node={focused} sites={siteCatalog.data || []} saved={reload} close={close}
      upgrade={() => setUpgrading(focused.id)}
      nginxUpgrade={() => nginx.open(focused.id)}
      initialAction={params.get('nodeAction') === 'reapply' ? 'reapply' : undefined} />
      : <p className="note">{loading ? '正在读取机器…' : '未找到该机器。'}</p>}
    {upgradeDialog}
  </>

  const tabs = <PageTabs label="机器管理" value={tab}
    onChange={(tab) => setParams({ tab, focus: undefined, nodeTab: undefined, nodeAction: undefined, q: undefined })}
    items={[
      ['list', '机器清单', { count: data?.length }], ['migrations', '机器迁移'],
      ['releases', '版本与升级'], ['publish', '配置发布', { count: publishable.length || undefined }],
    ]} />
  return (
    <>
      {tab !== 'publish' && <Heading title="机器管理">
        {tab === 'list' && <Refresh click={reload} loading={loading} />}
        {tab === 'list' && scope === 'active' && !chosen.length && <NginxQuickUpgrade nodes={nodes} machines={machines} upgrades={nginx} />}
        {tab === 'list' && upgradeTargets.length > 0 && (
          <Button onClick={() => setBulkUpgrade('all')}>一键升级接入程序 ({upgradeTargets.length})</Button>
        )}
        {tab === 'list' && (
          <Button type="primary" icon={<IconPlus />} onClick={() => setEdit(null)}>
            接入机器
          </Button>
        )}
      </Heading>}
      <ErrorBox error={error || siteCatalog.error || catalog.error || nginx.catalog.error} />
      {tab !== 'publish' && tabs}

      {tab === 'migrations' ? (
        <Migrations embedded />
      ) : tab === 'releases' ? (
        <Releases embedded />
      ) : tab === 'publish' ? (
        <PublishCenter nodes={data || []} publication={publication} tabs={tabs}
          inspect={(id) => navigate('nodes/detail', { id, tab: 'publish', from: location.hash })}
          publish={(nodeIds, title) => setPublish({ title, nodeIds })} />
      ) : (
        <Panel flush>
          <FilterBar className="panel-toolbar" reset={statusFilter !== 'all' || search || scope !== 'active'
            ? () => setParams({ status: undefined, q: undefined, scope: undefined }) : undefined}>
            {scope === 'active' && (
              <FilterPills label="状态筛选" value={statusFilter} onChange={(status) => setParams({ status })} items={[
                ['all', `全部 ${counts.all}`], ['online', `在线 ${counts.online}`], ['offline', `离线 ${counts.offline}`],
                ['pending', `待接入 ${counts.pending}`], ['waiting', `待生效 ${counts.waiting}`],
                ['error', `失败 ${counts.error}`, { danger: counts.error > 0 }],
              ]} />
            )}
            <div className="actions push-right">
              <select
                aria-label="机器使用状态"
                className="compact-select"
                value={scope}
                onChange={(e) => setParams({ scope: e.target.value, status: 'all' })}
              >
                <option value="active">在用机器</option>
                <option value="retired">退出记录</option>
              </select>
              <input
                type="search"
                className="compact-select"
                aria-label="搜索机器"
                placeholder="搜索名称、主机或地址"
                value={search}
                onChange={(e) => setParams({ q: e.target.value }, { replace: true })}
              />
            </div>
          </FilterBar>
            <FloatingBulkBar count={scope === 'active' ? chosen.length : 0} clear={() => setSelected([])}>
              <Button disabled={!chosenPublish.length} onClick={() => setPublish({
                title: '发布所选机器配置', nodeIds: chosenPublish.map((plan) => plan.nodeId),
              })}>批量发布</Button>
              <Button disabled={!chosenUpgrade.length} onClick={() => setBulkUpgrade('selected')}>批量升级接入程序</Button>
              <NginxQuickUpgrade nodes={chosen} machines={machines} upgrades={nginx} />
              <Button status="danger" disabled={!canDetach} onClick={() => setBatchDetach(true)}>批量解除管理</Button>
            </FloatingBulkBar>
            <Grid
              rows={nodes}
              loading={loading}
              className="worker-inventory"
              rowKey={(n) => n.id}
              rowSelection={scope === 'active' ? { type: 'checkbox', selectedRowKeys: chosen.map((node) => node.id),
                onChange: (keys) => setSelected(keys.map(String)) } : undefined}
              empty="尚无匹配的机器"
              columns={[
                {
                  title: '机器 / IP', width: 180, className: 'machine-identity',
                  cell: (n) => <div title={[n.name, n.hostname, n.address, n.os, n.arch].filter(Boolean).join(' · ')}>
                    <div className="worker-line"><LinkButton onClick={() => open(n)}>{n.name}</LinkButton></div>
                    <small className="machine-address mono">{n.address || n.hostname || '—'}</small>
                  </div>,
                },
                { title: '状态', width: '9%', cell: (n) => <><NodeStatus node={n} /><small className="subline" title={time(n.lastSeen)}>{ago(n.lastSeen)}</small></> },
                {
                  title: '接入程序', width: '10%',
                  cell: (n) => {
                    const next = availableUpgrade(catalog.data || [], n)
                    const active = upgradeActive(n)
                    return <>
                      <div className="mono" title={n.version}>{n.version ? displayVersion(n.version) : '—'}</div>
                      {dockerWorker(n) && !n.detachPending && n.status !== 'retired'
                        ? <button type="button" className="link-button machine-upgrade-link" title="查看 Docker 镜像升级命令" onClick={() => setUpgrading(n.id)}>Docker</button>
                        : !n.detachPending && hasUpgradePlatform(n) && (active || next) ?
                        <button type="button" className="link-button machine-upgrade-link" title={active ? '查看接入程序升级' : '升级接入程序'} onClick={() => setUpgrading(n.id)}>
                          {active ? '升级中' : '↑ ' + displayVersion(next!.version)}
                        </button> : n.version && <small className="subline">{dockerWorker(n) ? 'Docker' : '二进制'}</small>}
                    </>
                  },
                },
                { title: 'Nginx 版本', width: '11%', cell: (n) => <NginxVersion node={n} upgrades={nginx} compact /> },
                {
                  title: '资源水位', width: '17%',
                  cell: (n) => {
                    const sample = freshMetrics(n)
                    return <div className="meter-pair" title={time(sample?.time)}>
                      <MeterBar label="CPU" value={sample?.cpuPercent} />
                      <MeterBar label="MEM" value={sample?.memoryPercent} />
                    </div>
                  },
                },
                {
                  title: '实时负载', width: '12%',
                  cell: (n) => {
                    const sample = freshMetrics(n)
                    return <><div className="machine-qps"><strong className="mono">{fmt(sample ? n.requestsPerSecond : undefined, 2)}</strong> QPS</div>
                      <small className="subline">连接 {fmt(sample?.connections)}</small></>
                  },
                },
                {
                  title: '服务数', width: '7%', className: 'machine-services',
                  cell: (n) => {
                    const sites = (siteCatalog.data || []).filter((site) => site.enabled && site.nodeIds?.includes(n.id))
                    return <a className="link-button" href={routeURL('services', { worker: n.id, from: 'nodes' })}
                      aria-label={sites.length + ' 个服务'} title={sites.map((site) => site.name).join('、')}><Chip tone="blue">{sites.length}</Chip></a>
                  },
                },
                {
                  title: '配置版本', width: '10%',
                  cell: (n) => <div className="worker-revision" title={n.applyError || undefined}>
                    <span className="mono">{rev(n.appliedRevision)}</span>
                    {n.desiredRevision !== n.appliedRevision || !!n.applyError
                      ? <small className={'subline' + (n.applyError ? ' danger-text' : '')}>
                          {n.applyError ? '失败' : '待生效'} {rev(n.desiredRevision)}
                        </small>
                      : n.appliedRevision ? <small className="subline revision-applied">已生效</small> : <small className="subline">未发布</small>}
                  </div>,
                },
                {
                  title: '操作', width: 172,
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
                      {pending || offline ? <LinkButton onClick={() => open(n)}>{pending ? '查看接入' : '查看详情'}</LinkButton> : <>
                        {problem ? <Button size="mini" type="primary" disabled={recovering} onClick={() => open(n, 'publish')}>去发布</Button>
                          : <LinkButton onClick={() => open(n)}>详情</LinkButton>}
                        <a className="link-button" href={routeURL('nodes/detail', { id: n.id, tab: 'logs', from: location.hash })}>日志</a>
                      </>}
                      <RowMenu items={pending
                        ? [{ label: '查看详情', run: () => open(n) }, remove]
                        : [
                          ...(offline ? [{ label: '查看配置与发布', run: () => open(n, 'publish') }, history] : []),
                          ...upgrade,
                          ...(n.os === 'linux' ? [{ label: nginxUpgradeActive(n) ? '查看 Nginx 升级' : '升级 Nginx', run: () => nginx.open(n.id) }] : []),
                          migration,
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
      {info && <JoinCommands info={info} node={data?.find((node) => node.id === info.id)} close={() => setInfo(undefined)}
        regenerate={async () => setInfo(await request('/nodes/' + ident(info.id) + '/rejoin', 'POST', {}))} />}
      {bulkUpgrade && <BatchRollout targets={bulkUpgrade === 'all' ? upgradeTargets : chosenUpgrade} preselect
        close={() => setBulkUpgrade(undefined)} saved={reload} />}
      {batchDetach && <FormDialog title="批量解除管理" ok="确认解除管理" danger close={() => setBatchDetach(false)}
        disabled={!canDetach} submit={async () => {
          const results = await Promise.allSettled(chosen.map((node) => request('/nodes/' + ident(node.id) + '/detach', 'POST', {})))
          reload()
          const failed = results.flatMap((result, index) => result.status === 'rejected' ? [{ node: chosen[index], message: message(result.reason) }] : [])
          setSelected(failed.map((row) => row.node.id))
          if (results.length > failed.length) Message.success(`已向 ${results.length - failed.length} 台机器请求解除管理`)
          if (failed.length) throw Error(failed.map((row) => row.node.name + ' · ' + row.message).join('；'))
          setBatchDetach(false)
        }}>
        <p>将解除 {chosen.length} 台机器的管理关系。机器确认后清除接入凭据并停止同步，Nginx 继续运行当前配置。</p>
        <p>{chosen.map((node) => node.name).join('、')}</p>
        <p>离线机器恢复连接后执行。需要重新接入时，从退出记录重新生成命令。</p>
      </FormDialog>}
      {upgradeDialog}
      {publish && <PublishDialog {...publish} publication={publication} close={() => setPublish(undefined)} saved={reload} />}
    </>
  )
}
