import { useEffect, useMemo, useRef, useState } from 'react'
import { Button, Message, Select } from '@arco-design/web-react'
import { IconFilter } from '@arco-design/web-react/icon'
import { fmt, ident, request, time, useResource } from './api'
import { bytes } from './models'
import BlockIP from './BlockIP'
import { useLogRows } from './log-follow'
import { useLogPages } from './log-page'
import type { LogQuery } from './log-page'
import type { LogRow, NodeRow, Site, Upstream } from './models'
import {
  Chip,
  Collapsible,
  FilterPills,
  Details,
  ErrorBox,
  Field,
  FilterBar,
  FormDialog,
  Grid,
  Heading,
  LinkButton,
  Panel,
  Refresh,
  RowMenu,
  Segments,
  Sheet,
} from './ui'

type QuickPreset = 'all' | 'errors' | '5xx' | 'slow'
const logsPerPage = 100
import type { Column } from './ui'
import { routeURL, useHashRoute } from './router'
import { clearLogFilters, logRange, logWindows, normalizeLogFilters } from './report-windows'

function protectionReason(value?: string) {
  if (!value) return undefined
  const [kind, index] = value.split('_')
  const fields: Record<string, string> = { ua: 'User-Agent', path: '路径', header: '请求头', list: 'IP 数据集' }
  return fields[kind] ? fields[kind] + ' · 第 ' + index + ' 项' : value
}

function logQueryKey(params: URLSearchParams, nodeIds: string[]) {
  const filters = new URLSearchParams(params)
  filters.delete('view')
  filters.sort()
  return JSON.stringify([filters.toString(), nodeIds])
}

function LogFilterInput({ label, value, save, number = false }: {
  label: string
  value: string
  save: (value: string) => void
  number?: boolean
}) {
  const [draft, setDraft] = useState(value)
  useEffect(() => setDraft(value), [value])
  const apply = () => { if (draft.trim() !== value) save(draft.trim()) }
  return <Field label={label}><input type={number ? 'number' : 'text'} min={number ? 0 : undefined}
    value={draft} onChange={(e) => setDraft(e.target.value)} onBlur={apply}
    onKeyDown={(e) => { if (e.key === 'Enter') apply() }} /></Field>
}

function statusBucket(code?: number) {
  if (!code) return 'so'
  if (code >= 500) return 's5'
  if (code >= 400) return 's4'
  if (code >= 300) return 's3'
  return 's2'
}

function logAddress(row: LogRow) {
  if (!row.path) return ''
  const authority = row.authority || row.host
  return row.scheme && authority ? row.scheme + '://' + authority + row.path : row.path
}

function forwardedIP(row: LogRow) {
  const headers = row.headers
  return headers?.['CF-Connecting-IP'] || headers?.['X-Forwarded-For'] || headers?.['X-Real-IP']
}

