import { Chip } from './ui'
import type { NodeRow } from './models'
import type { RecoveryNode } from './node-recovery'

export const rev = (n?: number) => (n ? '#' + n : '—')
export const bindingNodes = (nodes: NodeRow[], bound: string[]) =>
  nodes.filter((n) => n.status !== 'retired' && !n.detachPending || bound.includes(n.id))
export const stateNames: Record<string, string> = {
  online: '在线',
  offline: '离线',
  pending: '待接入',
  retired: '已移除',
}
export function NodeStatus({ node }: { node: NodeRow }) {
  return (
    <Chip tone={node.detachPending ? 'warn' : node.status === 'online' ? 'good' : node.status === 'pending' ? 'warn' : node.status === 'offline' ? 'bad' : 'neutral'}>
      {node.detachPending ? '等待解除管理' : node.detached ? '已解除管理' : stateNames[node.status] || node.status}
    </Chip>
  )
}
export function Revisions({ node }: { node: RecoveryNode }) {
  return (
    <>
      <span className="mono">
        {rev(node.desiredRevision)} / {rev(node.appliedRevision)}
      </span>
      {node.recovery && node.recovery.state !== 'complete' && (
        <small className="subline">恢复对账中</small>
      )}
      {node.applyError ? (
        <small className="subline danger-text">{node.applyError}</small>
      ) : node.desiredRevision !== node.appliedRevision ? (
        <small className="subline">等待生效回报</small>
      ) : null}
    </>
  )
}
export function NodeChecks({
  nodes,
  value,
  change,
  needs = [],
}: {
  nodes: NodeRow[]
  value: string[]
  change: (v: string[]) => void
  needs?: string[]
}) {
  return (
    <div className="checks">
      {nodes.length ? (
        nodes.map((n) => (
          <label className="check" key={n.id}>
            <input
              type="checkbox"
              checked={value.includes(n.id)}
              disabled={(n.status === 'retired' || n.detachPending) && !value.includes(n.id)}
              onChange={(e) =>
                change(e.target.checked ? [...value, n.id] : value.filter((id) => id !== n.id))
              }
            />
            {n.name}
            <NodeStatus node={n} />
            {needs.some((feature) => !n.capabilities?.includes(feature)) && <small className="hint">需升级</small>}
          </label>
        ))
      ) : (
        <small className="hint">尚未接入机器</small>
      )}
    </div>
  )
}
