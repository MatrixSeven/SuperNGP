import { useState } from 'react'
import { Message } from '@arco-design/web-react'
import { request, useResource } from './api'
import { rev, stateNames } from './node-ui'
import { Chip, ErrorBox, FormDialog, Refresh } from './ui'
import type { Site } from './models'
import './publishing.css'

export interface PublicationPlan {
  nodeId: string
  nodeName: string
  nodeStatus: string
  desiredRevision: number
  appliedRevision: number
  action: 'publish' | 'sync' | 'retry' | 'unchanged' | 'blocked'
  reason?: string
  applyError?: string
  changes?: { siteId: string; name: string; kind: 'added' | 'updated' | 'removed'; details?: string[] }[]
  runtimeChanged?: boolean
}

export function usePublication(active = true, nodeId?: string) {
  const query = nodeId ? '?' + new URLSearchParams({ nodeId }) : ''
  return useResource((signal) => active ? request<PublicationPlan[]>('/publish/status' + query, 'GET', undefined, signal)
    : Promise.resolve([]), [active, nodeId], active ? (nodeId ? 5000 : 15000) : 0)
}

export function sitePublication(plans: PublicationPlan[], site: Site, observedNodeIds = site.nodeIds || []) {
  return plans.filter((plan) => plan.action === 'publish'
    ? plan.changes?.some((change) => change.siteId === site.id)
    : (plan.action === 'sync' || plan.action === 'retry') && observedNodeIds.includes(plan.nodeId))
}

export function canPublish(plan: PublicationPlan) {
  return plan.action === 'publish' || plan.action === 'retry'
}

const actionLabels = { publish: '确认发布', sync: '请求同步', retry: '重试发布' }
const changeLabels = { added: '新增服务', updated: '更新服务', removed: '移除服务' }

export function publicationAction(plan: PublicationPlan) {
  return plan.action === 'blocked' || plan.action === 'unchanged' ? '' : actionLabels[plan.action]
}

export function PublicationState({ plan }: { plan: PublicationPlan }) {
  const state = plan.action === 'blocked' ? { tone: 'bad', label: '发布受阻' } as const
    : plan.action === 'publish' ? { tone: 'warn', label: plan.nodeStatus === 'online' ? '待生效' : '离线待生效' } as const
    : plan.action === 'retry' ? { tone: 'bad', label: '应用失败' } as const
    : plan.action === 'sync' ? { tone: 'blue', label: plan.nodeStatus === 'online' ? '发布中 · 等待机器回报' : '已下发 · 离线待生效' } as const
    : plan.nodeStatus !== 'online' ? { tone: 'neutral', label: plan.reason || '最近回报一致' } as const
    : { tone: 'good', label: plan.reason || '配置一致' } as const
  return <>
    <Chip tone={state.tone}>{state.label}</Chip>
    {plan.action === 'blocked' && <small className="subline danger-text">{plan.reason}</small>}
    {plan.applyError && <small className="subline danger-text">{plan.applyError}</small>}
  </>
}

export function PublicationChanges({ plan }: { plan: PublicationPlan }) {
  if (plan.action !== 'publish') return null
  return <ul className="publication-changes">
    {plan.changes?.map((change) => <li key={change.siteId}>
      {changeLabels[change.kind]} · {change.name}{change.details?.length ? `（${change.details.join('、')}）` : ''}
    </li>)}
    {plan.runtimeChanged && <li>机器运行策略或全局设置有变更</li>}
  </ul>
}

function actionDescription(plan: PublicationPlan) {
  const offline = plan.nodeStatus !== 'online' ? '。机器连接后处理' : ''
  switch (plan.action) {
    case 'publish': return '将此机器的所有草稿变更一起发布' + offline
    case 'sync': return '等待现有目标 ' + rev(plan.desiredRevision) + ' 生效' + offline
    case 'retry': return '用目标 ' + rev(plan.desiredRevision) + ' 的配置生成重试版本' + offline
    default: return plan.reason || '配置一致，无需发布'
  }
}

export function PublishDialog({ title, nodeIds, siteId, publication, close, saved }: {
  title: string
  nodeIds: string[]
  siteId?: string
  publication: ReturnType<typeof usePublication>
  close: () => void
  saved: (revisions: Record<string, number>) => void
}) {
  const [ids, setIds] = useState(nodeIds)
  const { data, error, loading, refreshing, reload } = publication
  const plans = (data || []).filter((plan) => nodeIds.includes(plan.nodeId) &&
    (!siteId || plan.action !== 'publish' || plan.changes?.some((change) => change.siteId === siteId)))
  const selected = plans.filter((plan) => ids.includes(plan.nodeId) && canPublish(plan))
  const actions = new Set(selected.map((plan) => publicationAction(plan)))
  const ok = actions.size === 1 ? [...actions][0] : '确认处理'
  return <FormDialog title={title} close={close} ok={ok} changed={false} disabled={loading || !!error || !selected.length}
    submit={async () => {
      const result = await request<{ revisions: Record<string, number> }>('/publish', 'POST', {
        nodeIds: selected.map((plan) => plan.nodeId),
      })
      saved(result.revisions)
      close()
      Message.success(selected.length + ' 台机器已生成目标版本，等待生效回报')
    }}>
    <ErrorBox error={error} />
    {!data && loading && <p className="hint">正在核对最新草稿及机器版本…</p>}
    {plans.length > 0 && <div className="stack">
      {plans.map((plan) => <div key={plan.nodeId} className="note">
        <label className="check">
          <input type="checkbox" checked={canPublish(plan) && ids.includes(plan.nodeId)} disabled={!canPublish(plan)}
            onChange={(event) => setIds(event.target.checked ? [...ids, plan.nodeId] : ids.filter((id) => id !== plan.nodeId))} />
          <strong>{plan.nodeName}</strong>
          <small className="hint">{stateNames[plan.nodeStatus] || plan.nodeStatus}</small>
        </label>
        <small className="subline">{actionDescription(plan)}</small>
        <PublicationChanges plan={plan} />
      </div>)}
    </div>}
    {!!data && !plans.some(canPublish) && !plans.some((plan) => plan.action === 'blocked' || plan.action === 'sync') &&
      <p className="hint">配置已一致，无需发布。</p>}
    <div className="actions">
      <Refresh click={reload} loading={loading || refreshing} />
      {!!data && <span className="hint">{'已选择 ' + selected.length + ' / ' + nodeIds.length + ' 台机器'}</span>}
    </div>
  </FormDialog>
}
