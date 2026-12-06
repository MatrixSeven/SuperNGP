import { useState } from 'react'
import { Button } from '@arco-design/web-react'
import { ident, request } from './api'
import type { Backend, NodeRow, Upstream } from './models'
import { NodeChecks } from './node-ui'
import { Field, FormDialog, LinkButton } from './ui'

export const algorithms: Record<string, string> = {
  round_robin: '加权轮询',
  least_conn: '最少连接',
  ip_hash: 'IP 哈希',
}
export const nodeName = (nodes: NodeRow[], id: string) => nodes.find((n) => n.id === id)?.name || id
export function scopeLabel(group: Upstream, nodes: NodeRow[]) {
  return group.scope === 'workers'
    ? (group.nodeIds || []).map((id) => nodeName(nodes, id)).join('、') || '未选择 Worker'
    : '全部 Worker 共享'
}
export function usable(group: Upstream, ids: string[]) {
  if (!ids.length) return true
  return ids.every(
    (id) =>
      (group.scope !== 'workers' || group.nodeIds?.includes(id)) &&
      (group.nodeServers?.[id] || group.servers || []).length > 0,
  )
}
const blankBackend = (): Backend => ({ address: '', weight: 1, backup: false })
function Servers({
  title,
  rows,
  change,
}: {
  title: string
  rows: Backend[]
  change: (rows: Backend[]) => void
}) {
  const set = (index: number, patch: Partial<Backend>) =>
    change(rows.map((s, i) => (index === i ? { ...s, ...patch } : s)))
  return (
    <div className="form-block stack">
      <div className="panel-head slim">
        <h3>{title}</h3>
        <Button onClick={() => change([...rows, blankBackend()])}>添加后端</Button>
      </div>
      {rows.map((s, i) => (
        <div className="backend-row" key={i}>
          <Field label="地址与端口">
            <input
              required
              value={s.address}
              placeholder="10.0.0.10:8080"
              onChange={(e) => set(i, { address: e.target.value })}
            />
          </Field>
          <Field label="权重">
            <input
              type="number"
              required
              min={1}
              value={s.weight || 1}
              onChange={(e) => set(i, { weight: Number(e.target.value) })}
            />
          </Field>
          <label className="check">
            <input
              type="checkbox"
              checked={!!s.backup}
              onChange={(e) => set(i, { backup: e.target.checked })}
            />
            备用
          </label>
          <LinkButton onClick={() => change(rows.filter((_, j) => i !== j))}>移除</LinkButton>
        </div>
      ))}
    </div>
  )
}
export default function UpstreamForm({
  initial,
  nodes,
  close,
  saved,
}: {
  initial: Upstream
  nodes: NodeRow[]
  close: () => void
  saved: () => void
}) {
  const [group, set] = useState(initial)
  const scoped = group.scope === 'workers',
    assigned = group.nodeIds || [],
    overrides = group.nodeServers || {}
  const allowed = nodes.filter((n) => !scoped || assigned.includes(n.id))
  const setOverride = (id: string, rows: Backend[] | undefined) => {
    const next = { ...overrides }
    if (rows === undefined) delete next[id]
    else next[id] = rows
    set({ ...group, nodeServers: next })
  }
  return (
    <FormDialog
      wide
      title={group.id ? '编辑上游组' : '创建上游组'}
      close={close}
      submit={async () => {
        if (scoped && !assigned.length) throw Error('请选择此上游组可供哪些 Worker 使用')
        const entries = Object.entries(overrides).filter(([id]) => !scoped || assigned.includes(id))
        if (entries.some(([, servers]) => !servers.length))
          throw Error('节点专用后端不能为空；可移除该节点覆盖以沿用默认后端。')
        if (!group.servers?.length && (!scoped || assigned.some((id) => !overrides[id]?.length)))
          throw Error('请填写默认后端，或为每个允许的 Worker 设置专用后端')
        const payload = {
          ...group,
          scope: scoped ? 'workers' : 'shared',
          nodeIds: scoped ? assigned : [],
          nodeServers: Object.fromEntries(entries),
          servers: group.servers || [],
        }
        await request(
          '/upstreams' + (group.id ? '/' + ident(group.id) : ''),
          group.id ? 'PUT' : 'POST',
          payload,
        )
        saved()
        close()
      }}
    >
      <Field label="上游组名称">
        <input required value={group.name} onChange={(e) => set({ ...group, name: e.target.value })} />
      </Field>
      <Field label="适用范围">
        <select
          value={scoped ? 'workers' : 'shared'}
          onChange={(e) => set({ ...group, scope: e.target.value as 'workers' | 'shared' })}
        >
          <option value="workers">指定 Worker</option>
          <option value="shared">全部 Worker 共享</option>
        </select>
      </Field>
      {scoped && (
        <>
          <h3>允许使用的 Worker</h3>
          <NodeChecks nodes={nodes} value={assigned} change={(v) => set({ ...group, nodeIds: v })} />
        </>
      )}
      <div className="form-grid">
        <Field label="转发协议">
          <select
            value={group.scheme || 'http'}
            onChange={(e) => set({ ...group, scheme: e.target.value })}
          >
            <option>http</option>
            <option>https</option>
          </select>
        </Field>
        <Field label="负载均衡算法">
          <select value={group.algorithm} onChange={(e) => set({ ...group, algorithm: e.target.value })}>
            {Object.entries(algorithms).map(([id, s]) => (
              <option key={id} value={id}>
                {s}
              </option>
            ))}
          </select>
        </Field>
      </div>
      <Servers
        title="默认后端"
        rows={group.servers || []}
        change={(servers) => set({ ...group, servers })}
      />
      <Field
        label="添加 Worker 专用后端"
        hint="该 Worker 将使用自己的后端列表；其余允许的 Worker 继续使用默认后端。"
      >
        <select
          value=""
          onChange={(e) => {
            if (e.target.value) setOverride(e.target.value, [blankBackend()])
          }}
        >
          <option value="">选择需要覆盖的 Worker</option>
          {allowed
            .filter((n) => !(n.id in overrides))
            .map((n) => (
              <option key={n.id} value={n.id}>
                {n.name}
              </option>
            ))}
        </select>
      </Field>
      {Object.entries(overrides)
        .filter(([id]) => !scoped || assigned.includes(id))
        .map(([id, rows]) => (
          <div key={id} className="stack">
            <Servers
              title={nodeName(nodes, id) + ' · 专用后端'}
              rows={rows}
              change={(v) => setOverride(id, v)}
            />
            <LinkButton onClick={() => setOverride(id, undefined)}>
              移除 {nodeName(nodes, id)} 的覆盖
            </LinkButton>
          </div>
        ))}
    </FormDialog>
  )
}
