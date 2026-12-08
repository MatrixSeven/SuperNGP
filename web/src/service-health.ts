import type { Cert, NodeRow, Site } from './models'
import { time } from './api'
import type { Deployment, DeploymentSummary } from './ServiceDeployments'

export function certificateHealth(site: Site, cert?: Cert) {
  if (cert?.status === 'failed' || cert?.autoPublish === 'failed')
    return { label: cert.autoPublish === 'failed' && cert.status !== 'failed' ? '证书发布失败' : '签发失败', tone: 'bad' } as const
  if (!cert) return { label: site.httpsPort ? '未绑证书' : '仅 HTTP', tone: 'neutral' } as const
  const expires = Date.parse(cert.expiresAt || '')
  if (expires > 0 && expires <= Date.now()) return { label: '已过期', tone: 'bad' } as const
  if (['queued', 'pending', 'issuing', 'renewing'].includes(cert.status))
    return { label: '签发中', tone: 'blue' } as const
  if (expires > 0) {
    const days = Math.ceil((expires - Date.now()) / 86400000)
    return { label: '剩余 ' + days + ' 天', tone: days <= 30 ? 'warn' : 'good' } as const
  }
  return { label: '暂无有效期', tone: 'neutral' } as const
}

export function freshMetrics(node: NodeRow) {
  return node.status === 'online' && node.metrics && Date.now() - Date.parse(node.metrics.time) < 120000
    ? node.metrics : undefined
}

export function siteStatus(site: Site, targets: NodeRow[]) {
  if (!site.enabled) return { label: '已停用', tone: 'neutral' } as const
  if (!site.nodeIds?.length) return { label: '未分配节点', tone: 'warn' } as const
  if (targets.some((node) => node.applyError || node.status === 'offline') || targets.length !== site.nodeIds.length)
    return { label: '节点异常', tone: 'bad' } as const
  return targets.some((node) => node.status !== 'online' || !node.appliedRevision || node.desiredRevision !== node.appliedRevision)
    ? { label: '等待生效', tone: 'warn' } as const
    : { label: '节点已同步', tone: 'good' } as const
}

export function deploymentFailure(row: Deployment | DeploymentSummary) {
  return row.draftError || (row.attemptedRevision === row.desiredRevision ? row.applyError : undefined)
}

export function deploymentState(row: Deployment | DeploymentSummary) {
  const failure = deploymentFailure(row)
  if (row.draftError) return { label: '草稿配置受阻', tone: 'bad', failure } as const
  if (!row.draftMatchesDesired) return { label: '草稿有变更', tone: 'warn', failure } as const
  if (failure) return { label: '应用失败', tone: 'bad', failure } as const
  if (row.unconfirmed || !row.draftMatchesApplied || row.desiredRevision !== row.appliedRevision)
    return { label: row.nodeStatus === 'online' ? '等待生效' : '待机器连接', tone: 'warn', failure } as const
  if (row.appliedPresent) return row.nodeStatus === 'online'
    ? { label: '已生效', tone: 'good', failure } as const
    : { label: '最近一次已生效', tone: 'neutral', failure } as const
  return { label: '未部署', tone: 'neutral', failure } as const
}

export function certificateDates(cert: Cert) {
  return '签发 ' + time(cert.issuedAt) + ' · 到期 ' + time(cert.expiresAt)
}

export function routeFlags(route: Site['routes'][number]) {
  return [route.type === 'static' ? '静态' : '', route.webSocket ? 'WS' : '', route.sse ? 'SSE' : ''].filter(Boolean)
}
