import { JoinCommands } from './JoinCommands'
import { useEffect, useState } from 'react'
import { Button } from '@arco-design/web-react'
import { fmt, ident, request, time, useResource } from './api'
import { Chip, Copy, Details, DiffView, ErrorBox, FormDialog, Grid, LinkButton, PageTabs, Panel, Refresh, Segments, TaskProgress } from './ui'
import type { ConfigPreview, Join, Site } from './models'
import type { RecoveryNode } from './node-recovery'
import { hasUpgradePlatform, nginxUpgradeActive, upgradeActive } from './worker-upgrade'
import { dockerWorker } from './release-version'
import { NodeStatus, Revisions, rev } from './node-ui'
import { RetirementDialog, type ExitMode } from './node-dialogs'
import { routeURL, useHashRoute } from './router'
import Logs from './Logs'
import { bytes } from './models'
import { readReportRange, reportMinutes, reportWindows } from './report-windows'
import TrafficDetail from './TrafficDetail'
import { DetailLayout } from './DetailLayout'
import { DetailTrends } from './DetailTrends'
import { NodeTasks } from './NodeTasks'
import { canPublish, PublicationChanges, PublicationState, PublishDialog, publicationAction, usePublication } from './Publishing'
import './node-detail.css'

export type NodeTab = 'overview' | 'publish' | 'logs' | 'tasks' | 'history' | 'danger'

