import { Button } from '@arco-design/web-react'
import type { NodeRow, Site } from './models'
import { Revisions } from './node-ui'
import { Grid, LinkButton, Panel } from './ui'

export default function PublishCenter({ nodes, services, inspect, publish }: {
  nodes: NodeRow[]; services: Site[]; inspect: (id: string) => void; publish: () => void
}) {
  return <Panel title="逐机器配置发布与同步状态" flush
    tools={<Button type="primary" size="small" onClick={publish}>批量发布草稿</Button>}>
    <Grid rows={nodes} rowKey={(n) => n.id} empty="尚未接入机器" columns={[
      { title: '目标机器', cell: (n) => <>
        <LinkButton onClick={() => inspect(n.id)}>{n.name}</LinkButton>
        <small className="subline mono">{n.hostname || n.address || n.id}</small>
      </> },
      { title: '承载服务数', cell: (n) => services.filter((s) => s.enabled && s.nodeIds?.includes(n.id)).length + ' 个' },
      { title: '目标 / 已生效版本', cell: (n) => <Revisions node={n} /> },
      { title: '操作', width: 148, cell: (n) => <LinkButton onClick={() => inspect(n.id)}>查看差异与发布</LinkButton> },
    ]} />
  </Panel>
}
