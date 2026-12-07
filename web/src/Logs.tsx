import { useState } from 'react'
import { Button } from '@arco-design/web-react'
import { IconSettings } from '@arco-design/web-react/icon'
import { fmt, ident, request, time, useResource } from './api'
import { bytes } from './models'
import { useLogRows } from './log-follow'
import type { LogRow, NodeRow, Policy, Site } from './models'
import {
  Chip,
  Details,
  ErrorBox,
  Field,
  FormDialog,
  Grid,
  Heading,
  LinkButton,
  Panel,
  Refresh,
  Sheet,
} from './ui'

function LogPolicy({ initial, close, saved }: { initial: Policy; close: () => void; saved: () => void }) {
  const [draft, set] = useState(() => ({
    ...initial,
    workerProcesses: initial.workerProcesses || '1',
    workerConnections: initial.workerConnections || 1024,
  }))
  return (
    <FormDialog
      title="节点运行与日志策略"
      close={close}
      submit={async () => {
        if (draft.workerProcesses !== 'auto' && Number(draft.workerProcesses) > 256)
          throw Error('工作进程数应为 auto 或 1–256。')
        await request('/log-policy', 'PUT', draft)
        saved()
        close()
      }}
    >
      <p className="hint">策略随下一次配置发布下发到所选 Worker。</p>
      <div className="form-grid">
        <Field label="Nginx 工作进程数" hint="Linux 可填 auto 或 1–256；Windows 固定为 1。">
          <input
            required
            pattern="auto|[1-9][0-9]{0,2}"
            value={draft.workerProcesses}
            onChange={(e) => set({ ...draft, workerProcesses: e.target.value })}
          />
        </Field>
        <Field label="每进程连接数" hint="64–65535，含上游连接；实际容量受系统文件描述符上限约束。">
          <input
            required
            type="number"
            min={64}
            max={65535}
            value={draft.workerConnections || ''}
            onChange={(e) => set({ ...draft, workerConnections: Number(e.target.value) })}
          />
        </Field>
      </div>
      <label className="check">
        <input
          type="checkbox"
          checked={draft.enabled}
          onChange={(e) => set({ ...draft, enabled: e.target.checked })}
        />
        启用访问日志
      </label>
      <div className="form-grid">
        <Field label="单文件上限（MiB）">
          <input
            type="number"
            required
            min={1}
            max={4096}
            value={draft.maxMegabytes}
            onChange={(e) => set({ ...draft, maxMegabytes: Number(e.target.value) })}
          />
        </Field>
        <Field label="保留文件数">
          <input
            type="number"
            required
            min={1}
            max={100}
            value={draft.keepFiles}
            onChange={(e) => set({ ...draft, keepFiles: Number(e.target.value) })}
          />
        </Field>
      </div>
      <Field label="Error 日志等级">
        <select
          value={draft.errorLevel || 'warn'}
          onChange={(e) => set({ ...draft, errorLevel: e.target.value })}
        >
          {['debug', 'info', 'notice', 'warn', 'error', 'crit', 'alert', 'emerg'].map((l) => (
            <option key={l}>{l}</option>
          ))}
        </select>
      </Field>
    </FormDialog>
  )
}
export default function Logs() {
  const [nodeId, setNode] = useState(
      () => new URLSearchParams(location.hash.split('?')[1]).get('node') || '',
    ),
    [kind, setKind] = useState('access'),
    [service, setService] = useState(''),
    [range, setRange] = useState(60),
    [limit, setLimit] = useState(100),
    [status, setStatus] = useState(''),
    [search, setSearch] = useState(''),
    [filter, setFilter] = useState(''),
    [tail, setTail] = useState(false),
    [active, setActive] = useState<LogRow>(),
    [policy, setPolicy] = useState(false),
    [machine, setMachine] = useState('')
  const base = useResource(
    async (s) => {
      const [nodes, sites, policy] = await Promise.all([
        request<NodeRow[]>('/nodes', 'GET', undefined, s),
        request<Site[]>('/services', 'GET', undefined, s),
        request<Policy>('/log-policy', 'GET', undefined, s),
      ])
      return { nodes, sites, policy }
    },
    [],
    15000,
  )
  const nodes = base.data?.nodes.filter((n) => n.status !== 'retired') || [],
    machines = Array.from(new Set(nodes.map((n) => n.hostname || n.address || n.name)))
  const filtered = nodes.filter((n) => !machine || (n.hostname || n.address || n.name) === machine),
    node = filtered.find((n) => n.id === nodeId) || filtered.find((n) => n.status === 'online') || filtered[0]
  const supportsFollow = !!node?.capabilities?.includes('log-follow')
  const following = tail && supportsFollow
  const filters = new URLSearchParams({ kind })
  if (service) filters.set('service', service)
  if (status && kind === 'access') filters.set('status', status)
  if (filter) filters.set('search', filter)
  const logs = useLogRows(
    node ? '/nodes/' + ident(node.id) + '/logs' : '',
    filters.toString(),
    range,
    limit,
    node?.status === 'online',
    following,
  )
  const refresh = () => {
    base.reload()
    logs.reload()
  }
  return (
    <>
      <Heading title="日志查询" description="从目标 Worker 读取近期日志，筛选请求并查看完整事件。">
        <Refresh click={refresh} loading={logs.loading} />
        <Button icon={<IconSettings />} disabled={!base.data} onClick={() => setPolicy(true)}>
          运行与日志策略
        </Button>
      </Heading>
      <ErrorBox error={base.error || logs.error} />
      <Panel title="查询条件">
        <div className="filter-grid">
          <Field label="机器">
            <select
              value={machine}
              onChange={(e) => {
                setMachine(e.target.value)
                setNode('')
                setService('')
              }}
            >
              <option value="">全部机器</option>
              {machines.map((m) => (
                <option key={m}>{m}</option>
              ))}
            </select>
          </Field>
          <Field label="Worker">
            <select
              value={node?.id || ''}
              onChange={(e) => {
                setNode(e.target.value)
                setService('')
              }}
            >
              {!filtered.length && <option value="">暂无 Worker</option>}
              {filtered.map((n) => (
                <option key={n.id} value={n.id}>
                  {n.name}
                </option>
              ))}
            </select>
          </Field>
          <Field label="日志类型">
            <select value={kind} onChange={(e) => setKind(e.target.value)}>
              <option value="access">Access 访问</option>
              <option value="error">Error 错误</option>
              <option value="worker">Worker 运行</option>
            </select>
          </Field>
          <Field label="服务">
            <select value={service} onChange={(e) => setService(e.target.value)}>
              <option value="">全部服务</option>
              {base.data?.sites.map((s) => (
                <option key={s.id} value={s.id}>
                  {s.name}
                </option>
              ))}
            </select>
          </Field>
          <Field label="时间范围">
            <select value={range} onChange={(e) => setRange(Number(e.target.value))}>
              {[
                [15, '近 15 分钟'],
                [60, '近 1 小时'],
                [1440, '近 24 小时'],
                [10080, '近 7 天'],
              ].map(([v, l]) => (
                <option value={v} key={v}>
                  {l}
                </option>
              ))}
            </select>
          </Field>
          <Field label="返回上限">
            <select value={limit} onChange={(e) => setLimit(Number(e.target.value))}>
              {[50, 100, 200, 500].map((n) => (
                <option key={n} value={n}>
                  {n} 条
                </option>
              ))}
            </select>
          </Field>
          <Field label="HTTP 状态码">
            <input
              aria-label="HTTP 状态码"
              disabled={kind !== 'access'}
              placeholder="例如 502"
              type="number"
              min={100}
              max={599}
              value={status}
              onChange={(e) => setStatus(e.target.value)}
            />
          </Field>
          <Field label="关键词">
            <div className="input-action">
              <input
                aria-label="日志关键词"
                placeholder="路径、消息…"
                value={search}
                onChange={(e) => setSearch(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === 'Enter') setFilter(search)
                }}
              />
              <Button onClick={() => setFilter(search)}>查询</Button>
            </div>
          </Field>
        </div>
      </Panel>
      <Panel
        title="日志记录"
        tools={
          <label className="check">
            <input
              type="checkbox"
              checked={following}
              disabled={!supportsFollow}
              onChange={(e) => setTail(e.target.checked)}
            />
            实时跟随（仅新增）
          </label>
        }
        flush
      >
        {node?.status === 'online' && !supportsFollow && (
          <p className="note log-follow-note">当前 Worker 支持手动查询。升级后可开启实时跟随。</p>
        )}
        {following && node?.status !== 'online' && (
          <p className="note log-follow-note">实时跟随已暂停，Worker 恢复在线后继续读取。</p>
        )}
        {following && logs.gap && (
          <p className="note log-follow-note" role="status">
            日志轮转或截断导致部分旧记录无法读取，已继续跟随可用记录。
          </p>
        )}
        <Grid
          rows={following ? logs.data?.slice().reverse() : logs.data}
          rowKey={(r) => String(r.rowId)}
          loading={logs.loading && !logs.data}
          empty={
            !node
              ? '先登记并接入 Worker'
              : node.status !== 'online'
                ? 'Worker 尚未在线，无法读取本机日志'
                : '当前条件没有匹配的日志'
          }
          columns={[
            { title: '时间', cell: (r) => time(r.time) },
            {
              title: '类型 / 等级',
              cell: (r) => (
                <Chip>
                  {r.kind} {r.level}
                </Chip>
              ),
            },
            {
              title: '服务 / 主机',
              cell: (r) => r.host || base.data?.sites.find((s) => s.id === r.siteId)?.name || '—',
            },
            {
              title: '请求 / 消息',
              cell: (r) => (
                <span title={r.message || r.path} className="ellipsis">
                  {[r.method, r.path].filter(Boolean).join(' ') || r.message || '—'}
                </span>
              ),
            },
            {
              title: '状态码',
              cell: (r) =>
                r.status ? (
                  <Chip tone={r.status >= 500 ? 'bad' : r.status >= 400 ? 'warn' : 'good'}>{r.status}</Chip>
                ) : (
                  '—'
                ),
            },
            { title: '耗时', cell: (r) => (r.durationMs == null ? '—' : fmt(r.durationMs, 1) + ' ms') },
            { title: '操作', cell: (r) => <LinkButton onClick={() => setActive(r)}>详情</LinkButton> },
          ]}
        />
      </Panel>
      {active && (
        <Sheet title="日志详情" close={() => setActive(undefined)}>
          <Panel>
            <Details
              items={[
                ['记录时间', time(active.time)],
                ['节点', node?.name],
                ['类型', active.kind],
                ['域名', active.host],
                ['路径', active.path],
                ['请求方法', active.method],
                ['请求 ID', active.requestId],
                ['客户端', active.client],
                ['HTTP 状态', active.status],
                ['上游', active.upstream],
                ['配置版本', active.revision],
                ['响应字节', bytes(active.bytes)],
                ['级别', active.level],
                ['耗时（ms）', active.durationMs],
              ]}
            />
          </Panel>
          {active.message && (
            <Panel title="原始消息">
              <pre>{active.message}</pre>
            </Panel>
          )}
        </Sheet>
      )}
      {policy && base.data && (
        <LogPolicy initial={base.data.policy} close={() => setPolicy(false)} saved={base.reload} />
      )}
    </>
  )
}
