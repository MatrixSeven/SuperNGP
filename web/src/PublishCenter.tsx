import { Button } from '@arco-design/web-react'
import type { NodeRow } from './models'
import { NodeStatus, rev } from './node-ui'
import { ErrorBox, Grid, LinkButton, Panel, Refresh } from './ui'
import { PublicationChanges, PublicationState, publicationAction, type usePublication } from './Publishing'

export default function PublishCenter({ nodes, publication, inspect, publish, batch }: {
  nodes: NodeRow[]
  publication: ReturnType<typeof usePublication>
  inspect: (id: string) => void
  publish: (ids: string[], title: string) => void
  batch: () => void
}) {
  const { data, error, loading, reload } = publication
  const plans = data || []
  const count = error ? 0 : plans.filter((plan) => plan.token).length
  return <Panel title="配置发布" flush tools={<>
    <Refresh click={reload} loading={loading} />
    {count > 0 && <Button type="primary" size="small" onClick={batch}>批量发布（{count}）</Button>}
  </>}>
    <ErrorBox error={error} />
    <div className="panel-toolbar"><span className="hint">按机器处理配置。草稿有变更时生成新的目标版本，机器随后校验并回报生效状态。</span></div>
    <Grid rows={plans} rowKey={(plan) => plan.nodeId} empty={loading ? '正在读取发布状态' : '尚无机器发布状态'} columns={[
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
        {!error && plan.token && <Button size="mini" onClick={() => publish([plan.nodeId], plan.nodeName + ' · 机器配置')}>{publicationAction(plan)}</Button>}
      </div> },
    ]} />
  </Panel>
}
