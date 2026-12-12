import { useEffect, useMemo, useState } from 'react'
import { Button, Message } from '@arco-design/web-react'
import { ApiError, request, useResource } from './api'
import { rev, stateNames } from './node-ui'
import { Chip, ErrorBox, FormDialog, Refresh } from './ui'
import { bytes, type Site } from './models'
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
  changes?: { siteId: string; name: string; kind: 'added' | 'updated' | 'removed'; details?: string[]; fingerprint?: string }[]
  syncBytes?: number
  syncLimitBytes?: number
  largestService?: string
  largestServiceBytes?: number
  runtimeChanged?: boolean
  blacklistAdded?: number
  blacklistRemoved?: number
  token?: string
}

export function usePublication(active = true, nodeId?: string) {
  const query = nodeId ? '?' + new URLSearchParams({ nodeId }) : ''
  return useResource((signal) => active ? request<PublicationPlan[]>('/publish/status' + query, 'GET', undefined, signal)
    : Promise.resolve([]), [active, nodeId], active ? (nodeId ? 5000 : 15000) : 0)
}

export function sitePublication(plans: PublicationPlan[], site: Site, observedNodeIds = site.nodeIds || []) {
  return plans.filter((plan) => plan.token && (plan.action === 'publish'
    ? plan.changes?.some((change) => change.siteId === site.id)
    : observedNodeIds.includes(plan.nodeId)))
}