function userAgentLabel(value: string) {
  const browser = /\b(Edg|EdgA|EdgiOS|OPR|Firefox|FxiOS|CriOS|Chrome|Chromium)\/(\d+)/g
  const names: Record<string, string> = { Edg: 'Edge', EdgA: 'Edge', EdgiOS: 'Edge', OPR: 'Opera', FxiOS: 'Firefox', CriOS: 'Chrome' }
  const matches = Array.from(value.matchAll(browser))
  // Edge and Opera also include a Chrome product token before their own.
  const product = matches.at(-1)
  if (product) return (names[product[1]] || product[1]) + ' ' + product[2]
  const safari = value.match(/\bVersion\/(\d+).*\bSafari\//)
  return safari ? 'Safari ' + safari[1] : value
}

export interface LogScope {
  kind: 'service' | 'domain' | 'node'
  id: string
  host?: string
}

export default function Logs({ scope: embedded }: { scope?: LogScope } = {}) {
  const { params: raw, setParams: updateParams } = useHashRoute()
  const params = normalizeLogFilters(raw, !!embedded)
  const incompatible = (values: URLSearchParams) => Object.fromEntries(
    [...raw.keys()].filter((key) => !values.has(key)).map((key) => [key, undefined]))
  useEffect(() => {
    if (raw.size !== params.size) updateParams(incompatible(params), { replace: true })
  }, [raw])
  const [submittedKey, setSubmittedKey] = useState<string>()
  const setParams = (patch: Parameters<typeof updateParams>[0]) => {
    setSubmittedKey(undefined)
    setActive(undefined)
    updateParams(patch)
  }
  const objectDraft = params.get('logObject') || ''
  const [scopeKind, scopeId] = (params.get('scope') || '').split(':', 2)
  const nodeId = embedded?.kind === 'node' ? embedded.id : params.get('node') || (scopeKind === 'node' ? scopeId : '')
  const kind = params.get('kind') || 'access'
  const service = embedded && embedded.kind !== 'node' ? embedded.id
    : params.get('service') || (scopeKind === 'service' || scopeKind === 'domain' ? scopeId : '')
  const range = logRange(params)
  const status = params.get('status') || ''
  const exactStatus = /^[1-5][0-9]{2}$/.test(status) ? status : ''
  const filter = params.get('q') || ''
  const host = embedded?.host || params.get('logHost') || (!embedded && params.get('host')) || ''
  const requestPath = params.get('logPath') || ''
  const preset = (exactStatus ? 'all' : status === '5xx' ? '5xx' : params.get('preset') || 'all') as QuickPreset
  const viewMode = params.get('view') === 'stream' ? 'stream' : 'table'
  const setKind = (kind: string) => {
    const next = new URLSearchParams(params)
    next.set('kind', kind)
    setParams({ kind, ...incompatible(normalizeLogFilters(next, !!embedded)) })
  }
  const setService = (id?: string, domain?: string) => setParams({ service: id, scope: undefined,
    logHost: domain, host: undefined, node: undefined, logNodes: undefined })
  const setStatus = (status: string) => setParams({ status, preset: undefined, logClasses: undefined })
  const setPreset = (preset: QuickPreset) => setParams({ preset: preset === 'all' ? undefined : preset, status: undefined, logClasses: undefined })
  const setViewMode = (view: 'table' | 'stream') => updateParams({ view })
  const [search, setSearch] = useState(filter)
  const [code, setCode] = useState(exactStatus)
  const [viewName, setViewName] = useState<string>()
  const [savedViews, setSavedViews] = useState<Record<string, string>>(() => {
    try { return JSON.parse(localStorage.getItem('ngp-log-views') || '{}') } catch { return {} }
  })
  const [showMore, setShowMore] = useState(false)
  const [hiddenColumns, setHiddenColumns] = useState<string[]>(() => {
    try { return JSON.parse(localStorage.getItem('ngp-log-columns') || '["上游"]') } catch { return ['上游'] }
  })
  const [active, setActive] = useState<LogRow>()
  const [block, setBlock] = useState<LogRow>()
  const savedFrom = params.get('logFrom') || ''
  const savedTo = params.get('logTo') || ''
  const [from, setFrom] = useState(savedFrom)
  const [to, setTo] = useState(savedTo)
  useEffect(() => setSearch(filter), [filter])
  useEffect(() => setCode(exactStatus), [exactStatus, preset, kind])
  useEffect(() => { setFrom(savedFrom); setTo(savedTo) }, [savedFrom, savedTo])
  useEffect(() => setActive(undefined), [filter, host, requestPath, nodeId, service, range, preset, exactStatus, kind])

  const siteCatalog = useResource((signal) => request<Site[]>('/services?view=summary', 'GET', undefined, signal), [])
  const base = useResource(
    (s) => request<NodeRow[]>('/nodes?view=summary', 'GET', undefined, s),
    [],
    15000,
  )
  const nodes = base.data?.filter((n) => n.status !== 'retired') || []
  const targetSite = siteCatalog.data?.find((site) => site.id === service)
  const object = embedded?.kind || objectDraft || scopeKind || (service ? host ? 'domain' : 'service' : nodeId ? 'node' : '')
  const awaitingObject = !object || (object === 'service' && !service) || (object === 'domain' && (!service || !host)) ||
    (object === 'node' && !nodeId) || (object === 'upstream' && (scopeKind !== 'upstream' || !scopeId))
  const scopedNodes = (service ? nodes.filter((n) => targetSite?.nodeIds?.includes(n.id)) : nodes)
    .filter((n) => n.status !== 'pending')
  const selected = (params.get('logNodes') || '').split(',').filter(Boolean)
  const queriedNodes = awaitingObject ? [] : scopedNodes.filter((n) => nodeId ? n.id === nodeId : !selected.length || selected.includes(n.id))
  const machineOptions = scopedNodes.map((n) => ({ value: n.id, label: n.name + (n.status === 'online' ? '' : '（离线）') }))
  const node = queriedNodes.length === 1 ? queriedNodes[0] : undefined
  const queryNodes = queriedNodes.map((n) => n.id).sort()
  const currentKey = logQueryKey(params, queryNodes)
  const submitted = submittedKey === currentKey
  useEffect(() => {
    setSubmittedKey((current) => current === currentKey ? current : undefined)
  }, [currentKey])
  const supportsFollow = queriedNodes.some((n) => n.capabilities?.includes('log-follow'))
  const canPage = queriedNodes.some((n) => n.capabilities?.includes('log-page'))
  const followMode = params.get('follow') === '1' && supportsFollow
  const following = submitted && followMode
  const paged = !followMode && canPage
  const scope = params.get('logScope') || (params.has('minutes') ? 'range' : 'today')
  const online = queriedNodes.some((n) => n.status === 'online')
  const path = node ? '/nodes/' + ident(node.id) + '/logs' : ''
  const structured = queriedNodes.some((n) => n.capabilities?.includes('log-structured'))
  const client = params.get('logIP') || ''
  const requestID = params.get('logRequestID') || ''
  const upstreamId = scopeKind === 'upstream' ? scopeId : ''
  const upstream = params.get('logUpstream') || ''
  const methods = (params.get('logMethods') || '').split(',').filter(Boolean)
  const classes = (params.get('logClasses') || '').split(',').map(Number).filter((status) => status >= 2 && status <= 5)
  const minDuration = Number(params.get('logDuration')) || 0
  const blocked = params.get('logBlocked') === '1'
  const filters = new URLSearchParams({ kind })
  if (service) filters.set('service', service)
  if (exactStatus && kind === 'access') filters.set('status', exactStatus)
  if (preset !== 'all' && kind === 'access' && (paged || structured)) filters.set('preset', preset)
  const legacyField = host ? '"host":' + JSON.stringify(host) : requestPath ? '"path":' + JSON.stringify(requestPath) : ''
  const searchValue = structured ? filter : legacyField || filter
  if (searchValue) filters.set('search', searchValue)

  let since: string | undefined
  let until: string | undefined
  if (scope === 'custom' && savedFrom && savedTo) {
    const start = new Date(savedFrom)
    const end = new Date(savedTo)
    if (end > start) {
      since = start.toISOString()
      until = end.toISOString()
    }
  } else if (scope === 'today' || scope === 'yesterday') {
    const start = new Date()
    start.setHours(0, 0, 0, 0)
    if (scope === 'yesterday') {
      until = start.toISOString()
      start.setDate(start.getDate() - 1)
    }
    since = start.toISOString()
  }
  const validRange = scope !== 'custom' || !!since
  if (since) filters.set('since', since)
  if (until) filters.set('until', until)
  const usingMerged = canPage && (!followMode || structured || queriedNodes.length > 1)
  const incompatibleObject = (kind === 'worker' && !!service) || (object === 'upstream' && kind !== 'access')
  const canQuery = online && !incompatibleObject && (usingMerged || !!path)
  const querying = submitted && canQuery && validRange
  const merged: LogQuery | undefined = submitted && validRange && !incompatibleObject && usingMerged ? {
    nodeIds: queryNodes, kind, siteId: service || undefined,
    limit: logsPerPage, since, until, currentFile: scope === 'current',
    search: searchValue || undefined, preset: kind === 'access' && preset !== 'all' ? preset : undefined,
    status: kind === 'access' && exactStatus ? Number(exactStatus) : undefined,
    hosts: structured && host ? [host] : undefined,
    methods: kind === 'access' && methods.length > 0 ? methods : undefined,
    statusClasses: kind === 'access' && classes.length ? classes : undefined,
    client: client || undefined,
    pathPrefix: structured ? requestPath || undefined : undefined,
    requestId: requestID || undefined,
    upstream: upstream || undefined, upstreamId: upstreamId || undefined,
    minDurationMs: minDuration || undefined,
    blocked: blocked || undefined,
  } : undefined
  const recent = useLogRows(querying && !usingMerged ? path : '', filters.toString(), range, logsPerPage, online, following)
  const pages = useLogPages(merged, scope === 'range' ? range : undefined, following, online)
  const logs = usingMerged ? pages : recent
  const upstreams = useResource((signal) => object === 'upstream'
    ? request<Upstream[]>('/upstreams', 'GET', undefined, signal) : Promise.resolve([]), [object])
  const domains = (siteCatalog.data || []).flatMap((s) => s.domains.map((name) => ({ id: s.id, name })))
  const resultsEnd = useRef<HTMLDivElement>(null)
  const resultsStart = useRef<HTMLDivElement>(null)
  const [seen, setSeen] = useState(0)
  const [pausedRows, setPausedRows] = useState<typeof logs.data>()
  const followRows = useRef(logs.data)
  const followCount = useRef(pages.added)
  const wasPinned = useRef(false)
  followRows.current = logs.data
  followCount.current = pages.added
  useEffect(() => {
    setSeen(0)
    setPausedRows(undefined)
    wasPinned.current = false
    if (!following || !resultsEnd.current) return
    const observer = new IntersectionObserver(([entry]) => {
      if (entry.isIntersecting) {
        wasPinned.current = true
        setSeen(followCount.current)
        setPausedRows(undefined)
      } else if (wasPinned.current) {
        setPausedRows((current) => current || followRows.current)
      }
    })
    observer.observe(resultsEnd.current)
    return () => observer.disconnect()
  }, [following, pages.key, path, filters.toString()])
  useEffect(() => {
    if (following && !pausedRows && pages.added > 0) {
      resultsEnd.current?.scrollIntoView({ block: 'nearest' })
      setSeen(pages.added)
    }
  }, [following, pages.added, pausedRows])
  const orderedRows = useMemo(
    () => (querying ? pausedRows || logs.data || [] : []).slice().sort((a, b) =>
      following ? Date.parse(a.time) - Date.parse(b.time) : Date.parse(b.time) - Date.parse(a.time)),
    [logs.data, following, pausedRows, querying],
  )

  const displayRows = useMemo(() => {
    if (paged || kind !== 'access' || preset === 'all') return orderedRows
    if (preset === 'errors') return orderedRows.filter((r) => (r.status || 0) >= 400)
    if (preset === '5xx') return orderedRows.filter((r) => (r.status || 0) >= 500)
    return orderedRows.filter((r) => (r.durationMs || 0) >= 1000)
  }, [orderedRows, kind, preset, paged])

  const summary = useMemo(() => {
    let s2 = 0,
      s3 = 0,
      s4 = 0,
      s5 = 0,
      so = 0,
      slow = 0,
      durSum = 0,
      durCnt = 0
    for (const r of displayRows) {
      const b = statusBucket(r.status)
      if (b === 's2') s2++
      else if (b === 's3') s3++
      else if (b === 's4') s4++
      else if (b === 's5') s5++
      else so++
      if (r.durationMs != null) {
        durSum += r.durationMs
        durCnt++
        if (r.durationMs >= 1000) slow++
      }
    }
    return { total: displayRows.length, s2, s3, s4, s5, so, slow, avgDur: durCnt ? durSum / durCnt : 0 }
  }, [displayRows])

  const empty = base.loading || siteCatalog.loading ? '正在读取机器与服务'
    : awaitingObject ? '请选择日志查询对象'
    : !queriedNodes.length ? (service ? '该服务尚未分配机器' : '先登记并接入机器')
    : !online ? '机器尚未在线，无法读取本机日志'
    : incompatibleObject ? '当前对象不支持此日志类型，请切换到机器或选择访问日志'
    : !canQuery ? '请选择一台机器查询日志'
    : !validRange ? '填写开始和结束时间后查询'
    : !submitted ? (followMode ? '选好条件后点击开始跟随' : '选好条件后点击查询')
    : paged && pages.notice ? pages.notice
    : '当前条件没有匹配的日志'

  const refresh = () => {
    base.reload()
    siteCatalog.reload()
    if (querying) {
      if (usingMerged) void pages.start()
      else recent.reload()
    }
  }

  function runQuery() {
    if (!canQuery) return
    const value = search.trim()
    const requestedStatus = kind === 'access' ? code.trim() : ''
    if (requestedStatus && !/^[1-5][0-9]{2}$/.test(requestedStatus)) {
      Message.error('请输入 100 到 599 之间的状态码')
      return
    }
    if (scope === 'custom' && !(new Date(to) > new Date(from))) {
      Message.error('请填写开始和结束时间，结束时间必须晚于开始时间')
      return
    }
    const custom = scope === 'custom' ? { logFrom: from, logTo: to } : {}
    updateParams({ ...custom, q: value,
      ...(requestedStatus !== exactStatus ? { status: requestedStatus, preset: undefined, logClasses: undefined } : {}),
      ...(value !== filter && value && !structured ? { logHost: undefined, ...(!embedded && { host: undefined }), logPath: undefined } : {}),
    })
    const nextKey = logQueryKey(new URLSearchParams(location.hash.split('?', 2)[1]), queryNodes)
    setSubmittedKey(nextKey)
    if (querying && submittedKey === nextKey) {
      if (usingMerged) void pages.start()
      else recent.reload()
    }
    setActive(undefined)
  }

  function applyStatus() {
    const value = code.trim()
    if ((!value || /^[1-5][0-9]{2}$/.test(value)) && value !== exactStatus) setStatus(value)
    else if (value !== exactStatus) setCode(exactStatus)
  }

  function applyField(field: 'logHost' | 'logPath', value: string) {
    setParams({ [field]: value, ...(!structured ? {
      [field === 'logHost' ? 'logPath' : 'logHost']: undefined,
      q: undefined,
    } : {}) })
  }

  function applyQuickKeyword(value?: string) {
    if (!value) return
    setSearch(value)
    setSubmittedKey(undefined)
    setActive(undefined)
  }

  function reset() {
    setSearch('')
    setCode('')
    setParams(clearLogFilters(!!embedded))
  }

  function pageControls(position: 'top' | 'bottom') {
    function turn(index: number) {
      setActive(undefined)
      pages.turn(index)
      if (position === 'bottom') resultsStart.current?.scrollIntoView({ block: 'start' })
    }
    const disabled = !pages.ready || pages.loading || !online
    return <nav className={'log-page-bar' + (position === 'bottom' ? ' log-page-bar-bottom' : '')}
      aria-label={position === 'top' ? '日志分页' : '日志页尾分页'}>
      <div className="log-page-caption">
        <span className="hint" role={position === 'top' ? 'status' : undefined}>
          {pages.progress
            ? `正在查询第 ${pages.progress.index + 1} 页 · 已找到 ${pages.progress.count} / ${logsPerPage} 条`
            : `第 ${pages.index + 1} 页 · ${pages.ready ? displayRows.length + ' 条 · ' : ''}每页 ${logsPerPage} 条`}
          {pages.ready && pages.notice && ' · ' + pages.notice}
        </span>
        {position === 'top' && (pages.scannedUntil || !!pages.scannedBytes) && <span className="log-secondary"
          title="本次查询在所选机器上读取的本地日志总量">
          {pages.scannedUntil && '扫描至 ' + new Date(pages.scannedUntil).toLocaleString('zh-CN', { hour12: false })}
          {!!pages.scannedBytes && (pages.scannedUntil ? ' · ' : '已扫描 ') + bytes(pages.scannedBytes)}
        </span>}
      </div>
      <div className="actions">
        {pages.progress && <Button size="small" onClick={pages.stop}>停止查询</Button>}
        <Button size="small" disabled={disabled || !pages.index} onClick={() => turn(0)}>第一页</Button>
        <Button size="small" disabled={disabled || !pages.index} onClick={() => turn(pages.index - 1)}>上一页</Button>
        <Button size="small" disabled={disabled || !pages.more} onClick={() => turn(pages.index + 1)}>下一页</Button>
      </div>
    </nav>
  }

  function changeObject(value: string) {
    setParams({ logObject: value, scope: undefined, service: undefined, host: undefined, logHost: undefined, node: undefined,
      logNodes: undefined, logUpstream: undefined, upstreamId: undefined })
  }

  function logTime(value: string) {
    const date = new Date(value)
    if (date.toDateString() === new Date().toDateString()) return date.toLocaleTimeString('zh-CN', { hour12: false })
    return time(value)
  }

  const access = kind === 'access'
  const show = (column: string) => !hiddenColumns.includes(column)
  const machine = (row: LogRow) => nodes.find((n) => n.id === row.nodeId)?.name || node?.name
  const columnOptions = access
    ? ['请求地址', '域名', '状态码', '耗时', '字节', '来源 IP', '机器', 'UA', '上游']
    : ['机器']

  function filterIP(value: string) {
    if (structured) setParams({ logIP: value })
    else applyQuickKeyword(value)
  }

  const logColumns: Column<LogRow>[] = [
    {
      title: '时间', width: 94, className: 'log-time-column',
      cell: (row) => {
        const stamp = new Date(row.time)
        return <time className="log-cell-stack num-cell" dateTime={row.time} title={time(row.time)}>
          <span>{stamp.toLocaleTimeString('zh-CN', { hour12: false })}</span>
          {stamp.toDateString() !== new Date().toDateString() &&
            <small className="log-secondary">{stamp.toLocaleDateString('zh-CN')}</small>}
        </time>
      },
    },
    {
      title: access ? '请求' : '消息', className: 'log-request-column',
      cell: (row) => {
        const hostLabel = row.host || siteCatalog.data?.find((site) => site.id === row.siteId)?.name
        return <div className="log-cell-stack log-request-cell">
          {(!access || show('请求地址')) && <div className="log-inline">
            {row.method && <span className="log-method">{row.method}</span>}
            <button type="button" className={'log-chip-btn log-clip ' + (row.path ? 'mono' : '')}
              title={logAddress(row) || row.message} onClick={() => setActive(row)}>
              {row.path || row.message || '—'}
            </button>
            {row.path && <button type="button" className="log-filter-icon"
              aria-label={'按路径筛选 ' + row.path} title="按路径筛选"
              onClick={() => applyField('logPath', row.path!)}><IconFilter /></button>}
          </div>}
          {access && show('域名') && hostLabel && <div className="log-inline log-secondary">
            <button type="button" className="log-chip-btn log-clip" title={hostLabel}
              onClick={() => row.host ? applyField('logHost', row.host) : setActive(row)}>{hostLabel}</button>
          </div>}
        </div>
      },
    },
    ...(access ? [
      ...(show('状态码') ? [{
        title: '状态', width: 78, className: 'log-status-column',
        cell: (row: LogRow) => row.status ? <div className="log-cell-stack">
          <button type="button" className="log-chip-btn num-cell" title={'按状态码 ' + row.status + ' 筛选'}
            onClick={() => setStatus(String(row.status))}>
            <Chip tone={row.status >= 500 ? 'bad' : row.status >= 400 ? 'warn' : row.status >= 300 ? 'neutral' : 'good'}>{row.status}</Chip>
          </button>
          {(row.blockedBy || row.protection) && <small className="log-secondary">已拦截</small>}
          {row.rateStatus === 'REJECTED_DRY_RUN' && <small className="log-secondary">限流观察</small>}
          {row.rateStatus === 'REJECTED' && <small className="log-secondary">已限流</small>}
        </div> : '—',
      }] : []),
      ...(show('耗时') || show('字节') ? [{
        title: show('耗时') ? show('字节') ? '耗时 / 大小' : '耗时' : '大小',
        width: 106, className: 'log-metrics-column',
        cell: (row: LogRow) => <div className="log-cell-stack num-cell">
          {show('耗时') && <span className={(row.durationMs || 0) >= 1000 ? 'danger-text' : undefined}>
            {row.durationMs == null ? '—' : fmt(row.durationMs, 1) + ' ms'}
          </span>}
          {show('字节') && <span className={show('耗时') ? 'log-secondary' : undefined}>{bytes(row.bytes)}</span>}
        </div>,
      }] : []),
      ...(show('来源 IP') ? [{
        title: '来源 IP', width: '21%', className: 'log-source-column',
        cell: (row: LogRow) => {
          const sourceDetails = [row.location, show('机器') ? machine(row) : undefined].filter(Boolean).join(' · ')
          return <div className="log-cell-stack">
            {row.client ? <button type="button" className="log-chip-btn log-source-ip num-cell"
              aria-label={'按来源 IP 筛选 ' + row.client} title={row.client}
              onClick={() => filterIP(row.client!)}>{row.client}</button> : <span>—</span>}
            {sourceDetails && <small className="log-secondary log-clip" title={sourceDetails}>{sourceDetails}</small>}
          </div>
        },
      }] : []),
      ...(show('UA') ? [{
        title: 'UA', width: '14%', className: 'log-ua-column',
        cell: (row: LogRow) => {
          const ua = row.headers?.['User-Agent']
          return ua ? <button type="button" className="log-chip-btn log-clip log-secondary" title={ua}
            onClick={() => setActive(row)}>{userAgentLabel(ua)}</button> : '—'
        },
      }] : []),
      ...(show('上游') ? [{
        title: '上游', width: 152, className: 'log-upstream-column',
        cell: (row: LogRow) => <span className="log-clip log-secondary" title={row.upstream}>{row.upstream || '—'}</span>,
      }] : []),
    ] : [{
      title: '级别', width: 82, className: 'log-status-column',
      cell: (row: LogRow) => row.level
        ? <Chip tone={row.level === 'error' || row.level === 'crit' ? 'bad' : 'neutral'}>{row.level}</Chip> : '—',
    }]),
    ...(show('机器') && (!access || !show('来源 IP')) ? [{
      title: '机器', width: '18%', className: 'log-source-column',
      cell: (row: LogRow) => <span className="log-clip log-secondary" title={machine(row)}>{machine(row) || '—'}</span>,
    }] : []),
    {
      title: '操作', width: 58, className: 'log-actions-column',
      cell: (row) => <RowMenu items={[
        { label: '查看详情', run: () => setActive(row) },
        ...(row.kind === 'access' && row.client
          ? [{ label: '封禁来源 IP', danger: true, run: () => setBlock(row) }] : []),
      ]} />,
    },
  ]

  return (
    <>
      {!embedded && <Heading title="日志中心">
        <Refresh click={refresh} loading={querying && logs.loading && !logs.data} />
      </Heading>}
      <ErrorBox error={base.error || siteCatalog.error || (querying ? logs.error || pages.statsError : '')} />
      <Panel title="查询条件" tools={<Button onClick={reset}>重置</Button>}>
        <FilterBar>
          {!embedded && <Field label="对象">
            <Select aria-label="对象" showSearch allowClear placeholder="选择查询对象" value={object || undefined}
              onChange={(value) => changeObject(value || '')} options={[
                { value: 'node', label: '机器' }, { value: 'service', label: '服务' },
                { value: 'domain', label: '域名' }, { value: 'upstream', label: '上游' },
                { value: 'all', label: '全部流量' },
              ]} />
          </Field>}
          {object === 'service' && !embedded && <Field label="服务">
            <Select aria-label="服务" showSearch allowClear placeholder="选择服务" value={service || undefined}
              onChange={(value) => setService(value || '')}
              options={siteCatalog.data?.map((s) => ({ value: s.id, label: s.name })) || []} />
          </Field>}
          {object === 'domain' && !embedded && <Field label="域名">
            <Select aria-label="域名" showSearch allowClear placeholder="选择域名" value={service && host ? service + '/' + host : undefined}
              onChange={(value) => {
                const choice = domains.find((d) => d.id + '/' + d.name === value)
                setService(choice?.id, choice?.name)
              }} options={domains.map((d) => ({ value: d.id + '/' + d.name, label: d.name }))} />
          </Field>}
          {object === 'upstream' && <Field label="上游">
            <Select aria-label="上游" showSearch allowClear placeholder="选择上游" value={upstreamId || undefined}
              onChange={(value) => setParams({ scope: value ? 'upstream:' + value : undefined })}
              options={upstreams.data?.map((item) => ({ value: item.id, label: item.name })) || []} />
          </Field>}
          {object === 'node' && !embedded && <Field label="机器">
            <Select aria-label="机器" showSearch allowClear placeholder="选择机器" value={nodeId || undefined}
              onChange={(value) => setParams({ scope: value ? 'node:' + value : undefined, node: undefined })}
              options={machineOptions} />
          </Field>}
          <Field label="日志类型">
            <select value={kind} onChange={(e) => setKind(e.target.value)}>
              <option value="access">访问日志</option><option value="error" disabled={object === 'upstream'}>错误日志</option><option value="worker" disabled={!!service || object === 'upstream'}>接入程序日志（按机器）</option>
            </select>
          </Field>
          <Field label="时间范围">
            <select value={scope === 'range' ? String(range) : scope} onChange={(e) => {
              const value = e.target.value
              if (Number(value)) setParams({ minutes: Number(value), logScope: 'range' })
              else setParams({ logScope: value, minutes: undefined, follow: value === 'today' ? params.get('follow') || undefined : undefined })
            }}>
              <option value="today">今天</option>
              <optgroup label="相对时间">{logWindows.map(([v, l]) => <option value={v} key={v}>{l}</option>)}</optgroup>
              {canPage && !followMode && <optgroup label="日历">
                <option value="yesterday">昨天</option><option value="custom">自定义时间段</option>
                <option value="retained">全部保留日志</option>
                {scope === 'current' && <option value="current">当前日志文件</option>}
              </optgroup>}
            </select>
          </Field>
          <Field label="关键词（全文匹配）">
            <div className="input-action">
              <input aria-label="日志关键词" placeholder="路径、IP、Request ID…" value={search}
                onChange={(e) => { setSearch(e.target.value); setSubmittedKey(undefined) }}
                onKeyDown={(e) => { if (e.key === 'Enter') runQuery() }} />
              <Button type="primary" disabled={!canQuery} onClick={() => runQuery()}>{followMode ? '开始跟随' : '查询'}</Button>
            </div>
          </Field>
          <Button onClick={() => setShowMore((enabled) => !enabled)} aria-expanded={showMore}>更多筛选</Button>
        </FilterBar>
        {service && scopedNodes.length > 1 && <div className="log-machines">
          <Field label="机器">
            <Select aria-label="机器" mode="multiple" showSearch allowClear placeholder="全部绑定机器"
              value={nodeId ? [nodeId] : selected}
              onChange={(ids) => setParams({ node: undefined, logNodes: ids.join(',') })}
              options={machineOptions} />
          </Field>
        </div>}
        {(host || requestPath || requestID || client || upstream || blocked || minDuration > 0 || methods.length || classes.length || filter) && <div className="actions gap-top" aria-label="当前筛选">
          {host && (embedded?.host ? <Chip>{host}</Chip> : <LinkButton onClick={() => setParams({ logHost: undefined, host: undefined })}>域名 {host} ×</LinkButton>)}
          {requestPath && <LinkButton onClick={() => setParams({ logPath: undefined })}>路径 {requestPath} ×</LinkButton>}
          {requestID && <LinkButton onClick={() => setParams({ logRequestID: undefined })}>Request ID {requestID} ×</LinkButton>}
          {client && <LinkButton onClick={() => setParams({ logIP: undefined })}>客户端 {client} ×</LinkButton>}
          {upstream && <LinkButton onClick={() => setParams({ logUpstream: undefined })}>上游 {upstream} ×</LinkButton>}
          {blocked && <LinkButton onClick={() => setParams({ logBlocked: undefined })}>仅封禁 ×</LinkButton>}
          {!!minDuration && <LinkButton onClick={() => setParams({ logDuration: undefined })}>耗时 ≥ {minDuration} ms ×</LinkButton>}
          {!!methods.length && <LinkButton onClick={() => setParams({ logMethods: undefined })}>{methods.join('、')} ×</LinkButton>}
          {!!classes.length && <LinkButton onClick={() => setParams({ logClasses: undefined })}>{classes.map((c) => c + 'xx').join('、')} ×</LinkButton>}
          {filter && <LinkButton onClick={() => setParams({ q: undefined })}>关键词 {filter} ×</LinkButton>}
          {!structured && legacyField && <span className="hint">按日志字段精确匹配</span>}
        </div>}
        {showMore && <div className="filter-grid gap-top">
          {kind === 'access' && <Field label="状态分类">
            <div className="actions">
              {[2, 3, 4, 5].map((n) => <label className="check" key={n}>
                <input type="checkbox" checked={classes.includes(n)} onChange={(e) => setParams({
                  logClasses: (e.target.checked ? [...classes, n] : classes.filter((v) => v !== n)).join(','),
                  preset: undefined, status: undefined,
                })} /> {n}xx
              </label>)}
            </div>
          </Field>}
          {kind === 'access' && <Field label="请求方法">
            <div className="actions">
              {['GET', 'POST', 'PUT', 'DELETE', 'HEAD', 'PATCH', 'OPTIONS'].map((method) => <label className="check" key={method}>
                <input type="checkbox" checked={methods.includes(method)} onChange={(e) => setParams({
                  logMethods: (e.target.checked ? [...methods, method] : methods.filter((v) => v !== method)).join(','),
                })} /> {method}
              </label>)}
            </div>
          </Field>}
          {kind !== 'worker' && <>
          {!embedded?.host && <LogFilterInput label="域名" value={host} save={(v) => applyField('logHost', v)} />}
          <LogFilterInput label="路径前缀" value={requestPath} save={(v) => applyField('logPath', v)} />
          <LogFilterInput label="客户端 IP / CIDR" value={client} save={(logIP) => setParams({ logIP })} />
          <LogFilterInput label="Request ID" value={requestID} save={(logRequestID) => setParams({ logRequestID })} />
          </>}
          {kind === 'access' && <>
            <LogFilterInput label="耗时 ≥（ms）" value={minDuration ? String(minDuration) : ''} number save={(logDuration) => setParams({ logDuration })} />
            <label className="check"><input type="checkbox" checked={blocked}
              onChange={(e) => setParams({ logBlocked: e.target.checked ? 1 : undefined })} /> 仅看被封禁请求</label>
          </>}
        </div>}
        {scope === 'custom' && <div className="log-filter-bar gap-top">
          <Field label="开始时间"><input type="datetime-local" step={1} value={from} onChange={(e) => { setFrom(e.target.value); setSubmittedKey(undefined) }}
            onKeyDown={(e) => { if (e.key === 'Enter') runQuery() }} /></Field>
          <Field label="结束时间"><input type="datetime-local" step={1} value={to} onChange={(e) => { setTo(e.target.value); setSubmittedKey(undefined) }}
            onKeyDown={(e) => { if (e.key === 'Enter') runQuery() }} /></Field>
        </div>}
        {scope === 'range' && <p className="hint">按所选时间查找，仅能读取机器上仍保留的日志。已轮转清理的记录无法回溯。</p>}
      </Panel>

      <Panel
        title="日志记录"
        tools={
          <>
            <Segments
              value={viewMode}
              onChange={setViewMode}
              items={[
                ['table', '表格'],
                ['stream', paged ? '文本' : '终端流'],
              ]}
            />
            <div className="segments" role="group" aria-label="日志读取模式">
              <button type="button" className={!followMode ? 'selected' : ''} aria-pressed={!followMode}
                onClick={() => { setActive(undefined); setParams({ follow: undefined }) }}>历史查询</button>
              <button type="button" className={followMode ? 'selected' : ''} aria-pressed={followMode} disabled={!supportsFollow}
                onClick={() => { setActive(undefined); setParams({ follow: 1, logScope: scope === 'range' ? 'range' : 'today' }) }}>实时跟随</button>
            </div>
          </>
        }
        flush
      >
        <div className="panel-toolbar log-result-tools">
          <Field label="精确状态码"><input aria-label="HTTP 状态码" disabled={kind !== 'access'}
            placeholder="例如 502" inputMode="numeric" maxLength={3} value={code}
            onChange={(e) => { setCode(e.target.value); setSubmittedKey(undefined) }} onBlur={applyStatus}
            onKeyDown={(e) => { if (e.key === 'Enter') runQuery() }} /></Field>
          {paged && kind === 'access' && <Button onClick={pages.summarize}
            disabled={!pages.ready || pages.loading} loading={pages.statsLoading}>统计时间范围</Button>}
          {!embedded && <><Button onClick={() => setViewName('')}>保存当前筛选</Button>
            {!!Object.keys(savedViews).length && <select aria-label="已保存视图" value="" onChange={(e) => {
              if (savedViews[e.target.value]) { setSubmittedKey(undefined); location.hash = savedViews[e.target.value] }
            }}>
              <option value="">已保存视图</option>
              {Object.keys(savedViews).map((name) => <option key={name}>{name}</option>)}
            </select>}</>}
          {viewMode === 'table' && <Collapsible className="log-options" title="显示列">
            <div className="actions gap-top">{columnOptions.map((column) =>
              <label key={column} className="check"><input type="checkbox" checked={!hiddenColumns.includes(column)}
                onChange={(e) => {
                  const next = e.target.checked ? hiddenColumns.filter((name) => name !== column) : [...hiddenColumns, column]
                  setHiddenColumns(next); localStorage.setItem('ngp-log-columns', JSON.stringify(next))
                }} /> {column}</label>)}</div>
          </Collapsible>}
        </div>
        {!!pages.missing?.length && <p className="note log-follow-note">部分机器未返回日志 · {pages.missing.map((item) =>
          (nodes.find((n) => n.id === item.nodeId)?.name || item.nodeId) + '（' + item.error + '）').join('、')}</p>}
        {pages.stats && kind === 'access' && <div className="panel-toolbar num-cell">
          <span>范围统计 · {pages.stats.partial ? '约 ' : ''}{fmt(pages.stats.total)} 条</span>
          <span>2xx {fmt(pages.stats['2xx'])} · 3xx {fmt(pages.stats['3xx'])} · 4xx {fmt(pages.stats['4xx'])} · 5xx {fmt(pages.stats['5xx'])}</span>
          <span>慢请求 {fmt(pages.stats.slow)} · 平均 {fmt(pages.stats.avg, 1)} ms · p95 {fmt(pages.stats.p95, 1)} ms</span>
          <span>扫描 {bytes(pages.stats.scannedBytes)}{pages.stats.first && pages.stats.last ? ' · ' + logTime(pages.stats.first) + '–' + logTime(pages.stats.last) : ''}</span>
        </div>}
        {kind === 'access' && (
          <div className="log-summary-bar">
            <div className="actions">
              <FilterPills label="快捷状态筛选" value={exactStatus || classes.length ? '' : preset}
                onChange={(value) => { if (value) setPreset(value) }} items={[
                  ['all', '全部'], ['errors', '异常 4xx+5xx', { danger: summary.s4 + summary.s5 > 0 }],
                  ['5xx', '仅 5xx', { danger: summary.s5 > 0 }], ['slow', '慢请求 ≥1s'],
                ]} />
              {preset === '5xx' && !usingMerged && <span className="hint">按机器最近返回的日志筛选</span>}
              {summary.total > 0 && (
                <span className="hint push-right num-cell">
                  平均耗时 {fmt(summary.avgDur, 1)} ms
                </span>
              )}
            </div>
            {summary.total > 0 && (
              <>
                <div className="log-ratio-track" aria-label="状态码分布">
                  {(['s2', 's3', 's4', 's5', 'so'] as const).map((k) => {
                    const count = summary[k]
                    if (!count) return null
                    return (
                      <div
                        key={k}
                        className={'log-ratio-seg ' + k}
                        style={{ width: `${(count / summary.total) * 100}%` }}
                        title={`${k.toUpperCase()}: ${count}`}
                      />
                    )
                  })}
                </div>
                <div className="log-meta-row num-cell">
                  <span>{following ? '当前' : '本页'} {summary.total} 条</span>
                  <span>2xx: {summary.s2}</span>
                  <span>3xx: {summary.s3}</span>
                  <span>4xx: {summary.s4}</span>
                  <span className={summary.s5 > 0 ? 'danger-text' : ''}>5xx: {summary.s5}</span>
                </div>
              </>
            )}
          </div>
        )}

        <div ref={resultsStart} className="log-results-start" />
        {querying && paged && pageControls('top')}
        {following && <div className="log-page-bar">
          <span className="hint" role="status">{usingMerged && pages.more ? '追赶中' : '实时跟随'} · 显示最近 {logsPerPage} 条
            {!!logs.data?.length && ' · 最新记录 ' + time(logs.data[logs.data.length - 1].time)}</span>
          {usingMerged && pages.more && <LinkButton onClick={pages.jumpToLatest}>跳到最新（跳过积压记录）</LinkButton>}
          <LinkButton onClick={() => setParams({ follow: undefined })}>查看历史并翻页</LinkButton>
        </div>}

        {paged && pages.gap && (
          <p className="note log-follow-note" role="status">部分查询时的日志已轮转清理或截断。当前页只显示仍可读取的记录。</p>
        )}
        {online && !canPage && !supportsFollow && (
          <p className="note log-follow-note">当前机器支持手动查询。升级后可开启实时跟随。</p>
        )}
        {following && !online && (
          <p className="note log-follow-note">实时跟随已暂停，机器恢复在线后继续读取。</p>
        )}
        {following && logs.gap && (
          <p className="note log-follow-note" role="status">
            日志轮转或截断导致部分旧记录无法读取，已继续跟随可用记录。
          </p>
        )}

        {viewMode === 'stream' ? (
          displayRows.length ? (
            <div className="log-stream" role={following ? 'log' : 'region'} aria-label="日志文本">
              {displayRows.map((r) => (
                <div
                  key={r.rowId}
                  className="log-stream-row"
                  onClick={() => setActive(r)}
                  title="点击查看完整日志详情"
                >
                  <span className="log-stream-time">{logTime(r.time)}</span>
                  <span className={'log-stream-status ' + statusBucket(r.status)}>
                    {r.status || r.level || r.kind}
                  </span>
                  <span className="log-stream-host">
                    {r.host || siteCatalog.data?.find((s) => s.id === r.siteId)?.name || '—'}
                  </span>
                  <span className="log-stream-msg">
                    {[r.method, logAddress(r)].filter(Boolean).join(' ') || r.message || '—'}
                  </span>
                  <span className="log-stream-dur">
                    {r.durationMs == null ? '—' : fmt(r.durationMs, 1) + ' ms'}
                  </span>
                </div>
              ))}
            </div>
          ) : (
            <div className="panel-body">
              <p className="hint">{querying && logs.loading ? '正在读取日志…' : empty}</p>
            </div>
          )
        ) : (
          <Grid
            className="log-table log-inventory"
            rows={displayRows}
            rowKey={(r) => String(r.rowId)}
            loading={querying && logs.loading && (paged || !logs.data)}
            empty={empty}
            paginate={false}
            columns={logColumns}
          />
        )}
        {paged && pages.ready && displayRows.length > 0 && pageControls('bottom')}
        {following && pages.added > seen && <div className="panel-toolbar">
          <LinkButton onClick={() => {
            setPausedRows(undefined)
            resultsEnd.current?.scrollIntoView({ block: 'end' })
            setSeen(pages.added)
          }}>有 {pages.added - seen} 条新记录 ↓</LinkButton>
        </div>}
        {following && <div ref={resultsEnd} className="log-follow-end" aria-hidden="true" />}
      </Panel>

      {viewName !== undefined && <FormDialog title="保存日志视图" close={() => setViewName(undefined)} submit={async () => {
        const name = viewName.trim()
        if (!name) throw Error('请填写视图名称')
        const next = { ...savedViews, [name]: location.hash }
        localStorage.setItem('ngp-log-views', JSON.stringify(next))
        setSavedViews(next); setViewName(undefined)
      }}><Field label="视图名称"><input required value={viewName} onChange={(e) => setViewName(e.target.value)} /></Field></FormDialog>}

      {active && (
        <Sheet title="日志详情" close={() => setActive(undefined)}>
          <Panel
            title="结构化字段"
            tools={
              <div className="actions">
                {active.client && (
                  <LinkButton onClick={() => filterIP(active.client!)}>同 IP 全部请求</LinkButton>
                )}
                {active.kind === 'access' && active.client && (
                  <LinkButton onClick={() => setBlock(active)}>封禁</LinkButton>
                )}
                {active.path && <LinkButton onClick={() => applyField('logPath', active.path!)}>按路径查看</LinkButton>}
                {active.siteId && active.host && <a className="link-button" href={routeURL('domains/detail', {
                  site: active.siteId, host: active.host, from: location.hash,
                })}>打开域名详情</a>}
                {active.requestId && (
                  <LinkButton onClick={() => structured ? setParams({ logRequestID: active.requestId }) : applyQuickKeyword(active.requestId)}>
                    按 Request ID 追踪
                  </LinkButton>
                )}
              </div>
            }
          >
            <Details
              items={[
                ['记录时间', time(active.time)],
                ['机器', nodes.find((n) => n.id === active.nodeId)?.name || node?.name],
                ['类型', active.kind],
                ['域名', active.host],
                ['请求地址', <span className="mono log-field">{logAddress(active) || '—'}</span>],
                ['请求方法', active.method],
                ['请求 ID', <span className="mono">{active.requestId || '—'}</span>],
                ['客户端 IP', <span className="mono">{active.client || '—'}</span>],
                ['透传 IP', <span className="mono">{forwardedIP(active) || '—'}</span>],
                ['IP 地理位置', active.location || '—'],
                ['直连对端 IP', <span className="mono">{active.peer || active.client || '—'}</span>],
                ['HTTP 协议', active.httpProtocol],
                ['HTTP 状态', active.status],
                ['封禁规则', active.blockedBy],
                ['HTTP 防护命中', protectionReason(active.protection)],
                ['请求限流', active.rateStatus === 'REJECTED_DRY_RUN' ? '仅观察 · 已超限' : active.rateStatus === 'REJECTED' ? '已拦截' : active.rateStatus === 'PASSED' ? '已通过' : undefined],
                ['上游', <span className="mono">{active.upstream || '—'}</span>],
                ['配置版本', active.revision],
                ['响应字节', bytes(active.bytes)],
                ['级别', active.level],
                ['耗时（ms）', active.durationMs],
              ]}
            />
          </Panel>
          {active.kind === 'access' && (
            <Panel title="请求头">
              {active.headers && Object.keys(active.headers).length ? (
                <Details items={Object.entries(active.headers).map(([key, value]) => [
                  key, <span className="mono log-field">{value}</span>,
                ])} />
              ) : (
                <p className="hint">此条日志没有记录可展示的请求头。</p>
              )}
              <p className="hint">转发来源头展示的是收到的内容。实际采用的来源见上方客户端 IP。经 CDN 回源时请核对封禁对象。</p>
            </Panel>
          )}
          {active.message && (
            <Panel title="原始消息">
              <pre>{active.message}</pre>
            </Panel>
          )}
        </Sheet>
      )}
      {(displayRows.some((row) => row.locationSource === 'db-ip') || active?.locationSource === 'db-ip') && (
        <small className="hint"><a href="https://db-ip.com/" target="_blank" rel="noreferrer">IP Geolocation by DB-IP</a></small>
      )}
      {(displayRows.some((row) => row.locationSource === 'maxmind') || active?.locationSource === 'maxmind') && (
        <small className="hint"><a href="https://www.maxmind.com/" target="_blank" rel="noreferrer">IP 地理位置由 MaxMind 提供</a></small>
      )}
      <a className="link-button" href="#alerts?tab=settings&section=logs">更新 IP 地理位置库</a>
      {block?.client && (
        <BlockIP client={block.client} peer={block.peer} headers={block.headers} host={block.host} siteId={block.siteId} path={block.path} status={block.status}
          close={() => setBlock(undefined)} />
      )}
    </>
  )
}
