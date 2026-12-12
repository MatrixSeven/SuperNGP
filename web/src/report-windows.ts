export const reportWindows = [
  ['1h', '近 1 小时'],
  ['24h', '近 24 小时'],
  ['7d', '近 7 天'],
  ['30d', '近 30 天'],
  ['90d', '近 90 天'],
] as const

export type ReportRange = (typeof reportWindows)[number][0]

export const reportMinutes: Record<ReportRange, number> = {
  '1h': 60, '24h': 1440, '7d': 10080, '30d': 43200, '90d': 129600,
}

export const readReportRange = (value: string | null) => reportWindows.find(([key]) => key === value)?.[0] || '1h'

export const logWindows: ReadonlyArray<readonly [number, string]> = [
  [15, '近 15 分钟'],
  ...reportWindows.map(([key, label]) => [reportMinutes[key], label] as const),
]

export const logRange = (query: URLSearchParams) =>
  logWindows.find(([minutes]) => minutes === Number(query.get('minutes')))?.[0] || 60

// Used for both saved views and interactive type changes. Only the log page
// owns "host" in standalone mode. Embedded domain routes require that key.
export function normalizeLogFilters(source: URLSearchParams, embedded = false) {
  const params = new URLSearchParams(source)
  const kind = params.get('kind') || 'access'
  const keys = kind === 'access' ? [] :
    ['preset', 'status', 'logClasses', 'logMethods', 'logBlocked', 'logDuration', 'logUpstream', 'upstreamId']
  if (kind === 'worker') {
    keys.push('logHost', 'logPath', 'logIP', 'logRequestID')
    if (!embedded) keys.push('host')
  }
  keys.forEach((key) => params.delete(key))
  return params
}

export function clearLogFilters(embedded: boolean) {
  return {
    node: undefined, kind: undefined, service: undefined, scope: undefined, logObject: undefined,
    minutes: undefined, logScope: undefined, logHost: undefined, logPath: undefined, ...(!embedded && { host: undefined }),
    logFrom: undefined, logTo: undefined, status: undefined, q: undefined, preset: undefined,
    pageSize: undefined, limit: undefined, follow: undefined, view: undefined, logNodes: undefined,
    logClasses: undefined, logIP: undefined, logMethods: undefined, logRequestID: undefined,
    logDuration: undefined, logUpstream: undefined, logBlocked: undefined, upstreamId: undefined,
  }
}

export function recentServerErrors(minutes: number) {
  return { ...clearLogFilters(true), tab: 'logs', kind: 'access', status: '5xx', minutes, logScope: 'range' }
}
