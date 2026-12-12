import type { Beat } from './UptimeCharts'
import type { Site } from './models'
import { domainURL } from './domains'

export type MonitorType = 'http' | 'keyword' | 'tcp' | 'dns'
export type MonitorStatus = 'unknown' | 'up' | 'pending' | 'down' | 'paused'
export interface MonitorInput {
  name: string
  group: string
  type: MonitorType
  url?: string
  method: string
  statusCodes: string
  headers?: Record<string, string>
  followRedirect: boolean
  ignoreTLS: boolean
  keyword?: string
  keywordAbsent?: boolean
  host?: string
  port?: number
  recordType: string
  expected?: string
  resolver?: string
  interval: number
  timeout: number
  retries: number
  retryInterval: number
  resendMinutes: number
  siteId?: string
  domain?: string
  channelIds: string[]
}
export interface Monitor extends MonitorInput {
  id: string
  paused: boolean
  status: MonitorStatus
  lastLatencyMs: number
  lastCheckedAt?: number
  certExpiresAt?: number
  lastError?: string
  downSince?: number
  incidentId?: string
  availability?: number
  headersConfigured: boolean
  beats: Beat[]
}
export const monitorTypes: Record<MonitorType, string> = { http: 'HTTP(S)', keyword: 'HTTP 关键字', tcp: 'TCP 端口', dns: 'DNS 解析' }
export const monitorStates: Record<MonitorStatus, string> = { unknown: '待探测', up: '正常', pending: '重试中', down: '故障', paused: '暂停' }
export const monitorIntervals = [20, 30, 60, 120, 300]
export const newMonitor = (channelIds: string[]): MonitorInput => ({
  name: '', group: '', type: 'http', method: 'GET', statusCodes: '200-299', followRedirect: true, ignoreTLS: false,
  recordType: 'A', interval: 60, timeout: 10, retries: 2, retryInterval: 15, resendMinutes: 0, channelIds,
})
export function monitorTarget(m: MonitorInput) {
  if (m.type === 'tcp') return (m.host?.includes(':') ? '[' + m.host + ']' : m.host) + ':' + m.port
  if (m.type === 'dns') return m.host + ' · ' + m.recordType
  return m.url || ''
}
// Keep this in sync with sameProbeTarget on the Master.
export function probeTargetKey(m: MonitorInput) {
  switch (m.type) {
    case 'tcp': return JSON.stringify([m.type, m.host?.trim(), m.port])
    case 'dns': return JSON.stringify([m.type, m.host?.trim(), m.recordType, m.resolver?.trim() || '', m.expected?.trim() || ''])
    case 'keyword': return JSON.stringify([m.type, m.url?.trim(), m.method, m.keyword, !!m.keywordAbsent])
    case 'http': return JSON.stringify([m.type, m.url?.trim(), m.method])
  }
}
export function importMonitorURL(site: Site, host: string) {
  const regular = domainURL(site, host)
  if (regular) return regular
  if (!host.includes(':') || !site.enabled || site.disabledDomains?.includes(host)) return
  const port = site.httpsPort || site.httpPort
  if (!port) return
  const secure = !!site.httpsPort
  return (secure ? 'https://' : 'http://') + '[' + host + ']' + (port === (secure ? 443 : 80) ? '' : ':' + port) + '/'
}
