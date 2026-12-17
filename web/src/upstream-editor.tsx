import { useState } from 'react'
import { Button, Message } from '@arco-design/web-react'
import { IconPlus } from '@arco-design/web-react/icon'
import { ident, request, useResource } from './api'
import type { Backend, NodeRow, Upstream } from './models'
import { NodeChecks } from './node-ui'
import { OriginTLSFields, UpstreamProbe } from './origin'
import { Collapsible, ErrorBox, Field, FormDialog, KVCode, LinkButton, Segments } from './ui'

export const algorithms: Record<string, string> = {
  round_robin: '加权轮询',
  least_conn: '最少连接',
  ip_hash: 'IP 哈希',
}
export const nodeName = (nodes: NodeRow[], id: string) => nodes.find((n) => n.id === id)?.name || id
export function scopeLabel(group: Upstream, nodes: NodeRow[]) {
  return group.scope === 'workers'
    ? (group.nodeIds || []).map((id) => nodeName(nodes, id)).join('、') || '未选择机器'
    : '全部机器共享'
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
export function backendsFor(group: Upstream, worker: string) {
  return (worker && group.nodeServers?.[worker]) || group.servers || []
}

function normalize(group: Upstream): Upstream {
  const scoped = group.scope === 'workers'
  const nodeIds = scoped ? group.nodeIds || [] : []
  const clean = (rows: Backend[]) => rows.map((row) => ({ ...row, address: row.address.trim() }))
  return {
    ...group,
    name: group.name.trim(),
    scope: scoped ? 'workers' : 'shared',
    nodeIds,
    nodeServers: Object.fromEntries(
      Object.entries(group.nodeServers || {})
        .filter(([id]) => !scoped || nodeIds.includes(id))
        .map(([id, rows]) => [id, clean(rows)]),
    ),
    servers: clean(group.servers || []),
    keepaliveRequests: group.keepalive ? group.keepaliveRequests : undefined,
    keepaliveTimeoutSeconds: group.keepalive ? group.keepaliveTimeoutSeconds : undefined,
  }
}

function UpstreamPreview({ group, nodes }: { group: Upstream; nodes: NodeRow[] }) {
  const [selection, setSelection] = useState(() =>
    group.servers.length ? '' : nodes.find((n) => usable(group, [n.id]))?.id || '',
  )
  const rows = backendsFor(group, selection)
  const canPreview = rows.length > 0 && rows.every((row) => row.address)
  const { data, loading, error } = useResource(
    (signal) =>
      canPreview
        ? request<{ config: string }>(
            '/upstreams/preview',
            'POST',
            { upstream: group, nodeId: selection },
            signal,
          )
        : Promise.resolve(undefined),
    [selection, canPreview],
  )
  return (
    <section className="stack">
      <Field label="预览后端">
        <select value={selection} onChange={(e) => setSelection(e.target.value)}>
          <option value="">默认后端</option>
          {nodes
            .filter((n) => usable(group, [n.id]))
            .map((n) => (
              <option key={n.id} value={n.id}>
                {n.name}
                {group.nodeServers?.[n.id] ? ' · 专用后端' : ' · 默认后端'}
              </option>
            ))}
        </select>
      </Field>
      <small className="hint">预览当前草稿。完整的站点配置在发布前按机器生成。</small>
      <ErrorBox error={error} />
      {!canPreview ? (
        <p className="note">请填写后端地址，或选择已配置专用后端的机器。</p>
      ) : loading ? (
        <p role="status">正在生成 Nginx 配置…</p>
      ) : (
        data && (
          <KVCode label="Nginx upstream" value={data.config}>
            {data.config.split('\n').map((line, index) => {
              const match = line.match(/^(\s*)(\w+)(.*)$/)
              return (
                <span key={index} className="nginx-preview-line">
                  {match ? (
                    <>
                      {match[1]}
                      <strong>{match[2]}</strong>
                      {match[3]}
                    </>
                  ) : (
                    line
                  )}
                </span>
              )
            })}
          </KVCode>
        )
      )}
    </section>
  )
}

function Servers({
  title,
  rows,
  change,
  backupAllowed,
}: {
  title: string
  rows: Backend[]
  change: (rows: Backend[]) => void
  backupAllowed: boolean
}) {
  const set = (index: number, patch: Partial<Backend>) =>
    change(rows.map((s, i) => (index === i ? { ...s, ...patch } : s)))
  return (
    <div className="form-block stack">
      <div className="panel-head slim">
        <h3>{title}</h3>
        <Button size="small" icon={<IconPlus />} onClick={() => change([...rows, blankBackend()])}>
          添加后端
        </Button>
      </div>
      {!rows.length && <small className="hint">当前没有后端地址。</small>}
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
              max={65535}
              value={s.weight || 1}
              onChange={(e) => set(i, { weight: Number(e.target.value) })}
            />
          </Field>
          <label className="check">
            <input
              type="checkbox"
              disabled={!backupAllowed && !s.backup}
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
  const [tab, setTab] = useState<'settings' | 'preview'>('settings')
  const scoped = group.scope === 'workers',
    assigned = group.nodeIds || [],
    overrides = group.nodeServers || {}
  const allowed = nodes.filter((n) => n.status !== 'retired' && !n.detachPending && (!scoped || assigned.includes(n.id)))
  const backupAllowed = group.algorithm !== 'ip_hash'
  const setOverride = (id: string, rows: Backend[] | undefined) => {
    const next = { ...overrides }
    if (rows === undefined) delete next[id]
    else next[id] = rows
    set({ ...group, nodeServers: next })
  }
  return (
    <FormDialog
      drawer
      title={group.id ? '编辑上游组' : '新建上游组'}
      close={close}
      ok="保存配置"
      reset={
        group !== initial
          ? () => {
              set(initial)
              setTab('settings')
            }
          : undefined
      }
      submit={async () => {
        const payload = normalize(group)
        if (!payload.name) throw Error('请填写上游组名称')
        if (scoped && !assigned.length) throw Error('请选择此上游组可供哪些机器使用')
        const entries = Object.entries(payload.nodeServers || {})
        if (entries.some(([, servers]) => !servers.length))
          throw Error('请填写节点专用后端，或移除覆盖以沿用默认后端')
        if (!group.servers?.length && (!scoped || assigned.some((id) => !overrides[id]?.length)))
          throw Error('请填写默认后端，或为每个允许的机器设置专用后端')
        const rows = [...payload.servers, ...entries.flatMap(([, servers]) => servers)]
        if (rows.some((row) => !row.address)) throw Error('请填写每个后端的地址与端口')
        if (!backupAllowed && rows.some((row) => row.backup))
          throw Error('使用 IP 哈希时请取消后端的备用标记')
        await request(
          '/upstreams' + (group.id ? '/' + ident(group.id) : ''),
          group.id ? 'PUT' : 'POST',
          payload,
        )
        saved()
        close()
        Message.success('上游草稿已保存')
      }}
    >
      <Segments
        value={tab}
        onChange={setTab}
        items={[
          ['settings', '配置参数'],
          ['preview', 'Nginx 预览'],
        ]}
      />
      {tab === 'preview' ? (
        <UpstreamPreview group={normalize(group)} nodes={nodes} />
      ) : (
        <>
          <div className="form-grid">
            <Field label="上游组名称">
              <input
                required
                maxLength={128}
                placeholder="例如 app-backends"
                value={group.name}
                onChange={(e) => set({ ...group, name: e.target.value })}
              />
            </Field>
          </div>
          <small className="hint">
            {scoped ? '只有选中的机器可以使用此组。' : '服务可以在任意机器引用此组。'}
          </small>
          <Field label="适用范围">
            <select
              value={scoped ? 'workers' : 'shared'}
              onChange={(e) => set({ ...group, scope: e.target.value as 'workers' | 'shared' })}
            >
              <option value="workers">指定机器</option>
              <option value="shared">全部机器共享</option>
            </select>
          </Field>
          {scoped && (
            <>
              <h3>允许使用的机器</h3>
              <NodeChecks nodes={nodes} value={assigned} change={(v) => set({ ...group, nodeIds: v })} />
            </>
          )}
          <div className="form-grid">
            <Field label="转发协议">
              <select
                value={group.scheme || 'http'}
                onChange={(e) => set({ ...group, scheme: e.target.value,
                  originTls: e.target.value === 'https' ? group.originTls : undefined })}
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
          {!backupAllowed && (
            <small className="hint">IP 哈希下所有后端均作为主用，切换算法前请取消已有备用标记。</small>
          )}
          {group.scheme === 'https' && (
            <OriginTLSFields policy={group.originTls} change={(originTls) => set({ ...group, originTls })} />
          )}
          <Servers
            title="默认后端"
            rows={group.servers || []}
            change={(servers) => set({ ...group, servers })}
            backupAllowed={backupAllowed}
          />
          <Field
            label="添加机器专用后端"
            hint="选中机器后可覆盖整组后端，其余允许的机器继续使用默认后端。"
          >
            <select
              value=""
              onChange={(e) => {
                if (e.target.value) setOverride(e.target.value, [blankBackend()])
              }}
            >
              <option value="">
                {allowed.some((n) => !(n.id in overrides)) ? '选择需要覆盖的机器' : '无可添加的机器'}
              </option>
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
                  backupAllowed={backupAllowed}
                />
                <LinkButton onClick={() => setOverride(id, undefined)}>
                  移除 {nodeName(nodes, id)} 的覆盖
                </LinkButton>
              </div>
            ))}
          {group.id && group === initial ? (
            <UpstreamProbe group={group} nodes={allowed} />
          ) : <small className="hint">保存上游草稿后即可在目标机器测试连接，无需发布。</small>}
          <Collapsible className="form-block upstream-advanced" open={group.keepalive ? true : undefined} title="连接复用（Keepalive）">
            <div className="form-grid upstream-keepalive">
              <Field label="空闲连接数" hint="每个 Nginx 工作进程的缓存上限，留空使用 Nginx 默认行为。">
                <input
                  type="number"
                  min={1}
                  max={4096}
                  placeholder="例如 32"
                  value={group.keepalive || ''}
                  onChange={(e) => set({ ...group, keepalive: Number(e.target.value) })}
                />
              </Field>
              <Field label="每连接请求上限">
                <input
                  type="number"
                  min={1}
                  max={100000}
                  disabled={!group.keepalive}
                  value={group.keepaliveRequests || ''}
                  onChange={(e) => set({ ...group, keepaliveRequests: Number(e.target.value) })}
                />
              </Field>
              <Field label="空闲超时（秒）">
                <input
                  type="number"
                  min={1}
                  max={3600}
                  disabled={!group.keepalive}
                  value={group.keepaliveTimeoutSeconds || ''}
                  onChange={(e) => set({ ...group, keepaliveTimeoutSeconds: Number(e.target.value) })}
                />
              </Field>
            </div>
            <a
              className="link-button"
              href="https://nginx.org/en/docs/http/ngx_http_upstream_module.html#keepalive"
              target="_blank"
              rel="noreferrer"
            >
              查看 Nginx 指令文档
            </a>
          </Collapsible>
        </>
      )}
      <small className="hint">保存草稿后，引用此上游的服务需要重新发布才能生效。</small>
    </FormDialog>
  )
}
