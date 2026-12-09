import { useEffect, useState } from 'react'
import { Button } from '@arco-design/web-react'
import { ident, request, useResource } from './api'
import type { NodeRow } from './models'
import { NodeStatus, rev } from './node-ui'
import { DiffView, ErrorBox, Grid, LinkButton, Panel, Refresh, Sheet, TaskProgress } from './ui'
import { canPublish, PublicationChanges, PublicationState, publicationAction, PublishDialog, usePublication } from './Publishing'

export default function PublishCenter({ nodes, publication, inspect, publish, batch }: {
  nodes: NodeRow[]
  publication: ReturnType<typeof usePublication>
  inspect: (id: string) => void
  publish: (ids: string[], title: string) => void
  batch: () => void
}) {
  const { data, error, loading, reload } = publication
  const plans = data || []
  const count = error ? 0 : plans.filter(canPublish).length
  return <Panel title="配置发布" flush tools={<>
    <Refresh click={reload} loading={loading} />
    {count > 0 && <Button type="primary" size="small" onClick={batch}>批量发布（{count}）</Button>}
  </>}>
    <ErrorBox error={error} updatedAt={publication.updatedAt} retry={reload} />
    <div className="panel-toolbar"><span className="hint">按机器处理配置。草稿有变更时生成新的目标版本，机器随后校验并回报生效状态。</span></div>
    <Grid rows={plans} loading={loading} rowKey={(plan) => plan.nodeId} empty="尚无机器发布状态" columns={[
      { title: '机器', cell: (plan) => {
        const node = nodes.find((item) => item.id === plan.nodeId)
        return <>
          <LinkButton onClick={() => inspect(plan.nodeId)}>{plan.nodeName}</LinkButton>
          {node && <div className="subline"><NodeStatus node={node} /></div>}
        </>
      } },
      { title: '已发布 / 最近生效', cell: (plan) => <span className="mono">{rev(plan.desiredRevision)} / {rev(plan.appliedRevision)}</span> },
      { title: '发布状态', cell: (plan) => <><PublicationState plan={plan} /><PublicationChanges plan={plan} /></> },
      { title: '操作', width: 170, cell: (plan) => <div className="row-actions">
        <LinkButton onClick={() => inspect(plan.nodeId)}>{plan.action === 'publish' ? '查看变更' : '配置详情'}</LinkButton>
        {!error && canPublish(plan) && <Button size="mini" onClick={() => publish([plan.nodeId], plan.nodeName + ' · 机器配置')}>{publicationAction(plan)}</Button>}
      </div> },
    ]} />
  </Panel>
}

function PublicationDiff({ node, token }: { node: string; token?: string }) {
  const view = useResource((signal) => request<{ config: string; desiredConfig?: string }>(
    '/nodes/' + ident(node) + '/preview', 'GET', undefined, signal,
  ), [node, token])
  return <>
    <ErrorBox error={view.error} />
    {view.loading && <p className="hint">正在读取配置差异…</p>}
    {view.data && <DiffView before={view.data.desiredConfig || ''} after={view.data.config} />}
  </>
}

export function GlobalPublishCenter({ close, updated }: { close: () => void; updated: () => void }) {
  const [expanded, setExpanded] = useState('')
  const [confirm, setConfirm] = useState<{ title: string; ids: string[] }>()
  const [receipt, setReceipt] = useState<Record<string, number>>({})
  const [deadline, setDeadline] = useState(0)
  const [expired, setExpired] = useState(false)
  const publication = usePublication()
  const rows = publication.data || []
  const changed = rows.filter((plan) => plan.action !== 'unchanged' || receipt[plan.nodeId] != null)
  const ids = changed.flatMap((plan) => canPublish(plan) ? [plan.nodeId] : [])
  const pending = changed.some((plan) => receipt[plan.nodeId] > plan.appliedRevision && !plan.applyError)
  const reload = publication.reload
  useEffect(() => {
    if (!deadline || !pending) return
    const tick = window.setInterval(reload, 3000)
    const stop = window.setTimeout(() => {
      window.clearInterval(tick)
      setExpired(true)
    }, Math.max(0, deadline - Date.now()))
    return () => { window.clearInterval(tick); window.clearTimeout(stop) }
  }, [deadline, pending, reload])
  function check() {
    reload()
    updated()
    setExpired(false)
    setDeadline(Date.now() + 60000)
  }
  return <Sheet title="待发布变更中心" close={close}>
    <div className="stack">
      <div className="actions">
        <a className="link-button" href="#nodes?tab=publish">打开配置发布</a>
        <Refresh click={check} loading={publication.loading} />
        {ids.length > 0 && <Button type="primary" disabled={!!publication.error}
          onClick={() => setConfirm({ title: '发布全部机器配置', ids })}>全部发布（{ids.length}）</Button>}
      </div>
      <ErrorBox error={publication.error} updatedAt={publication.updatedAt} retry={check} />
      {!changed.length && !publication.error && <p className="hint">{publication.loading ? '正在核对机器配置…' : '全部已同步'}</p>}
      {changed.map((plan) => <Panel key={plan.nodeId} title={plan.nodeName} tools={<PublicationState plan={plan} />}>
        <PublicationChanges plan={plan} />
        {receipt[plan.nodeId] != null && <TaskProgress steps={['已下发', '校验与重载', '已生效']}
          current={plan.appliedRevision >= receipt[plan.nodeId] ? 3 : 1}
          waiting={plan.appliedRevision < receipt[plan.nodeId] && !plan.applyError
            ? plan.nodeStatus === 'online' ? '等待机器回报' : '离线，上线后生效' : undefined}
          error={plan.applyError} />}
        {expired && receipt[plan.nodeId] > plan.appliedRevision && !plan.applyError && <div className="actions">
          <span className="hint">仍在后台处理</span><LinkButton onClick={check}>重新检查</LinkButton>
          <a href={'#nodes/detail?id=' + ident(plan.nodeId) + '&tab=tasks'}>查看机器任务</a>
        </div>}
        <div className="actions">
          <LinkButton onClick={() => setExpanded(expanded === plan.nodeId ? '' : plan.nodeId)}>
            {expanded === plan.nodeId ? '收起差异' : '查看差异'}
          </LinkButton>
          {canPublish(plan) && <Button disabled={!!publication.error}
            onClick={() => setConfirm({ title: '发布 ' + plan.nodeName, ids: [plan.nodeId] })}>
            {publicationAction(plan)}
          </Button>}
        </div>
        {expanded === plan.nodeId && <PublicationDiff node={plan.nodeId} token={plan.token} />}
      </Panel>)}
    </div>
    {confirm && <PublishDialog title={confirm.title} nodeIds={confirm.ids} close={() => setConfirm(undefined)}
      saved={(revisions) => { setReceipt((prev) => ({ ...prev, ...revisions })); check() }} />}
  </Sheet>
}
