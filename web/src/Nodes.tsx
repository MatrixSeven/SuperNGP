import { Button } from '@arco-design/web-react'
import { IconPlus } from '@arco-design/web-react/icon'
import { useState } from 'react'
import { request, time, useResource } from './api'
import { ErrorBox, Grid, Heading, LinkButton, Panel, Refresh, Segments } from './ui'
import { HistorySettings } from './node-recovery'
import { JoinCommands } from './JoinCommands'
import { NodeForm, NodeSheet, NodeStatus, Revisions } from './node-ui'
import type { Join, NodeRow, Site } from './models'

export default function Nodes() {
  const [history, setHistory] = useState(false)
  const [view, setView] = useState<'worker' | 'machine'>('worker'),
    [scope, setScope] = useState('active'),
    [search, setSearch] = useState(''),
    [focus, setFocus] = useState(''),
    [edit, setEdit] = useState<NodeRow | null>(),
    [info, setInfo] = useState<Join>()
  const { data, error, loading, reload } = useResource(
    async (s) => {
      const [nodes, sites] = await Promise.all([
        request<NodeRow[]>('/nodes', 'GET', undefined, s),
        request<Site[]>('/services', 'GET', undefined, s),
      ])
      return { nodes, sites }
    },
    [],
    7000,
  )
  const nodes =
    data?.nodes
      .filter((n) => (scope === 'retired') === (n.status === 'retired'))
      .filter((n) =>
        [n.name, n.hostname, n.address, n.id].some((t) =>
          t?.toLowerCase().includes(search.toLowerCase()),
        ),
      ) || []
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
        description="按主机查看受管实例、运行平台和实际生效的配置版本。"
      >
        <Button onClick={() => setHistory(true)}>修订保留策略</Button>
        <Refresh click={reload} loading={loading} />
        <Button type="primary" icon={<IconPlus />} onClick={() => setEdit(null)}>
          登记 Worker
        </Button>
      </Heading>
      <ErrorBox error={error} />
      <Panel
        title="节点清单"
        tools={
          <Segments
            value={view}
            onChange={setView}
            items={[
              ['worker', 'Worker'],
              ['machine', '按机器'],
            ]}
          />
        }
      >
        <div className="toolbar">
          <select
            aria-label="节点使用状态"
            value={scope}
            onChange={(e) => setScope(e.target.value)}
          >
            <option value="active">在用节点</option>
            <option value="retired">退役记录</option>
          </select>
          <input
            aria-label="搜索节点"
            placeholder="搜索名称、主机或地址"
            value={search}
            onChange={(e) => setSearch(e.target.value)}
          />
        </div>
        {view === 'worker' ? (
          <Grid
            rows={nodes}
            rowKey={(n) => n.id}
            empty="尚无匹配的 Worker"
            columns={[
              {
                title: 'Worker / 主机',
                cell: (n) => (
                  <>
                    <LinkButton onClick={() => setFocus(n.id)}>{n.name}</LinkButton>
                    <small className="subline">{n.hostname || n.id}</small>
                  </>
                ),
              },
              { title: '接入状态', cell: (n) => <NodeStatus node={n} /> },
              { title: '节点地址', cell: (n) => n.address || '—' },
              { title: '运行平台', cell: (n) => [n.os, n.arch].filter(Boolean).join(' / ') || '—' },
              { title: '目标 / 生效', cell: (n) => <Revisions node={n} /> },
              { title: '最近心跳', cell: (n) => time(n.lastSeen) },
              {
                title: '操作',
                cell: (n) => (
                  <div className="actions">
                    <LinkButton onClick={() => setFocus(n.id)}>详情</LinkButton>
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
                cell: (g) =>
                  [...new Set(g.map((n) => n.address).filter(Boolean))].join('、') || '—',
              },
              {
                title: '在线 / 总数',
                cell: (g) => g.filter((n) => n.status === 'online').length + ' / ' + g.length,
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
      {history && <HistorySettings close={() => setHistory(false)} />}
      {edit !== undefined && (
        <NodeForm
          node={edit || undefined}
          close={() => setEdit(undefined)}
          saved={reload}
          joined={setInfo}
        />
      )}
      {info && <JoinCommands info={info} close={() => setInfo(undefined)} />}
      {focused && (
        <NodeSheet
          node={focused}
          sites={data?.sites || []}
          saved={reload}
          close={() => setFocus('')}
        />
      )}
    </>
  )
}
