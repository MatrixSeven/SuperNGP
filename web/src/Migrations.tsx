import { useState } from 'react'
import { Button } from '@arco-design/web-react'
import { IconPlus } from '@arco-design/web-react/icon'
import { ident, request, time, useResource } from './api'
import type { NodeRow, Site } from './models'
import {
  Collapsible,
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
import { CheckFields } from './MigrationChecks'
import type { MigrationChecks } from './MigrationChecks'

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
  healthChecks?: MigrationChecks
  probeVersion?: number
}
function currentProof(m: Migration) {
  return m.status === 'verified' && Date.now() - Date.parse(m.verifiedAt) <= 10 * 60 * 1000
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
import { useHashRoute } from './router'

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
  const { params } = useHashRoute()
  const [source, setSource] = useState(
      () =>
        nodes.find((n) => n.id === params.get('source'))?.id ||
        '',
    ),
    [target, setTarget] = useState(''),
    [local, setLocal] = useState(false),
    [checks, setChecks] = useState<MigrationChecks>({})
  const assigned = sites.filter((s) => s.nodeIds?.includes(source))
  return (
    <FormDialog
      title="创建机器迁移"
      close={close}
      ok="下发到目标节点"
      submit={async () => {
        await request('/migrations', 'POST', {
          sourceId: source,
          targetId: target,
          allowLocalUpstreams: local,
          healthChecks: checks,
        })
        saved()
        close()
      }}
    >
      <div className="form-grid">
        <Field label="源机器">
          <select
            required
            value={source}
            onChange={(e) => {
              setSource(e.target.value)
              setChecks({})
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
        <Field label="目标机器">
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
      {assigned.some((s) => s.enabled) && (
        <Collapsible className="form-block" title="健康检查设置">
          <CheckFields sites={assigned.filter((s) => s.enabled)} checks={checks} change={setChecks} />
        </Collapsible>
      )}
      <p className="hint">
        请在服务路由中预设目标机器的静态目录，确认该节点在上游组的适用范围内，并核对其专用后端。
      </p>
      <label className="check">
        <input type="checkbox" checked={local} onChange={(e) => setLocal(e.target.checked)} />
        已核对目标机器的本地上游，可沿用回环地址
      </label>
      <p className="note">先向目标下发配置，待新节点生效后执行验证。业务入口切换需另行确认。</p>
    </FormDialog>
  )
}
function MigrationStepper({ m }: { m: Migration }) {
  const verifiedFresh = currentProof(m)
  const minsLeft =
    m.status === 'verified' && m.verifiedAt
      ? Math.max(0, Math.ceil((Date.parse(m.verifiedAt) + 10 * 60 * 1000 - Date.now()) / 60000))
      : 0
  const isCommitted = m.status === 'committed' || m.status === 'retired'
  const isRetired = m.status === 'retired'
  const isCancelled = m.status === 'cancelled' || m.status === 'canceled'
  const steps = [
    {
      num: 'STEP 1',
      label: '下发目标配置',
      sub: m.targetRevision ? '目标 ' + rev(m.targetRevision) : '等待生成',
      state: isCancelled ? 'bad' : m.status === 'staging' ? 'active' : 'done',
    },
    {
      num: 'STEP 2',
      label: '健康检查验证',
      sub: isCommitted
        ? '已验证通过'
        : verifiedFresh
          ? `通过（约 ${minsLeft} 分钟内有效）`
          : m.status === 'verified'
            ? '验证已过期，需重验'
            : m.lastError
              ? '验证未通过'
              : '等待执行验证',
      state: isCommitted
        ? 'done'
        : m.lastError || (m.status === 'verified' && !verifiedFresh)
          ? 'bad'
          : verifiedFresh
            ? 'done'
            : m.status === 'staged'
              ? 'active'
              : '',
    },
    {
      num: 'STEP 3',
      label: '确认切换分配',
      sub: isCommitted ? '服务已归属新节点' : verifiedFresh ? '可执行切换' : '验证通过后解锁',
      state: isCommitted ? 'done' : verifiedFresh ? 'active' : '',
    },
    {
      num: 'STEP 4',
      label: '排空并清理旧节点',
      sub: isRetired ? '旧节点已退出' : m.status === 'committed' ? '切流完成后移除' : '等待切换',
      state: isRetired ? 'done' : m.status === 'committed' ? 'active' : '',
    },
  ]
  return (
    <div className="stepper" aria-label="迁移步骤进度">
      {steps.map((s) => (
        <div key={s.num} className={'step-item ' + s.state}>
          <span className="step-num">{s.num}</span>
          <span className="step-label">{s.label}</span>
          <span className="step-sub">{s.sub}</span>
        </div>
      ))}
    </div>
  )
}

export default function Migrations({ embedded = false }: { embedded?: boolean }) {
  const { params, setParams } = useHashRoute()
  const create = params.get('create') === '1' || params.has('source')
  const setCreate = (open: boolean) => setParams(open ? { tab: 'migrations', create: '1' } : { create: undefined, source: undefined })
  const
    [focus, setFocus] = useState(params.get('migration') || ''),
    [editChecks, setEditChecks] = useState<{ version: number; checks: MigrationChecks }>(),
    [action, setAction] = useState<'verify' | 'commit' | 'cancel' | 'retire'>()
  const siteCatalog = useResource((signal) => request<Site[]>('/services?view=summary', 'GET', undefined, signal), [])
  const { data, error, loading, reload: reloadLive } = useResource(
    async (s) => {
      const [rows, nodes] = await Promise.all([
        request<Migration[]>('/migrations', 'GET', undefined, s),
        request<NodeRow[]>('/nodes?view=summary', 'GET', undefined, s),
      ])
      return { rows, nodes }
    },
    [],
    8000,
  )
  const reload = () => {
    reloadLive()
    siteCatalog.reload()
  }
  const active = data?.rows.find((m) => m.id === focus),
    movingSites = (siteCatalog.data || []).filter((s) => s.enabled && active?.siteIds?.includes(s.id)),
    nodeName = (id: string) => data?.nodes.find((n) => n.id === id)?.name || id
  const done = (m: Migration) => ['committed', 'retired', 'canceled', 'cancelled'].includes(m.status)
  const state = (m: Migration) => (
    <Chip tone={done(m) || currentProof(m) ? 'good' : m.lastError ? 'bad' : 'warn'}>
      {m.status === 'verified' && !currentProof(m)
        ? '验证已过期'
        : m.status === 'staged' && m.lastError
          ? '验证失败'
          : phases[m.status] || m.status}
    </Chip>
  )
  return (
    <>
      {!embedded && (
        <Heading title="机器迁移" description="复制源节点的受管配置，验证目标机器后转移服务分配。">
          <Refresh click={reload} loading={loading} />
          <Button type="primary" icon={<IconPlus />} onClick={() => setCreate(true)}>
            创建迁移
          </Button>
        </Heading>
      )}
      <ErrorBox error={error || siteCatalog.error} />
      <Panel
        title="迁移记录"
        tools={
          embedded ? (
            <>
              <Refresh click={reload} loading={loading} />
              <Button type="primary" size="small" icon={<IconPlus />} onClick={() => setCreate(true)}>
                创建迁移
              </Button>
            </>
          ) : undefined
        }
        flush
      >
        <Grid
          rows={data?.rows}
          loading={loading}
          rowKey={(m) => m.id}
          empty="暂无机器迁移"
          columns={[
            { title: '源机器', cell: (m) => nodeName(m.sourceId) },
            { title: '目标机器', cell: (m) => nodeName(m.targetId) },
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
          sites={siteCatalog.data || []}
          close={() => setCreate(false)}
          saved={reload}
        />
      )}
      {active && (
        <Sheet title="迁移详情" close={() => setFocus('')}>
          <MigrationStepper m={active} />
          <Panel title="迁移范围" tools={state(active)}>
            <Details
              items={[
                ['源节点', nodeName(active.sourceId)],
                ['目标节点', nodeName(active.targetId)],
                [
                  '涉及服务',
                  active.siteIds
                    ?.map((id) => siteCatalog.data?.find((s) => s.id === id)?.name || id)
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
          <Panel
            title="健康检查"
            tools={
              !done(active) && (
                <Button
                  onClick={() =>
                    setEditChecks({
                      version: active.probeVersion || 0,
                      checks: active.healthChecks || {},
                    })
                  }
                >
                  编辑检查规则
                </Button>
              )
            }
          >
            <Details
              items={(active.siteIds || []).map((id) => {
                const rule = active.healthChecks?.[id],
                  site = siteCatalog.data?.find((s) => s.id === id)
                return [
                  site?.name || id,
                  rule
                    ? rule.method + ' ' + rule.path + ' · HTTP ' + rule.expectedStatus
                    : site && !site.enabled
                      ? '已停用，未发布'
                      : '逐路由 HEAD · HTTP 200–399',
                ]
              })}
            />
          </Panel>
          {editChecks && (
            <FormDialog
              title="编辑迁移健康检查"
              ok="保存并重新等待验证"
              close={() => setEditChecks(undefined)}
              submit={async () => {
                try {
                  await request('/migrations/' + ident(active.id) + '/health-checks', 'PUT', {
                    healthChecks: editChecks.checks,
                    probeVersion: editChecks.version,
                  })
                  setEditChecks(undefined)
                } finally {
                  reload()
                }
              }}
            >
              <p className="note">保存后需重新验证目标节点，才能切换服务分配。</p>
              <CheckFields
                sites={movingSites}
                checks={editChecks.checks}
                change={(checks) => setEditChecks({ ...editChecks, checks })}
              />
            </FormDialog>
          )}
          {active.probes?.length ? (
            <Panel title="目标验证记录">
              <pre>{active.probes.join('\n')}</pre>
            </Panel>
          ) : null}
          {active.status === 'committed' && (
            <Panel title="旧节点排空">
              <p className="hint">
                确认DNS 或外部负载均衡已切换，且原节点连接已排空，再移除旧节点上的服务。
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
                <Button disabled={!currentProof(active)} onClick={() => setAction('commit')}>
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
                try {
                  await request('/migrations/' + ident(active.id) + '/' + action, 'POST', {})
                  setAction(undefined)
                } finally {
                  reload()
                }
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