export function canPublish(plan: PublicationPlan) {
  return !!plan.token && (plan.action === 'publish' || plan.action === 'retry')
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
  return <>
    {plan.syncBytes != null && !!plan.syncLimitBytes && <small className="subline"
      title={plan.syncBytes + ' / ' + plan.syncLimitBytes + ' 字节'}>
      同步响应 {bytes(plan.syncBytes)} / {bytes(plan.syncLimitBytes)}
      {plan.largestService && ' · 最大服务 ' + plan.largestService + ' ' + bytes(plan.largestServiceBytes)}
    </small>}
    {plan.action === 'publish' && <ul className="publication-changes">
      {plan.changes?.map((change) => <li key={change.siteId}>
        {changeLabels[change.kind]} · {change.name}{change.details?.length ? `（${change.details.join('、')}）` : ''}
      </li>)}
      {plan.runtimeChanged && <li>机器运行策略或全局设置有变更</li>}
      {!!(plan.blacklistAdded || plan.blacklistRemoved) && (
        <li>IP 黑名单 +{plan.blacklistAdded || 0} / −{plan.blacklistRemoved || 0}</li>
      )}
    </ul>}
  </>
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

function reviewChange(before: PublicationPlan, now: PublicationPlan) {
  if (before.token === now.token && before.action === now.action &&
    before.nodeStatus === now.nodeStatus && before.reason === now.reason) return ''
  const prior = new Map(before.changes?.map((item) => [item.siteId, item]))
  const affected: string[] = []
  for (const item of now.changes || []) {
    const old = prior.get(item.siteId)
    if (!old || !item.fingerprint || old.fingerprint !== item.fingerprint || old.kind !== item.kind)
      affected.push(item.name + (item.details?.length ? '（' + item.details.join('、') + '）' : ''))
    prior.delete(item.siteId)
  }
  for (const item of prior.values()) affected.push(item.name + '（已不在待发布项中）')
  if (before.desiredRevision !== now.desiredRevision) affected.push('目标版本变为 ' + rev(now.desiredRevision))
  if (before.appliedRevision !== now.appliedRevision) affected.push('生效版本变为 ' + rev(now.appliedRevision))
  if (before.blacklistAdded !== now.blacklistAdded || before.blacklistRemoved !== now.blacklistRemoved)
    affected.push('IP 黑名单变更数量已变化')
  if (before.runtimeChanged !== now.runtimeChanged) affected.push('机器运行策略或全局设置')
  const detail = affected.length ? affected.join('、') : before.nodeStatus !== now.nodeStatus
    ? '机器状态变为' + (stateNames[now.nodeStatus] || now.nodeStatus) : '配置或目标版本已变化'
  return before.nodeName + ' · ' + detail + '。' + actionDescription(now)
}

export function PublishDialog({ title, nodeIds, siteId, close, saved }: {
  title: string
  nodeIds: string[]
  siteId?: string
  close: () => void
  saved: (revisions: Record<string, number>) => void
}) {
  const [targets] = useState(() => [...new Set(nodeIds)])
  const [ids, setIds] = useState(targets)
  const [reviewed, setReviewed] = useState<PublicationPlan[]>()
  const [conflict, setConflict] = useState('')
  const { data, error, loading, refreshing, reload } = usePublication(true, targets.length === 1 ? targets[0] : undefined)
  const latest = useMemo(() => {
    const byId = new Map(data?.map((plan) => [plan.nodeId, plan]))
    return targets.map((id): PublicationPlan => {
      const plan = byId.get(id)
      if (!plan) return { nodeId: id, nodeName: id, nodeStatus: 'unknown', action: 'blocked',
        reason: '机器已移除或无法读取，请关闭窗口后重新选择', desiredRevision: 0, appliedRevision: 0 }
      return siteId && plan.action === 'publish' && !plan.changes?.some((change) => change.siteId === siteId)
        ? { ...plan, token: undefined, reason: '该服务当前没有待发布的草稿', action: 'unchanged' }
        : plan
    })
  }, [data, targets, siteId])
  useEffect(() => {
    if (data && !reviewed) setReviewed(latest)
  }, [data, reviewed, latest])
  const plans = reviewed || []
  const changes = plans.map((plan, i) => reviewChange(plan, latest[i])).filter(Boolean)
  const stale = !!changes.length || !!conflict
  const selected = plans.filter((plan) => ids.includes(plan.nodeId) && canPublish(plan))
  const actions = new Set(selected.map((plan) => publicationAction(plan)))
  const ok = actions.size === 1 ? [...actions][0] : '确认处理'
  return <FormDialog title={title} close={close} ok={ok} changed={false} disabled={loading || stale || !!error || !selected.length}
    submit={async () => {
      try {
        const result = await request<{ revisions: Record<string, number> }>('/publish', 'POST', {
          nodeIds: selected.map((plan) => plan.nodeId),
          review: Object.fromEntries(selected.map((plan) => [plan.nodeId, plan.token])),
        })
        saved(result.revisions)
        close()
        Message.success(selected.length + ' 台机器已生成目标版本，等待生效回报')
      } catch (error) {
        reload()
        if (error instanceof ApiError && error.status === 409) {
          setConflict(error.message)
          return
        }
        throw error
      }
    }}>
    <ErrorBox error={error} />
    {!data && loading && <p className="hint">正在核对最新草稿及机器版本…</p>}
    {stale && <div role="alert" className="note">
      <strong>待发布内容已变化，请重新核对后再确认。</strong>
      {conflict && <p>{conflict}</p>}
      {changes.map((change, i) => <p key={i}>{change}</p>)}
      <Button disabled={!!error || refreshing} onClick={() => {
        setReviewed(latest)
        setConflict('')
      }}>重新核对</Button>
      <p>下方保留上次核对的内容。</p>
    </div>}
    {plans.length > 0 && <div className="stack">
      {plans.map((plan) => <div key={plan.nodeId} className="note">
        <label className="check">
          <input type="checkbox" checked={canPublish(plan) && ids.includes(plan.nodeId)} disabled={stale || !canPublish(plan)}
            onChange={(event) => setIds(event.target.checked ? [...ids, plan.nodeId] : ids.filter((id) => id !== plan.nodeId))} />
          <strong>{plan.nodeName}</strong>
          <small className="hint">{stateNames[plan.nodeStatus] || plan.nodeStatus}</small>
        </label>
        <small className="subline">{actionDescription(plan)}</small>
        <PublicationChanges plan={plan} />
      </div>)}
    </div>}
    {!!reviewed && !plans.some(canPublish) && !plans.some((plan) => plan.action === 'blocked' || plan.action === 'sync') &&
      <p className="hint">配置已一致，无需发布。</p>}
    <div className="actions">
      <Refresh click={reload} loading={loading || refreshing} />
      {!!reviewed && <span className="hint">{stale ? '请先重新核对' : '已选择 ' + selected.length + ' / ' + targets.length + ' 台机器'}</span>}
    </div>
  </FormDialog>
}
