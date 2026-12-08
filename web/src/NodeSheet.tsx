import { JoinCommands } from './JoinCommands'
import { useEffect, useState } from 'react'
import { Button } from '@arco-design/web-react'
import { fmt, ident, message, request, time, useResource } from './api'
import { Chip, Details, DiffView, ErrorBox, FormDialog, Grid, LinkButton, Panel, Refresh, Segments, Sheet } from './ui'
import type { Join, Policy, Site } from './models'
import { RecoveryPanel, type RecoveryNode } from './node-recovery'
import { hasUpgradePlatform, upgradeActive, WorkerUpgradeDialog } from './worker-upgrade'
import { NodeStatus, Revisions, rev } from './node-ui'
import { RetirementDialog, type ExitMode } from './node-dialogs'
import { navigate, useHashRoute } from './router'
import { NginxPolicyDialog } from './SystemSettings'
import { PublicationChanges, PublicationState, PublishDialog, publicationAction, usePublication } from './Publishing'

export type NodeTab = 'overview' | 'publish' | 'history' | 'danger'

export function NodeSheet({
  node,
  sites,
  close,
  saved,
  initialTab = 'overview',
  initialAction,
}: {
  node: RecoveryNode
  sites: Site[]
  close: () => void
  saved: () => void
  initialTab?: NodeTab
  initialAction?: 'reapply'
}) {
  const router = useHashRoute()
  const visibleTab = router.params.get('nodeTab')
  const unavailable = node.status === 'retired' || !!node.detachPending
  const tab = (unavailable ? visibleTab === 'history' || initialTab === 'history' ? 'history' : 'overview'
    : visibleTab === 'overview' || visibleTab === 'publish' || visibleTab === 'history' || visibleTab === 'danger' ? visibleTab : initialTab)
  const path = '/nodes/' + ident(node.id)
  const [target, setTarget] = useState<number>()
  const [pending, setPending] = useState(false)
  const [publishError, setPublishError] = useState('')
  const [busy, setBusy] = useState(false)
  const [policy, setPolicy] = useState<Policy>()
  const [loadingPolicy, setLoadingPolicy] = useState(false)
  const receipt = useResource((signal) => target !== undefined ? request<RecoveryNode>(path, 'GET', undefined, signal) : Promise.resolve(undefined),
    [target, path], pending ? 1500 : 0)
  const observed = receipt.data?.id === node.id ? receipt.data : node
  const applied = target !== undefined && Math.max(node.appliedRevision, observed.appliedRevision) >= target
  const applyError = target !== undefined && observed.attemptedRevision === target ? observed.applyError : ''
  useEffect(() => {
    if (!pending) return
    if (applied || applyError) { setPending(false); saved(); return }
    const timer = window.setTimeout(() => setPending(false), 15000)
    return () => window.clearTimeout(timer)
  }, [pending, target, applied, applyError])
  const
    [previewMode, setPreviewMode] = useState<'none' | 'diff' | 'applied' | 'full'>('diff'),
    [publishOpen, setPublishOpen] = useState(false),
    [rollback, setRollback] = useState<number>()
  const [retire, setRetire] = useState<ExitMode>(),
    [reapply, setReapply] = useState(initialAction === 'reapply'),
    [upgrading, setUpgrading] = useState(false)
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
  const config = useResource(
    (signal) =>
      tab === 'publish' && previewMode !== 'none'
        ? request<{ config: string; desiredConfig?: string; appliedConfig?: string }>(
            '/nodes/' + ident(node.id) + '/preview',
            'GET',
            undefined,
            signal,
          )
        : Promise.resolve(null),
    [node.id, node.appliedRevision, node.desiredRevision, tab, previewMode, plan?.token],
  )
  const reload = () => {
    saved()
    history.reload()
    config.reload()
    publication.reload()
  }
  const appliedProcesses = config.data?.appliedConfig?.match(/^worker_processes (\S+);$/m)?.[1]
  const draftProcesses = config.data?.config.match(/^worker_processes (\S+);$/m)?.[1]
  async function editPolicy() {
    setLoadingPolicy(true)
    setPublishError('')
    try {
      setPolicy(await request<Policy>('/log-policy'))
    } catch (error) {
      setPublishError(message(error))
    } finally {
      setLoadingPolicy(false)
    }
  }
  async function submit(action: 'rollback' | 'reapply', payload: object = {}) {
    setBusy(true)
    setPublishError('')
    try {
      const result = await request<{ revision?: number; revisions?: Record<string, number> }>(path + '/' + action, 'POST', payload)
      const revision = result.revision || result.revisions?.[node.id]
      if (revision) { setTarget(revision); setPending(true) }
      reload()
    } finally {
      setBusy(false)
    }
  }
  return (
    <Sheet title={node.name} close={close}>
      <div className="tabs-line">
        <Segments
          value={tab}
          onChange={(nodeTab) => router.setParams({ nodeTab })}
          items={[
            ['overview', '概览与指标'],
            ...(!unavailable ? ([['publish', '配置与发布']] as const) : []),
            ['history', '配置历史'],
            ...(!unavailable ? ([['danger', '运维操作']] as const) : []),
          ]}
        />
      </div>

      {target !== undefined && (
        <div role="status" className={'health-banner ' + (applyError ? 'bad' : applied ? 'good' : 'warn')}>
          {applyError ? <><b>{rev(target)} 校验或重载失败</b><pre>{applyError}</pre></>
            : applied ? <b>✓ {rev(target)} 已生效</b>
            : <b>{pending ? '已下发 ' + rev(target) + '，等待校验与重载…' : rev(target) + ' 仍在后台同步，可稍后查看'}</b>}
        </div>
      )}
      <ErrorBox error={publishError} />
      {tab === 'overview' && (
        <>
          <Panel title="机器详情" tools={
            <>
              <NodeStatus node={node} />
              {hasUpgradePlatform(node) && !recovering && !retired && !node.detachPending && (
                <Button size="small" onClick={() => setUpgrading(true)}>
                  {upgradeActive(node) ? '查看程序升级' : '接入程序版本'}
                </Button>
              )}
            </>
          }>
            <Details
              items={[
                ['节点 ID', <span className="mono">{node.id}</span>],
                ['机器 / 地址', [node.hostname, node.address].filter(Boolean).join(' · ') || '—'],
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
                              static: '静态目录',
                              sse: 'SSE',
                              http2: 'HTTP/2',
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
                  sites
                    .filter((s) => s.nodeIds?.includes(node.id))
                    .map((s) => s.name)
                    .join('、') || '—',
                ],
              ]}
            />
          </Panel>
          <RecoveryPanel node={node} saved={reload} />
          <Panel title="最近指标">
            <Details
              items={[
                ['采样时间', time(node.metrics?.time)],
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
                <a className="link-button" href={'#logs?node=' + ident(node.id)}>
                  查看节点日志
                </a>
                <a className="link-button" href={'#nodes?tab=migrations&source=' + ident(node.id)}>
                  从此机器迁移
                </a>
              </div>
            )}
          </Panel>
        </>
      )}

      {upgrading && (
        <WorkerUpgradeDialog key={node.id} node={node} track={false} saved={reload}
          close={() => setUpgrading(false)}
          manage={() => {
            setUpgrading(false)
            close()
            navigate('nodes', { tab: 'releases' })
          }}
        />
      )}

      {tab === 'publish' && !retired && (
        <Panel
          title="配置校验与发布"
          tools={<>
            <Refresh click={reload} loading={publication.loading} />
            {plan?.token && !publication.error && <Button type="primary" disabled={busy || pending} onClick={() => setPublishOpen(true)}>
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
            {plan.nodeStatus !== 'online' && <p>{plan.token ? '机器连接后才会接收目标配置。' : '当前显示最近一次回报。'}</p>}
          </div>}
          <div className="actions">
            <Segments
              value={previewMode}
              onChange={setPreviewMode}
              items={[
                ['diff', '草稿与已发布'],
                ['applied', '已发布与机器回报'],
                ['full', '完整草稿'],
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
              <Button size="mini" type="text" loading={loadingPolicy} onClick={() => void editPolicy()}>
                编辑运行策略
              </Button>
            </div>
          )}
          {previewMode !== 'none' && (
            <>
              <ErrorBox error={config.error} />
              {config.loading && !config.data ? (
                <p className="hint gap-top">正在生成配置预览…</p>
              ) : config.data ? (
                previewMode === 'full' ? <pre className="gap-top">{config.data.config}</pre>
                  : previewMode === 'applied' ? <DiffView before={config.data.appliedConfig || ''} after={config.data.desiredConfig || ''} />
                  : plan?.action === 'unchanged' || plan?.action === 'sync' || plan?.action === 'retry'
                    ? <p className="note gap-top">{plan.reason || '草稿与已发布目标一致。'}</p>
                    : <DiffView before={config.data.desiredConfig || ''} after={config.data.config}
                      empty="Nginx 文本一致。证书内容或服务信息的变更见上方。" />
              ) : null}
            </>
          )}
        </Panel>
      )}
      {policy && <NginxPolicyDialog initial={policy} close={() => setPolicy(undefined)} saved={reload} />}
      {publishOpen && <PublishDialog title={node.name + ' · 机器配置'} nodeIds={[node.id]} close={() => setPublishOpen(false)}
        saved={(revisions) => {
          setTarget(revisions[node.id]); setPending(true); reload()
        }} />}

      {tab === 'history' && (
        <Panel
          title="配置版本历史"
          tools={<Refresh click={history.reload} loading={history.loading} />}
          flush
        >
          <ErrorBox error={history.error} />
          <Grid
            rows={history.data}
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
      {join && <JoinCommands info={join} defaultOS={node.os} close={() => setJoin(undefined)} />}
    </Sheet>
  )
}
