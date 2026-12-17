import { ago, ident, request, useResource } from './api'
import { Chip, ErrorBox, Grid, LinkButton, Panel, TaskProgress } from './ui'
import { RecoveryPanel, type RecoveryNode } from './node-recovery'
import { routeURL } from './router'
import { nginxUpgradeActive, upgradeActive } from './worker-upgrade'
import { NginxStatus } from './nginx-upgrade'
import { rev } from './node-ui'

type MigrationTask = { id: string; sourceId: string; targetId: string; status: string; createdAt: string; lastError?: string }

export function NodeTasks({ node, retry, openPublish, upgrade, nginxUpgrade }: {
  node: RecoveryNode
  retry: () => void
  openPublish: () => void
  upgrade: () => void
  nginxUpgrade: () => void
}) {
  const migrations = useResource((signal) => request<MigrationTask[]>('/migrations', 'GET', undefined, signal), [], 10000)
  const rows = migrations.data?.filter((m) => (m.sourceId === node.id || m.targetId === node.id) &&
    ['staged', 'verified'].includes(m.status))
  const pending = node.desiredRevision !== node.appliedRevision
  const activeUpgrade = upgradeActive(node)
  const nginxTask = nginxUpgradeActive(node) || node.nginxUpgrade?.status === 'failed'
  const revision = useResource((signal) => pending ? request<{ revision: number; createdAt: string }[]>(
    '/nodes/' + ident(node.id) + '/revisions', 'GET', undefined, signal) : Promise.resolve(undefined),
  [node.id, node.desiredRevision, pending])
  const waiting = node.status === 'offline' ? '等待机器重新在线' : '等待机器校验与重载'
  const upgradeStep = node.upgradeStatus === 'staged' ? 2 : node.upgradeStatus === 'downloading' ? 1 : 0
  const revisionStart = revision.data?.find((row) => row.revision === node.desiredRevision)?.createdAt
  const elapsed = (started?: string) => started ? ago(started).replace(/前$/, '').replace('刚刚', '不足 5 秒') : undefined
  return <>
    {pending && <Panel title={'配置发布 · ' + rev(node.desiredRevision)}
      tools={<LinkButton onClick={openPublish}>{node.applyError ? '查看失败并重试' : '检查生效'}</LinkButton>}>
      <TaskProgress steps={['已下发', '校验与重载', '已生效']} current={1} waiting={node.applyError ? undefined : waiting}
        error={node.applyError} elapsed={elapsed(revisionStart)} />
    </Panel>}
    {(activeUpgrade || node.upgradeError) && <Panel title={'接入程序升级 · ' + (node.expectedVersion || '—')}
      tools={<LinkButton onClick={upgrade}>查看升级任务</LinkButton>}>
      <TaskProgress steps={['等待下载', '下载与校验', '等待新版本心跳', '已升级']} current={upgradeStep}
        elapsed={elapsed(node.upgradeStartedAt)} waiting={node.status === 'offline' ? '等待机器重新在线' : undefined} error={node.upgradeError} />
    </Panel>}
    {nginxTask && <Panel title={'Nginx 升级 · ' + node.nginxUpgrade?.version}
      tools={<LinkButton onClick={nginxUpgrade}>查看 Nginx 升级</LinkButton>}>
      <NginxStatus node={node} />
      <ErrorBox error={node.nginxUpgrade?.error} />
    </Panel>}
    {node.detachPending && <Panel title="解除管理">
      <TaskProgress steps={['已下发', '等待机器确认', '已解除']} current={1} elapsed={elapsed(node.detachRequestedAt)}
        waiting={node.status === 'offline' ? '等待机器重新在线' : '等待机器停止管理连接'} retry={retry} />
    </Panel>}
    {!pending && !activeUpgrade && !node.upgradeError && !nginxTask && !node.detachPending && <Panel title="进行中的机器任务">
      <p className="hint">暂无进行中的发布、升级或解除任务。</p>
    </Panel>}
    <RecoveryPanel node={node} saved={retry} />
    <Panel title="机器迁移" flush>
      <ErrorBox error={migrations.error} />
      <Grid rows={rows} rowKey={(row) => row.id} loading={migrations.loading} empty="暂无进行中的迁移" columns={[
        { title: '阶段', cell: (row) => <Chip tone={row.lastError ? 'bad' : 'blue'}>{row.status === 'verified' ? '等待确认切换' : '等待目标机器验证'}</Chip> },
        { title: '开始时间', cell: (row) => ago(row.createdAt) },
        { title: '失败原因', cell: (row) => row.lastError || '—' },
        { title: '下一步', cell: (row) => <a className="link-button" href={routeURL('nodes', { tab: 'migrations', migration: row.id })}>查看迁移</a> },
      ]} />
    </Panel>
  </>
}