export function NodeDetail({
  node,
  sites,
  close,
  saved,
  upgrade,
  nginxUpgrade,
  initialTab = 'overview',
  initialAction,
}: {
  node: RecoveryNode
  sites: Site[]
  close: () => void
  saved: () => void
  upgrade: () => void
  nginxUpgrade: () => void
  initialTab?: NodeTab
  initialAction?: 'reapply'
}) {
  const router = useHashRoute()
  const range = readReportRange(router.params.get('range') || '24h')
  const traffic = router.params.get('view') === 'traffic'
  const visibleTab = router.params.get('tab') as NodeTab | null
  const unavailable = node.status === 'retired' || !!node.detachPending
  const tabs: [NodeTab, string][] = [['overview', '概览']]
  if (!unavailable) tabs.push(['publish', '配置与发布'], ['logs', '日志'])
  tabs.push(['tasks', '任务'])
  tabs.push(['history', '历史'])
  if (!unavailable) tabs.push(['danger', '运维'])
  const tab = tabs.find(([id]) => id === (visibleTab || initialTab))?.[0] || 'overview'
  const open = (tab: NodeTab) => router.setParams({ tab })
  useEffect(() => {
    if (router.params.has('nodeAction')) router.setParams({ nodeAction: undefined }, { replace: true })
  }, [router.params])
  const path = '/nodes/' + ident(node.id)
  const [target, setTarget] = useState<number>()
  const [pending, setPending] = useState(false)
  const [busy, setBusy] = useState(false)
  const receipt = useResource((signal) => target !== undefined ? request<RecoveryNode>(path, 'GET', undefined, signal) : Promise.resolve(undefined),
    [target, path], pending ? 1500 : 0)
  const observed = receipt.data?.id === node.id ? receipt.data : node
  const applied = target !== undefined && Math.max(node.appliedRevision, observed.appliedRevision) >= target
  const applyError = target !== undefined && observed.attemptedRevision === target ? observed.applyError : ''
  useEffect(() => {
    if (!pending) return
    if (applied || applyError) { setPending(false); saved(); return }
    const timer = window.setTimeout(() => setPending(false), 60000)
    return () => window.clearTimeout(timer)
  }, [pending, target, applied, applyError])
  const
    [previewMode, setPreviewMode] = useState<'none' | 'diff' | 'applied' | 'full' | 'effective'>('diff'),
    [publishOpen, setPublishOpen] = useState(false),
    [rollback, setRollback] = useState<number>()
  const [configSearch, setConfigSearch] = useState('')
  const [retire, setRetire] = useState<ExitMode>(),
    [reapply, setReapply] = useState(initialAction === 'reapply')
  const recovering = !!node.recovery && node.recovery.state !== 'complete'
  const retired = node.status === 'retired'
  const [rejoin, setRejoin] = useState(false),
    [join, setJoin] = useState<Join>()
  const publication = usePublication(tab === 'publish', node.id)
  const plan = publication.data?.find((item) => item.nodeId === node.id)
  const history = useResource(
    (signal) =>
      tab === 'history' ? request<{ revision: number; createdAt: string; status: string }[]>(
        '/nodes/' + ident(node.id) + '/revisions',
        'GET',
        undefined,
        signal,
      ) : Promise.resolve(undefined),
    [node.id, node.desiredRevision, tab],
  )
  const upgrades = useResource((signal) => tab === 'history' ?
    request<{ attempt: string; from?: string; target: string; status: string; error?: string; startedAt?: string; updatedAt: string }[]>(
      path + '/upgrades', 'GET', undefined, signal) : Promise.resolve(undefined),
  [path, tab, node.upgradeAttempt, node.upgradeStatus])
  const showPreview = tab === 'publish' && previewMode !== 'none' && !!plan
  const config = useResource(
    (signal) =>
      showPreview
        ? request<ConfigPreview>(
            '/nodes/' + ident(node.id) + '/preview',
            'GET',
            undefined,
            signal,
          )
        : Promise.resolve(null),
    [node.id, node.appliedRevision, node.desiredRevision, showPreview, plan?.action],
  )
  const reload = () => {
    saved()
    history.reload()
    upgrades.reload()
    config.reload()
    publication.reload()
  }
  const appliedProcesses = config.data?.appliedConfig?.match(/^worker_processes (\S+);$/m)?.[1]
  const draftProcesses = config.data?.config.match(/^worker_processes (\S+);$/m)?.[1]
  async function submit(action: 'rollback' | 'reapply', payload: object = {}) {
    setBusy(true)
    try {
      const result = await request<{ revision?: number; revisions?: Record<string, number> }>(path + '/' + action, 'POST', payload)
      const revision = result.revision || result.revisions?.[node.id]
      if (revision) { setTarget(revision); setPending(true) }
      reload()
    } finally {
      setBusy(false)
    }
  }
  const content = <>
      {target !== undefined && (
        <Panel title={'配置发布 · ' + rev(target)}>
          <TaskProgress steps={['已下发', '校验与重载', '已生效']} current={applied ? 3 : 1}
            error={applyError} waiting={applied || applyError ? undefined : pending ? '等待机器回报' : '仍在后台处理'}
            retry={!applied && !pending ? () => { receipt.reload(); setPending(true) } : undefined} />
        </Panel>
      )}
      {tab === 'overview' && (
        <>
          {traffic && <>
            <Panel title="响应流量明细" tools={<LinkButton onClick={() => router.setParams({ view: undefined })}>返回机器概览</LinkButton>}>
              <Segments items={reportWindows} value={range} onChange={(range) => router.setParams({ range })} />
            </Panel>
            <TrafficDetail node={node} minutes={reportMinutes[range]} />
          </>}
          <Panel title="机器详情" tools={
            <>
              {(hasUpgradePlatform(node) || dockerWorker(node)) && !recovering && !retired && !node.detachPending && (
                <Button size="small" onClick={upgrade}>
                  {dockerWorker(node) ? '镜像升级命令' : upgradeActive(node) ? '查看程序升级' : '接入程序版本'}
                </Button>
              )}
              {!unavailable && node.os === 'linux' && <Button size="small" onClick={nginxUpgrade}>
                {nginxUpgradeActive(node) ? '查看 Nginx 升级' : '升级 Nginx'}
              </Button>}
            </>
          }>
            <Details
              items={[
                ['机器 ID', <span className="actions"><code>{node.id}</code><Copy value={node.id} /></span>],
                ['机器 / 地址', <span className="actions">{[node.hostname, node.address].filter(Boolean).join(' · ') || '—'}{node.address && <Copy value={node.address} />}</span>],
                ['平台', [node.os, node.arch].filter(Boolean).join(' / ') || '—'],
                ['最近心跳', time(node.lastSeen)],
                ...(retired ? [['退出时间', time(node.retiredAt)] as [string, string]] : []),
                [
                  '接入程序 / Nginx',
                  [node.version, node.nginxVersion].filter(Boolean).join(' / ') || '—',
                ],
                [
                  '接入能力',
                  node.capabilities?.length
                    ? node.capabilities
                        .map(
                          (c) =>
                            ({
                              docker: 'Docker 部署',
                              static: '静态目录',
                              sse: 'SSE',
                              http2: 'HTTP/2',
                              'stream-tcp': 'TCP 转发',
                              'stream-udp': 'UDP 转发',
                              'nginx-upgrade': 'Nginx 升级',
                              'acme-http01': 'HTTP-01 签发',
                              'revision-high-water': '持久化修订水位',
                              ipv6: 'IPv4/IPv6 双栈',
                              'site-body-size': '站点请求体上限',
                              'runtime-limits': 'Nginx 并发配置',
                              'route-tuning': '路由匹配与上游 Host',
                              'log-follow': '增量日志跟随',
                              'upstream-keepalive': '上游连接复用',
                              'site-http-policy': 'HTTP 安全与缓存策略',
                              'site-ip-access': 'IP 黑白名单',
                              'site-ip-realip': '受信代理来源 IP',
                            })[c] || c,
                        )
                        .join('、')
                    : '尚未上报，使用新功能前请升级机器',
                ],
                ['Nginx 配置 · 已发布 / 已生效', <Revisions node={node} />],
                ['最后尝试', rev(node.attemptedRevision)],
                [
                  '绑定服务',
                  sites.some((s) => s.nodeIds?.includes(node.id)) ? <div className="actions">{sites
                    .filter((s) => s.nodeIds?.includes(node.id))
                    .map((s) => <a key={s.id} className="link-button" href={routeURL('services/detail', { id: s.id, from: location.hash })}>{s.name}</a>)}</div> : '—',
                ],
              ]}
            />
          </Panel>
          <DetailTrends id={node.id} range={range} machine />
          {(node.status === 'pending' || node.status === 'offline') && <Panel title="接入向导">
            <p>① 命名完成　② 复制命令　③ 等待上线</p>
            <Button type="primary" onClick={() => setRejoin(true)}>生成接入命令</Button>
          </Panel>}
          <Panel title="最近指标">
            <Details
              items={[
                ['采样时间', time(node.metrics?.time)],
                ['日志采集', node.metrics?.logLagSeconds == null && !node.metrics?.logPendingBytes && !node.metrics?.logSkippedBytes
                  ? '未报告积压' : '积压 ' + bytes(node.metrics?.logPendingBytes || 0) + ' · 等待 ' + (node.metrics?.logLagSeconds || 0) +
                    ' 秒 · 本次跳过 ' + bytes(node.metrics?.logSkippedBytes || 0)],
                [
                  'CPU / 内存',
                  node.metrics
                    ? fmt(node.metrics.cpuPercent, 1) +
                      '% / ' +
                      fmt(node.metrics.memoryPercent, 1) +
                      '%'
                    : '—',
                ],
                ['活跃连接', fmt(node.metrics?.connections)],
                ['请求 / 秒', node.status === 'online' ? fmt(node.requestsPerSecond, 2) : '—'],
              ]}
            />
            {!retired && (
              <div className="actions gap-top">
                <a className="link-button" href={routeURL('logs', { node: node.id, minutes: router.params.has('range') ? reportMinutes[range] : undefined })}>
                  查看机器日志
                </a>
                <a className="link-button" href={'#nodes?tab=migrations&source=' + ident(node.id)}>
                  从此机器迁移
                </a>
              </div>
            )}
          </Panel>
        </>
      )}

      {tab === 'publish' && !retired && (
        <Panel
          title="配置校验与发布"
          tools={<>
            <Refresh click={reload} loading={publication.loading} />
            {plan && canPublish(plan) && !publication.error && <Button type="primary" disabled={busy || pending} onClick={() => setPublishOpen(true)}>
              {publicationAction(plan)}
            </Button>}
          </>}
        >
          <ErrorBox error={publication.error} />
          {plan && <div className="note publication-note">
            <PublicationState plan={plan} />
            <PublicationChanges plan={plan} />
            {plan.action === 'sync' && <p>机器尚未回报目标 {rev(plan.desiredRevision)} 生效。请求同步会继续下发现有目标。</p>}
            {plan.action === 'retry' && <p>重试会用目标 {rev(plan.desiredRevision)} 的配置生成新的版本。</p>}
            {plan.nodeStatus !== 'online' && <p>{plan.action === 'sync' || canPublish(plan) ? '机器连接后才会接收目标配置。' : '当前显示最近一次回报。'}</p>}
          </div>}
          <div className="actions">
            <Segments
              value={previewMode}
              onChange={setPreviewMode}
              items={[
                ['diff', '草稿与已发布'],
                ['applied', '已发布与机器回报'],
                ['full', '完整草稿'],
                ['effective', '生效配置'],
                ['none', '收起预览'],
              ]}
            />
            <span className="hint push-right">
              已发布 {rev(plan?.desiredRevision ?? node.desiredRevision)} · 最近生效 {rev(plan?.appliedRevision ?? node.appliedRevision)}
            </span>
          </div>
          {node.os === 'linux' && !node.detachPending && (
            <div className="actions gap-top">
              <span className="hint">
                Nginx 工作进程 · 已生效 <code>{appliedProcesses || '—'}</code> · 待发布 <code>{draftProcesses || '—'}</code>
              </span>
              <a className="link-button" href={routeURL('alerts', { tab: 'settings', section: 'runtime', from: location.hash })}>编辑运行策略</a>
            </div>
          )}
          {previewMode !== 'none' && (
            <>
              <ErrorBox error={config.error} />
              {publication.loading || (config.loading && !config.data) ? (
                <p className="hint gap-top">正在生成配置预览…</p>
              ) : config.data ? (
                previewMode === 'effective' ? <>
                  <input className="compact-select gap-top" type="search" aria-label="搜索生效配置" placeholder="查找包含关键词的配置行"
                    value={configSearch} onChange={(event) => setConfigSearch(event.target.value)} />
                  <pre className="gap-top">{(config.data.appliedConfig || '').split('\n').filter((line) => !configSearch || line.includes(configSearch)).join('\n') || '无匹配配置'}</pre>
                </> : previewMode === 'full' ? <pre className="gap-top">{config.data.config}</pre>
                  : <DiffView preview={config.data} applied={previewMode === 'applied'}
                    empty={previewMode === 'applied' ? undefined : 'Nginx 文本一致。证书内容或服务信息的变更见上方。'} />
              ) : null}
            </>
          )}
        </Panel>
      )}
      {publishOpen && <PublishDialog title={node.name + ' · 机器配置'} nodeIds={[node.id]} publication={publication} close={() => setPublishOpen(false)}
        saved={(revisions) => {
          setTarget(revisions[node.id]); setPending(true); reload()
        }} />}

      {tab === 'logs' && <Logs scope={{ kind: 'node', id: node.id }} />}
      {tab === 'tasks' && <NodeTasks node={node} retry={reload} openPublish={() => open('publish')} upgrade={upgrade} nginxUpgrade={nginxUpgrade} />}
      {tab === 'history' && <Panel title="接入程序升级历史" flush tools={<Refresh click={upgrades.reload} loading={upgrades.loading} />}>
        <ErrorBox error={upgrades.error} />
        <Grid rows={upgrades.data} rowKey={(row) => row.attempt} loading={upgrades.loading} empty="尚无升级记录" columns={[
          { title: '版本', cell: (row) => <code>{row.from || '—'} → {row.target}</code> },
          { title: '开始时间', cell: (row) => time(row.startedAt) },
          { title: '最近更新', cell: (row) => time(row.updatedAt) },
          { title: '状态', cell: (row) => <Chip tone={row.status === 'failed' ? 'bad'
            : row.status === 'applied' || row.status === 'current' ? 'good' : row.status === 'superseded' ? 'neutral' : 'blue'}>
              {({ failed: '失败', applied: '已升级', current: '已运行目标版本', superseded: '已被新任务替代',
                pending: '已下发', downloading: '下载中', staged: '等待切换' } as Record<string, string>)[row.status] || '等待回报'}
          </Chip> },
          { title: '失败原因', cell: (row) => row.error || '—' },
        ]} />
      </Panel>}
      {tab === 'history' && (
        <Panel
          title="配置版本历史"
          tools={<Refresh click={history.reload} loading={history.loading} />}
          flush
        >
          <ErrorBox error={history.error} />
          <Grid
            rows={history.data}
            loading={history.loading}
            rowKey={(r) => String(r.revision)}
            columns={[
              { title: '版本', cell: (r) => <span className="mono">{rev(r.revision)}</span> },
              { title: '创建时间', cell: (r) => time(r.createdAt) },
              {
                title: '状态',
                cell: (r) => (
                  <Chip
                    tone={
                      r.status === 'applied'
                        ? 'good'
                        : r.status === 'failed'
                          ? 'bad'
                          : r.status === 'pending'
                            ? 'warn'
                            : 'neutral'
                    }
                  >
                    {({ applied: '已生效', historical: '历史版本', failed: '失败', pending: '待生效' })[
                      r.status
                    ] || r.status}
                  </Chip>
                ),
              },
              {
                title: '操作',
                cell: (r) =>
                  unavailable || recovering ? (
                    '—'
                  ) : (
                    <LinkButton onClick={() => setRollback(r.revision)}>回退至此版</LinkButton>
                  ),
              },
            ]}
          />
        </Panel>
      )}

      {tab === 'danger' && !retired && (
        <>
          <Panel title="重应用与重新接入">
            <div className="stack">
              <p className="hint">
                如果目标机手工改动过本地 Nginx 配置，或需在新目录/新机器接管该节点身份，可使用以下运维操作。
              </p>
              <div className="actions">
                <Button disabled={recovering || !node.desiredRevision} onClick={() => setReapply(true)}>
                  强制重应用已发布配置
                </Button>
                <Button onClick={() => setRejoin(true)}>重新生成接入命令</Button>
              </div>
            </div>
          </Panel>
          <Panel title="退出管理">
            <div className="stack">
              <div>
                <Button disabled={node.detachPending || !node.os} onClick={() => setRetire('detach')}>解除管理</Button>
                <p className="hint">保留现有 Nginx 服务，可从原安装目录重新接入。</p>
              </div>
              <div>
                <Button disabled={node.detachPending} status="danger" onClick={() => setRetire('remove')}>彻底移除</Button>
                <p className="hint">先排空业务，再停止托管 Nginx、卸载程序并移除接入权限。</p>
              </div>
            </div>
          </Panel>
        </>
      )}
      {reapply && !unavailable && !recovering && (
        <FormDialog
          title="强制重应用已发布配置"
          ok="下发重应用版本"
          close={() => setReapply(false)}
          submit={async () => {
            await submit('reapply', { expectedRevision: node.desiredRevision })
            setReapply(false)
          }}
        >
          <p>
            将已发布版本 {rev(node.desiredRevision)} 的内容重新下发到 {node.name}。机器
            会生成配置，运行 nginx -t 并重载。以生效回执确认结果。
          </p>
        </FormDialog>
      )}
      {retire && !retired && (
        <RetirementDialog
          node={node}
          mode={retire}
          close={() => setRetire(undefined)}
          saved={() => {
            saved()
            close()
          }}
        />
      )}
      {rollback !== undefined && !unavailable && !recovering && (
        <FormDialog
          title={'回退至 ' + rev(rollback)}
          ok="创建回退版本"
          close={() => setRollback(undefined)}
          submit={async () => {
            await submit('rollback', { revision: rollback })
            setRollback(undefined)
          }}
        >
          <p>使用此版快照内容重新发布到 {node.name}。</p>
        </FormDialog>
      )}
      {rejoin && !unavailable && (
        <FormDialog
          title="重新生成接入命令"
          close={() => setRejoin(false)}
          ok="生成命令"
          submit={async () => {
            setJoin(await request('/nodes/' + ident(node.id) + '/rejoin', 'POST', {}))
            setRejoin(false)
          }}
        >
          <p>之前尚未使用的接入令牌将失效。新机器使用命令接入后将接管此节点身份。</p>
        </FormDialog>
      )}
      {join && <JoinCommands info={join} node={node} close={() => setJoin(undefined)} regenerate={async () =>
        setJoin(await request('/nodes/' + ident(node.id) + '/rejoin', 'POST', {}))} />}
    </>
  return <div className="node-detail">
    <DetailLayout title={node.name} section="机器管理" from={router.params.get('from')} fallback="#nodes"
      actions={<><NodeStatus node={node} />{!unavailable && tab !== 'publish' && node.desiredRevision !== node.appliedRevision &&
        <Button type="primary" onClick={() => open('publish')}>查看待生效</Button>}</>}
      tabs={<>
        <dl className="node-identity">
          {node.address && <div><dt>IP</dt><dd className="node-ip">{node.address}</dd></div>}
          {node.hostname && <div><dt>主机名</dt><dd>{node.hostname}</dd></div>}
          {(node.os || node.arch) && <div><dt>平台</dt><dd>{[node.os, node.arch].filter(Boolean).join('/')}</dd></div>}
          {node.version && <div><dt>接入程序</dt><dd>{node.version} · {dockerWorker(node) ? 'Docker' : '二进制'}</dd></div>}
          {node.nginxVersion && <div><dt>Nginx</dt><dd>{node.nginxVersion.replace(/^nginx\//i, '')}</dd></div>}
        </dl>
        <PageTabs label="机器详情" value={tab} onChange={open} items={tabs} />
      </>}>
      {content}
    </DetailLayout>
  </div>
}
