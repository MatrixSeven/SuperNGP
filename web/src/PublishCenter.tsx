import { useEffect, useState } from 'react'
import type { ReactNode } from 'react'
import { Button } from '@arco-design/web-react'
import { ident, request, useResource } from './api'
import type { ConfigPreview, NodeRow } from './models'
import { NodeStatus, rev } from './node-ui'
import { DiffView, ErrorBox, FloatingBulkBar, Grid, Heading, LinkButton, Panel, Refresh, Sheet, StickyHeader, TaskProgress } from './ui'
import { canPublish, PublicationChanges, PublicationState, publicationAction, PublishDialog, usePublication } from './Publishing'

export default function PublishCenter({ nodes, publication, inspect, publish, tabs }: {
  nodes: NodeRow[]
  publication: ReturnType<typeof usePublication>
  inspect: (id: string) => void
  publish: (ids: string[], title: string) => void
  tabs: ReactNode
}) {
  const [selected, setSelected] = useState<string[]>([])
  const { data, error, loading, reload } = publication
  const plans = data || []
  const publishable = error ? [] : plans.filter(canPublish)
  const checked = publishable.filter((plan) => selected.includes(plan.nodeId)).map((plan) => plan.nodeId)
  return <section className="publish-overview">
    <StickyHeader>
      <Heading title="配置发布">
        <Refresh click={reload} loading={loading} />
        {publishable.length > 0 && <Button type="primary" onClick={() => publish(publishable.map((plan) => plan.nodeId), '发布全部机器配置')}>发布全部变更（{publishable.length}）</Button>}
      </Heading>
      {tabs}
    </StickyHeader>
    <Panel flush>
    <ErrorBox error={error} updatedAt={publication.updatedAt} retry={reload} />
    <div className="panel-toolbar"><span className="hint">按机器处理配置。草稿有变更时生成新的目标版本，机器随后校验并回报生效状态。</span></div>
    <Grid rows={plans} loading={loading} rowKey={(plan) => plan.nodeId} empty="尚无机器发布状态"
      rowSelection={publishable.length ? { selectedRowKeys: checked, onChange: (keys) => setSelected(keys.map(String)),
        checkboxProps: (plan) => ({ disabled: !canPublish(plan), 'aria-label': '选择 ' + plan.nodeName }) } : undefined} columns={[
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
    <FloatingBulkBar count={checked.length} clear={() => setSelected([])}>
      <Button onClick={() => publish(checked, '发布所选机器配置')}>批量发布</Button>
    </FloatingBulkBar>
  </section>
}

function PublicationDiff({ node, revision }: { node: string; revision: number }) {
  const view = useResource((signal) => request<ConfigPreview>(
    '/nodes/' + ident(node) + '/preview', 'GET', undefined, signal,
  ), [node, revision])
  return <>
    <ErrorBox error={view.error} />
    {view.loading && <p className="hint">正在读取配置差异…</p>}
    {view.data && <DiffView preview={view.data} />}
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
      <StickyHeader><div className="actions publish-drawer-actions">
        <a className="link-button" href="#nodes?tab=publish">打开配置发布</a>
        <Refresh click={check} loading={publication.loading} />
        {ids.length > 0 && <Button type="primary" disabled={!!publication.error}
          onClick={() => setConfirm({ title: '发布全部机器配置', ids })}>全部发布（{ids.length}）</Button>}
      </div></StickyHeader>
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
        {expanded === plan.nodeId && <PublicationDiff node={plan.nodeId} revision={plan.desiredRevision} />}
      </Panel>)}
    </div>
    {confirm && <PublishDialog title={confirm.title} nodeIds={confirm.ids} publication={publication} close={() => setConfirm(undefined)}
      saved={(revisions) => { setReceipt((prev) => ({ ...prev, ...revisions })); check() }} />}
  </Sheet>
}
