import { useState } from 'react'
import { IconArrowRight, IconCheckCircle, IconClockCircle, IconExclamationCircle } from '@arco-design/web-react/icon'
import { fmt, ident, time } from './api'
import type { Cert, NodeRow, Report, Site } from './models'
import { NodeStatus, rev } from './node-ui'
import { serviceLogsLink } from './log-follow'
import { LinkButton, Panel } from './ui'

export default function OverviewAttention({
  nodes, sites, certificates, reports, minutes, ready, inspectNode,
}: {
  nodes: NodeRow[]
  sites: Site[]
  certificates: Cert[]
  reports: Report[]
  minutes: number
  ready: boolean
  inspectNode: (id: string) => void
}) {
  const byService = new Map(sites.map((site) => [site.id, site]))
  const offline = nodes.filter((node) => node.status === 'offline')
  const failed = nodes.filter((node) => node.applyError)
  const waiting = nodes.filter((node) => node.status !== 'offline' && !node.applyError && node.desiredRevision !== node.appliedRevision)
  const certIssues = certificates.filter((cert) => {
    const expires = Date.parse(cert.expiresAt || '')
    return cert.status === 'failed' || cert.autoPublish === 'failed' ||
      (expires > 0 && expires < Date.now() + 30 * 86400000)
  })
  const busyServices = reports.filter((report) => report.errors5xx > 0).sort((a, b) => b.errors5xx - a.errors5xx)
  const inScope = (node: NodeRow) => sites.filter((site) => site.enabled && site.nodeIds?.includes(node.id)).length
  const issues = [
    ...failed.map((node) => ({
      key: 'failed:' + node.id, title: node.name + ' · 发布失败',
      detail: '目标 ' + rev(node.desiredRevision) + ' · ' + inScope(node) + ' 个已分配服务',
      severity: 'bad', action: <LinkButton onClick={() => inspectNode(node.id)}>查看失败原因</LinkButton>,
    })),
    ...busyServices.map((report) => {
      const site = byService.get(report.id)
      const online = nodes.find((node) => node.status === 'online' && site?.nodeIds?.includes(node.id))
      return {
        key: 'errors:' + report.id, title: report.name || site?.name || report.id,
        detail: fmt(report.errors5xx) + ' 次 5xx · ' + fmt(report.requests) + ' 次请求',
        severity: 'bad',
        action: (
          <div className="actions">
            {site && <a className="link-button" href={'#services?site=' + ident(site.id)}>查看服务</a>}
            <a className="link-button" href={serviceLogsLink(report.id, online?.id, true, minutes)}>查 5xx 日志</a>
          </div>
        ),
      }
    }),
    ...offline.map((node) => {
      const count = inScope(node)
      return {
        key: 'offline:' + node.id, title: node.name + ' · 离线',
        detail: '心跳 ' + time(node.lastSeen) + ' · ' + count + ' 个已分配服务',
        severity: count ? 'bad' : 'warn', action: <LinkButton onClick={() => inspectNode(node.id)}>查看节点</LinkButton>,
      }
    }),
    ...certIssues.map((cert) => ({
      key: 'cert:' + cert.id, title: cert.name,
      detail: cert.status === 'failed' ? '证书签发失败' : cert.autoPublish === 'failed' ? '证书自动发布失败' : '证书到期 ' + time(cert.expiresAt),
      severity: cert.status === 'failed' || cert.autoPublish === 'failed' || Date.parse(cert.expiresAt || '') < Date.now() ? 'bad' : 'warn',
      action: <a className="link-button" href={'#certificates?id=' + ident(cert.id)}>查看证书</a>,
    })),
    ...waiting.map((node) => ({
      key: 'pending:' + node.id, title: node.name + ' · 等待生效',
      detail: '目标 ' + rev(node.desiredRevision) + ' · 当前 ' + rev(node.appliedRevision),
      severity: 'warn', action: <LinkButton onClick={() => inspectNode(node.id)}>查看发布回报</LinkButton>,
    })),
  ]
  const [visible, setVisible] = useState(false)
  return (
    <aside className="overview-side">
      <Panel title="需要关注" tools={issues.length ? <span className="attention-count">{issues.length} 项</span> : undefined} flush>
        {issues.length ? (
          <>
            <ul className="attention-list">
              {(visible ? issues : issues.slice(0, 4)).map((item) => (
                <li key={item.key} className={item.severity}>
                  {item.severity === 'bad' ? <IconExclamationCircle /> : <IconClockCircle />}
                  <div>
                    <strong>{item.title}</strong>
                    <small>{item.detail}</small>
                    {item.action}
                  </div>
                </li>
              ))}
            </ul>
            {issues.length > 4 && (
              <div className="attention-more">
                <button type="button" className="link-button" aria-expanded={visible} onClick={() => setVisible((v) => !v)}>
                  {visible ? '收起' : '展开全部 ' + issues.length + ' 项'}
                </button>
              </div>
            )}
          </>
        ) : (
          <p className="attention-clear">
            {ready && <IconCheckCircle />}
            {ready ? '当前范围暂无待关注事项' : '暂未取得完整运行状态'}
          </p>
        )}
      </Panel>
      <Panel title="Worker 状态" tools={<a className="link-button" href="#nodes">节点清单 <IconArrowRight /></a>} flush>
        {nodes.length ? (
          <ul className="overview-workers">
            {nodes.slice(0, 6).map((node) => (
              <li key={node.id}>
                <div>
                  <LinkButton onClick={() => inspectNode(node.id)}>{node.name}</LinkButton>
                  <small>
                    {node.status === 'online' && node.desiredRevision === node.appliedRevision
                      ? (node.appliedRevision ? '生效 ' + rev(node.appliedRevision) : '尚未发布配置')
                      : '心跳 ' + time(node.lastSeen)}
                  </small>
                </div>
                <NodeStatus node={node} />
              </li>
            ))}
          </ul>
        ) : <p className="workspace-empty">{ready ? '尚未接入 Worker' : '正在读取节点状态…'}</p>}
      </Panel>
    </aside>
  )
}
