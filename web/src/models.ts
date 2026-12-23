export interface Metric {
  logSkippedBytes?: number
  logPendingBytes?: number
  logLagSeconds?: number
  time: string
  cpuPercent: number
  memoryPercent: number
  connections: number
  requests: number
  sites?: {
    siteId: string
    requests: number
    errors4xx: number
    errors5xx: number
    bytes: number
    sumLatencyMs: number
  }[]
}
export interface NodeRow {
  id: string
  name: string
  address: string
  status: string
  hostname: string
  os: string
  arch: string
  version: string
  nginxVersion: string
  nginxReleaseId?: string
  nginxPreviousVersion?: string
  nginxUpgrade?: {
    attempt: string
    releaseId?: string
    rollback?: boolean
    version: string
    status: 'pending' | 'downloading' | 'switching' | 'applied' | 'failed'
    error?: string
  }
  capabilities?: string[]
  desiredRevision: number
  appliedRevision: number
  attemptedRevision: number
  applyError: string
  retiredAt?: string
  detachPending?: boolean
  detachRequestedAt?: string
  detached?: boolean
  lastSeen: string
  releaseId?: string
  expectedVersion?: string
  upgradeAttempt?: string
  upgradeStatus?: string
  upgradeStartedAt?: string
  upgradeError?: string
  upgradeTransfer?: {
    mode: 'full' | 'delta'
    deltaBytes?: number
    fullBytes: number
    fallback?: boolean
  }
  requestsPerSecond?: number | null
  metrics?: Metric
}
export interface AccessPolicy {
  id: string
  name: string
  mode: 'allow_only' | 'deny_only'
  entries: { cidr: string; note?: string }[]
  updatedAt?: string
}
export interface OriginTLS {
  serverName: string
  disableSni?: boolean
  caPem?: string
}
export interface Route {
  originTls?: OriginTLS
  accessPolicyId?: string
  type?: 'proxy' | 'static'
  match?: 'prefix' | 'exact'
  proxyHost?: string
  staticPath?: string
  staticPaths?: Record<string, string>
  index?: string
  spaFallback?: boolean
  sse?: boolean
  cacheStatic?: boolean
  path: string
  target?: string
  upstreamId?: string
  webSocket: boolean
  timeoutSeconds?: number
  stripPrefix?: boolean
}
export interface IPAccess {
  mode: 'off' | 'allow' | 'deny'
  addresses: string[]
  sourceHeader?: string
  trustedProxies?: string[]
}
export interface ConfigPreview {
  config: string
  desiredConfig?: string
  appliedConfig?: string
  comparisonWarning?: string
}

export interface MatchRule {
  field: 'ua' | 'path' | 'header'
  match: 'contains' | 'prefix' | 'equals'
  header?: string
  value: string
}
export interface Protection {
  rate?: { prefix?: string; rps: number; burst?: number; observe?: boolean }
  blocks?: MatchRule[]
  lists?: { id: string }[]
  maintenance?: { message?: string; except?: string[] }
}
export interface Site {
  protection?: Protection
  accessPolicyId?: string
  id: string
  name: string
  domains: string[]
  disabledDomains?: string[]
  routeKinds?: ('static' | 'proxy')[]
  httpPort: number
  httpsPort: number
  certificateId?: string
  ipv6?: boolean
  httpIpv6?: boolean
  maxBodyMiB?: number
  http2?: boolean
  hsts?: boolean
  redirectHttpsStatus?: number
  redirectHttps: boolean
  enabled: boolean
  routes: Route[]
  nodeIds?: string[]
  ipAccess?: IPAccess
  localIngress?: string
  managedIngress?: { http?: string; https?: string; shared?: string }
  defaultHttp?: boolean
  defaultHttps?: boolean
  serverNamePatterns?: string[]
}
export interface Backend {
  address: string
  weight: number
  backup: boolean
}
export interface Upstream {
  originTls?: OriginTLS
  scope?: '' | 'shared' | 'workers'
  nodeIds?: string[]
  nodeServers?: Record<string, Backend[]>
  id: string
  name: string
  algorithm: string
  scheme: string
  servers: Backend[]
  keepalive?: number
  keepaliveRequests?: number
  keepaliveTimeoutSeconds?: number
}
export interface Cert {
  id: string
  name: string
  domains: string[]
  email: string
  siteId?: string
  issuerWorkerId?: string
  http01NodeIds?: string[]
  autoPublish?: string
  autoPublishError?: string
  challenge: string
  dnsProvider: string
  domainId?: string
  staging: boolean
  status: string
  issuedAt?: string
  expiresAt?: string
  lastAttempt?: string
  publicProbe?: boolean
  lastError?: string
  issuer?: string
  serial?: string
  updatedAt?: string
}
export interface ReportCoverage {
  requestedSeconds?: number
  windowSeconds?: number
  firstSample?: number
  lastSample?: number
  pendingBytes?: number
  skippedBytes?: number
  incomplete?: boolean
}
export interface HostReport extends ReportCoverage {
  siteId: string
  host: string
  requests: number
  errors4xx: number
  errors5xx: number
}
export interface Report extends ReportCoverage {
  sampleCount: number
  id: string
  name: string
  requests: number
  errors4xx: number
  errors5xx: number
  bytes: number
  avgLatencyMs: number
  cpuPercent: number
  memoryPercent: number
  connections: number
  requestsPerSecond: number
}
export interface Join {
  id: string
  name: string
  token: string
  master: string
  linux_command: string
  linux_quick_command?: string
  linux_foreground_quick_command?: string
  windows_command: string
  nginx_packages?: string[]
  linux_foreground_command?: string
  windows_foreground_command?: string
  linux_rejoin_command?: string
  windows_rejoin_command?: string
  expiresInHours: number
  rejoinOnly?: boolean
}
export interface Policy {
  httpExtra?: string
  workerProcesses?: string
  workerConnections?: number
  enabled: boolean
  maxMegabytes: number
  keepFiles: number
  errorLevel: string
}
export interface LogRow {
  nodeId?: string
  blockedBy?: string
  protection?: string
  rateStatus?: string
  time: string
  kind: string
  siteId?: string
  level?: string
  host?: string
  method?: string
  path?: string
  scheme?: string
  authority?: string
  client?: string
  location?: string
  locationSource?: 'db-ip' | 'maxmind'
  peer?: string
  httpProtocol?: string
  headers?: Record<string, string>
  requestId?: string
  status?: number
  upstream?: string
  durationMs?: number
  bytes?: number
  revision?: number
  message?: string
}
export interface Release {
  id: string
  version: string
  os: string
  arch: string
  sha256: string
  size: number
}
export const blankSite = (): Site => ({
  id: '',
  name: '',
  domains: [],
  httpPort: 80,
  httpsPort: 0,
  redirectHttps: false,
  enabled: true,
  routes: [{ path: '/', target: '', webSocket: false, timeoutSeconds: 60 }],
  nodeIds: [],
})
export const blankUpstream = (): Upstream => ({
  id: '',
  name: '',
  scheme: 'http',
  scope: 'workers',
  nodeIds: [],
  algorithm: 'round_robin',
  servers: [{ address: '', weight: 1, backup: false }],
})
export const bytes = (n?: number) =>
  n == null
    ? '—'
    : n < 1024
      ? n + ' B'
      : n < 1048576
        ? (n / 1024).toFixed(1) + ' KiB'
        : n < 1073741824
          ? (n / 1048576).toFixed(1) + ' MiB'
          : (n / 1073741824).toFixed(2) + ' GiB'
