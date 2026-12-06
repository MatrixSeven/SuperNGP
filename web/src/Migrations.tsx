import { useState } from 'react'
import { Button } from '@arco-design/web-react'
import { IconPlus } from '@arco-design/web-react/icon'
import { ident, request, time, useResource } from './api'
import type { NodeRow, Site } from './models'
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
import { rev } from './node-ui'

interface Migration {
  id: string
  sourceId: string
  targetId: string
  status: string
  createdAt: string
  verifiedAt: string
  siteIds: string[]
  targetRevision: number
  sourceRevision: number
  lastError?: string
  probes?: string[]
}
const phases: Record<string, string> = {
  staged: '等待验证',
  staging: '等待目标生效',
  verified: '已验证',
  committed: '已转移，待旧节点排空',
  retired: '旧节点已退出',
  cancelled: '已取消',
  canceled: '已取消',
  failed: '验证失败',
}
function Create({
  nodes,
  sites,
  close,
  saved,
}: {
  nodes: NodeRow[]
  sites: Site[]
  close: () => void
  saved: () => void
}) {
  const [source, setSource] = useState(
      () =>
        nodes.find((n) => n.id === new URLSearchParams(location.hash.split('?')[1]).get('source'))?.id ||
        '',
    ),
    [target, setTarget] = useState(''),
    [local, setLocal] = useState(false)
  const assigned = sites.filter((s) => s.nodeIds?.includes(source))
  return (
    <FormDialog
      title="创建节点迁移"
      close={close}
      ok="下发到目标节点"
      submit={async () => {
        await request('/migrations', 'POST', {
          sourceId: source,
          targetId: target,
          allowLocalUpstreams: local,
        })
        saved()
        close()
      }}
    >
      <div className="form-grid">
        <Field label="源 Worker">
          <select
            required
            value={source}
            onChange={(e) => {
              setSource(e.target.value)
              if (e.target.value === target) setTarget('')
            }}
          >
            <option value="">选择源节点</option>
            {nodes.map((n) => (
              <option key={n.id} value={n.id}>
                {n.name}
              </option>
            ))}
          </select>
        </Field>
        <Field label="目标 Worker">
          <select required value={target} onChange={(e) => setTarget(e.target.value)}>
            <option value="">选择目标节点</option>
            {nodes
              .filter((n) => n.id !== source)
              .map((n) => (
                <option key={n.id} value={n.id}>
                  {n.name}
                </option>
              ))}
          </select>
        </Field>
      </div>
      {!!source && (
        <div className="form-block">
          <h3>将迁移的服务</h3>
          {assigned.length ? (
            assigned.map((s) => (
              <p key={s.id} className="hint">
                {s.name} · {s.domains.join('、')}
              </p>
            ))
          ) : (
            <p className="hint">源节点尚无绑定服务</p>
          )}
        </div>
      )}
      <p className="hint">
        请在服务路由中预设目标 Worker 的静态目录，确认该节点在上游组的适用范围内，并核对其专用后端。
      </p>
      <label className="check">
        <input type="checkbox" checked={local} onChange={(e) => setLocal(e.target.checked)} />
        已核对目标机器的本地上游，可沿用回环地址
      </label>
      <p className="note">先向目标下发配置，待新节点生效后执行验证。业务入口切换需另行确认。</p>
    </FormDialog>
  )
}
export default function Migrations() {
  const [create, setCreate] = useState(() =>
      new URLSearchParams(location.hash.split('?')[1]).has('source'),
    ),
    [focus, setFocus] = useState(''),
    [action, setAction] = useState<'verify' | 'commit' | 'cancel' | 'retire'>()
  const { data, error, loading, reload } = useResource(
    async (s) => {
      const [rows, nodes, sites] = await Promise.all([
        request<Migration[]>('/migrations', 'GET', undefined, s),
        request<NodeRow[]>('/nodes', 'GET', undefined, s),
        request<Site[]>('/services', 'GET', undefined, s),
      ])
      return { rows, nodes, sites }
    },
    [],
    8000,
  )
  const active = data?.rows.find((m) => m.id === focus),
    nodeName = (id: string) => data?.nodes.find((n) => n.id === id)?.name || id
  const done = (m: Migration) => ['committed', 'retired', 'canceled', 'cancelled'].includes(m.status)
  const state = (m: Migration) => (
    <Chip tone={done(m) || m.status === 'verified' ? 'good' : m.lastError ? 'bad' : 'warn'}>
      {phases[m.status] || m.status}
    </Chip>
  )
  return (
    <>
      <Heading title="节点迁移" description="复制源节点的受管配置，验证目标 Worker 后转移服务分配。">
        <Refresh click={reload} loading={loading} />
        <Button type="primary" icon={<IconPlus />} onClick={() => setCreate(true)}>
          创建迁移
        </Button>
      </Heading>
      <ErrorBox error={error} />
      <Panel title="迁移记录" flush>
        <Grid
          rows={data?.rows}
          rowKey={(m) => m.id}
          empty="暂无节点迁移"
          columns={[
            { title: '源 Worker', cell: (m) => nodeName(m.sourceId) },
            { title: '目标 Worker', cell: (m) => nodeName(m.targetId) },
            { title: '状态', cell: state },
            { title: '创建时间', cell: (m) => time(m.createdAt) },
            { title: '失败原因', cell: (m) => m.lastError || '—' },
            {
              title: '操作',
              cell: (m) => <LinkButton onClick={() => setFocus(m.id)}>查看与验证</LinkButton>,
            },
          ]}
        />
      </Panel>
      {create && (
        <Create
          nodes={data?.nodes.filter((n) => n.status !== 'retired') || []}
          sites={data?.sites || []}
          close={() => setCreate(false)}
          saved={reload}
        />
      )}
      {active && (
        <Sheet title="迁移详情" close={() => setFocus('')}>
          <Panel title="迁移范围" tools={state(active)}>
            <Details
              items={[
                ['源节点', nodeName(active.sourceId)],
                ['目标节点', nodeName(active.targetId)],
                [
                  '涉及服务',
                  active.siteIds
                    ?.map((id) => data?.sites.find((s) => s.id === id)?.name || id)
                    .join('、'),
                ],
                ['目标配置版本', rev(active.targetRevision)],
                ['创建时间', time(active.createdAt)],
                ['验证时间', time(active.verifiedAt)],
                ['源配置版本', rev(active.sourceRevision)],
                ['错误', active.lastError || '—'],
              ]}
            />
          </Panel>
          {active.probes?.length ? (
            <Panel title="目标验证记录">
              <pre>{active.probes.join('\n')}</pre>
            </Panel>
          ) : null}
          {active.status === 'committed' && (
            <Panel title="旧节点排空">
              <p className="hint">
                确认业务 DNS 或外部负载均衡已切换，且原节点连接已排空，再移除旧节点上的服务。
              </p>
              <Button className="gap-top" onClick={() => setAction('retire')}>
                从旧节点移除已迁服务
              </Button>
            </Panel>
          )}
          {!done(active) && (
            <Panel title="迁移操作">
              <div className="actions">
                <Button type="primary" onClick={() => setAction('verify')}>
                  验证新节点
                </Button>
                <Button disabled={active.status !== 'verified'} onClick={() => setAction('commit')}>
                  确认切换
                </Button>
                <Button onClick={() => setAction('cancel')}>取消迁移</Button>
              </div>
            </Panel>
          )}
          {action && (
            <FormDialog
              title={
                {
                  verify: '验证目标节点',
                  commit: '确认服务迁移',
                  retire: '移除旧节点上的已迁服务',
                  cancel: '取消迁移',
                }[action]
              }
              close={() => setAction(undefined)}
              ok="确认执行"
              submit={async () => {
                await request('/migrations/' + ident(active.id) + '/' + action, 'POST', {})
                setAction(undefined)
                reload()
              }}
            >
              <p>
                {action === 'verify'
                  ? '检查目标节点生效版本、服务监听及实际响应。'
                  : action === 'commit'
                    ? '更新服务分配。旧节点将持续承接流量，直至完成业务入口切换并确认排空。'
                    : action === 'retire'
                      ? '此操作将重新发布旧节点配置，请确认流量已切换且缓存和连接已排空。'
                      : '取消这次迁移并恢复目标节点的正常发布配置。'}
              </p>
            </FormDialog>
          )}
        </Sheet>
      )}
    </>
  )
}
