import { useEffect, useMemo, useRef, useState } from 'react'
import { Button, Message } from '@arco-design/web-react'
import { IconDownload, IconFilter } from '@arco-design/web-react/icon'
import { fmt, ident, request, time, useResource } from './api'
import { bytes } from './models'
import BlockIP from './BlockIP'
import { useLogRows } from './log-follow'
import { useLogPages } from './log-page'
import type { LogQuery } from './log-page'
import type { LogRow, NodeRow, Site, Upstream } from './models'
import {
  Chip,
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
  Segments,
  Sheet,
} from './ui'

type QuickPreset = 'all' | 'errors' | '5xx' | 'slow'
const logWindows = [
  [15, '近 15 分钟'], [60, '近 1 小时'], [1440, '近 24 小时'],
  [10080, '近 7 天'], [43200, '近 30 天'],
] as const
const pageSizes = [10, 15, 25, 50, 100]
import type { Column } from './ui'
import { routeURL, useHashRoute } from './router'
const logRange = (query: URLSearchParams) => logWindows.find(([n]) => n === Number(query.get('minutes')))?.[0] || 60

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

export interface LogScope {
  kind: 'service' | 'domain' | 'node'
  id: string
  host?: string
}

export default function Logs({ scope: embedded }: { scope?: LogScope } = {}) {
  const { params, setParams } = useHashRoute()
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
  const limit = Number(params.get('limit')) || (preset === '5xx' ? 500 : 100)
  const viewMode = params.get('view') === 'stream' ? 'stream' : 'table'
  const setNode = (node: string) => setParams({ node, logNodes: undefined })
  const setKind = (kind: string) => setParams({ kind, preset: undefined, status: undefined })
  const setService = (id: string) => setParams({ service: undefined, scope: id ? 'service:' + id : undefined,
    logHost: undefined, host: undefined, node: undefined, logNodes: undefined })
  const setLimit = (limit: number) => setParams({ limit })
  const setStatus = (status: string) => setParams({ status, preset: undefined, logClasses: undefined })
  const setPreset = (preset: QuickPreset) => setParams({ preset: preset === 'all' ? undefined : preset, status: undefined, logClasses: undefined })
  const setViewMode = (view: 'table' | 'stream') => setParams({ view })
  const [search, setSearch] = useState(filter)
  const [code, setCode] = useState(exactStatus)
  const [viewName, setViewName] = useState<string>()
  const [savedViews, setSavedViews] = useState<Record<string, string>>(() => {
    try { return JSON.parse(localStorage.getItem('ngp-log-views') || '{}') } catch { return {} }
  })
  const [showMore, setShowMore] = useState(false)
  const [exportId, setExportId] = useState('')
  const [exportError, setExportError] = useState('')
  const [exportBusy, setExportBusy] = useState(false)
  const [exportPolling, setExportPolling] = useState(false)
  const [hiddenColumns, setHiddenColumns] = useState<string[]>(() => {
    try { return JSON.parse(localStorage.getItem('ngp-log-columns') || '[]') } catch { return [] }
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
  const awaitingObject = !embedded && ((objectDraft === 'service' && !service) || (objectDraft === 'domain' && (!service || !host)) ||
    (objectDraft === 'node' && !nodeId) || (objectDraft === 'upstream' && scopeKind !== 'upstream'))
  const scopedNodes = (service ? nodes.filter((n) => targetSite?.nodeIds?.includes(n.id)) : nodes)
    .filter((n) => n.status !== 'pending')
  const selected = (params.get('logNodes') || '').split(',').filter(Boolean)
  const queriedNodes = awaitingObject ? [] : scopedNodes.filter((n) => nodeId ? n.id === nodeId : !selected.length || selected.includes(n.id))
  const node = queriedNodes.length === 1 ? queriedNodes[0] : undefined
  const supportsFollow = queriedNodes.some((n) => n.capabilities?.includes('log-follow'))
  const canPage = queriedNodes.some((n) => n.capabilities?.includes('log-page'))
  const following = params.get('follow') === '1' && supportsFollow
  const paged = !following && canPage
  const scope = canPage ? params.get('logScope') || 'range' : 'range'
  const pageSize = pageSizes.includes(Number(params.get('pageSize'))) ? Number(params.get('pageSize')) : matchMedia('(max-width: 640px)').matches ? 10 : 15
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
  const usingMerged = canPage && (!following || structured || queriedNodes.length > 1)
  const merged: LogQuery | undefined = usingMerged && validRange ? {
    nodeIds: queriedNodes.map((n) => n.id).sort(), kind, siteId: service || undefined,
    limit: following ? 100 : pageSize, since, until, currentFile: scope === 'current',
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
  const recent = useLogRows(!usingMerged && validRange ? path : '', filters.toString(), range, limit, online, following)
  const pages = useLogPages(merged, scope === 'range' ? range : undefined, following)
  const logs = usingMerged ? pages : recent
  const object = embedded?.kind || objectDraft || scopeKind || (service ? host ? 'domain' : 'service' : nodeId ? 'node' : 'all')
  const upstreams = useResource((signal) => object === 'upstream'
    ? request<Upstream[]>('/upstreams', 'GET', undefined, signal) : Promise.resolve([]), [object])
  const domains = (siteCatalog.data || []).flatMap((s) => s.domains.map((name) => ({ id: s.id, name })))
  const resultsEnd = useRef<HTMLDivElement>(null)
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
  }, [following, filter, host, requestPath, exactStatus, preset, nodeId, service, kind])
  useEffect(() => {
    if (following && !pausedRows && pages.added > 0) {
      resultsEnd.current?.scrollIntoView({ block: 'nearest' })
      setSeen(pages.added)
    }
  }, [following, pages.added, pausedRows])
  const recentExport = useResource((signal) => exportId
    ? request<{ status: string; download?: string; rows: number; error?: string; partial?: boolean }>(
        '/logs/export/' + ident(exportId), 'GET', undefined, signal,
      ) : Promise.resolve(undefined), [exportId], exportPolling ? 1500 : 0)
  useEffect(() => { if (recentExport.error || (recentExport.data && recentExport.data.status !== 'running')) setExportPolling(false) }, [recentExport.data, recentExport.error])

  const orderedRows = useMemo(
    () => (pausedRows || logs.data || []).slice().sort((a, b) =>
      following ? Date.parse(a.time) - Date.parse(b.time) : Date.parse(b.time) - Date.parse(a.time)),
    [logs.data, following, pausedRows],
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
    : !validRange ? '填写开始和结束时间后查询'
    : paged && pages.scanLimited ? '这批日志没有匹配记录，可以继续向前查找'
    : '当前条件没有匹配的日志'

  const refresh = () => {
    base.reload()
    siteCatalog.reload()
    if (usingMerged) void pages.start()
    else recent.reload()
  }

  function runQuery(keyword = search) {
    const value = keyword.trim()
    if (scope === 'custom' && !(new Date(to) > new Date(from))) {
      Message.error('请填写开始和结束时间，结束时间必须晚于开始时间')
      return
    }
    const custom = scope === 'custom' ? { logFrom: from, logTo: to } : {}
    const changes = value !== filter || (scope === 'custom' && (from !== savedFrom || to !== savedTo))
    if (changes) setParams({ ...custom, q: value, ...(value && !structured ? { logHost: undefined, host: undefined, logPath: undefined } : {}) })
    else if (usingMerged) void pages.start()
    else recent.reload()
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
    runQuery(value)
  }

  function reset() {
    setSearch('')
    setCode('')
    setParams({ node: undefined, kind: undefined, service: undefined, scope: undefined, logObject: undefined,
      minutes: undefined, logScope: undefined, logHost: undefined, logPath: undefined, host: undefined,
      logFrom: undefined, logTo: undefined, status: undefined, q: undefined, preset: undefined,
      pageSize: undefined, limit: undefined, follow: undefined, view: undefined, logNodes: undefined,
      logClasses: undefined, logIP: undefined, logMethods: undefined, logRequestID: undefined,
      logDuration: undefined, logUpstream: undefined, logBlocked: undefined, upstreamId: undefined })
  }

  function download(content: string, type: string, extension: string) {
    const blob = new Blob([content], { type })
    const url = URL.createObjectURL(blob)
    const a = document.createElement('a')
    a.href = url
    a.download = `ngp-logs-${node?.name || 'machines'}-${kind}.${extension}`
    a.click()
    window.setTimeout(() => URL.revokeObjectURL(url), 1000)
  }

  function exportPageCSV() {
    const cell = (value: unknown) => {
      const text = String(value ?? '')
      const safe = /^[=+@-]/.test(text.trimStart()) || /^[\t\r\n]/.test(text) ? "'" + text : text
      return '"' + safe.replaceAll('"', '""') + '"'
    }
    const rows = displayRows.map((row) => [row.time, row.host, row.method, row.path, row.status,
      row.durationMs, row.bytes, row.client, row.upstream, nodes.find((n) => n.id === row.nodeId)?.name || node?.name,
      row.blockedBy, row.message].map(cell).join(','))
    download('\ufeff' + ['时间,域名,方法,路径,状态码,耗时,字节,客户端 IP,上游,机器,封禁规则,消息', ...rows].join('\r\n'),
      'text/csv;charset=utf-8', 'csv')
  }

  async function exportAll() {
    if (!merged || exportBusy) return
    setExportBusy(true)
    setExportError('')
    try {
      const receipt = await request<{ id: string }>('/logs/export', 'POST', {
        ...merged, since: scope === 'range' ? new Date(Date.now() - range * 60000).toISOString() : merged.since,
      })
      setExportId(receipt.id)
      setExportPolling(true)
    } catch (error) {
      setExportError(error instanceof Error ? error.message : String(error))
    } finally {
      setExportBusy(false)
    }
  }

  function changeObject(value: string) {
    setParams({ logObject: value === 'all' ? undefined : value, scope: undefined, service: undefined, host: undefined, logHost: undefined, node: undefined,
      logNodes: undefined, logUpstream: undefined, upstreamId: undefined })
  }

  function logTime(value: string) {
    const date = new Date(value)
    if (date.toDateString() === new Date().toDateString()) return date.toLocaleTimeString('zh-CN', { hour12: false })
    return time(value)
  }

  return (
    <>
      {!embedded && <Heading title="日志中心">
        <Refresh click={refresh} loading={logs.loading && !logs.data} />
      </Heading>}
      <ErrorBox error={base.error || siteCatalog.error || logs.error || exportError || recentExport.error || recentExport.data?.error} />
      <Panel title="查询条件" tools={<Button onClick={reset}>重置</Button>}>
        <FilterBar>
          {!embedded && <Field label="对象">
            <select value={object} onChange={(e) => changeObject(e.target.value)}>
              <option value="all">全部流量</option><option value="service">服务</option>
              <option value="domain">域名</option><option value="node">机器</option><option value="upstream">上游</option>
            </select>
          </Field>}
          {object === 'service' && !embedded && <Field label="服务">
            <select value={service} onChange={(e) => setService(e.target.value)}>
              <option value="">选择服务</option>
              {siteCatalog.data?.map((s) => <option key={s.id} value={s.id}>{s.name}</option>)}
            </select>
          </Field>}
          {object === 'domain' && !embedded && <Field label="域名">
            <select value={service && host ? service + '/' + host : ''} onChange={(e) => {
              const choice = domains.find((d) => d.id + '/' + d.name === e.target.value)
              setParams({ scope: choice ? 'domain:' + choice.id : undefined, logHost: choice?.name, host: undefined })
            }}>
              <option value="">选择域名</option>
              {domains.map((d) => <option key={d.id + '/' + d.name} value={d.id + '/' + d.name}>{d.name}</option>)}
            </select>
          </Field>}
          {object === 'upstream' && <Field label="上游">
            <select value={upstreamId} onChange={(e) => setParams({ scope: e.target.value ? 'upstream:' + e.target.value : undefined })}>
              <option value="">选择上游</option>
              {upstreams.data?.map((item) => <option key={item.id} value={item.id}>{item.name}</option>)}
            </select>
          </Field>}
          {object === 'node' && !embedded && <Field label="机器">
            <select value={nodeId} onChange={(e) => setParams({ scope: e.target.value ? 'node:' + e.target.value : undefined, node: undefined })}>
              <option value="">选择机器</option>
              {scopedNodes.map((n) => <option key={n.id} value={n.id}>{n.name}{n.status === 'online' ? '' : '（离线）'}</option>)}
            </select>
          </Field>}
          <Field label="日志类型">
            <select value={kind} onChange={(e) => setKind(e.target.value)}>
              <option value="access">访问日志</option><option value="error">错误日志</option><option value="worker">接入程序日志</option>
            </select>
          </Field>
          <Field label="时间范围">
            <select value={following ? 'follow' : scope === 'range' ? String(range) : scope} onChange={(e) => {
              const value = e.target.value
              if (value === 'follow') setParams({ follow: 1, logScope: undefined })
              else if (Number(value)) setParams({ minutes: Number(value), logScope: undefined, follow: undefined })
              else setParams({ logScope: value, follow: undefined })
            }}>
              {supportsFollow && <optgroup label="实时"><option value="follow">跟随最新</option></optgroup>}
              <optgroup label="相对时间">{logWindows.map(([v, l]) => <option value={v} key={v}>{l}</option>)}</optgroup>
              {canPage && <optgroup label="日历">
                <option value="today">今天</option><option value="yesterday">昨天</option><option value="custom">自定义时间段</option>
                <option value="retained">全部保留日志</option>
                {scope === 'current' && <option value="current">当前日志文件</option>}
              </optgroup>}
            </select>
          </Field>
          <Field label="关键词（全文匹配）">
            <div className="input-action">
              <input aria-label="日志关键词" placeholder="路径、IP、Request ID…" value={search}
                onChange={(e) => setSearch(e.target.value)}
                onKeyDown={(e) => { if (e.key === 'Enter') runQuery() }} />
              <Button type="primary" disabled={!online} onClick={() => runQuery()}>查询</Button>
            </div>
          </Field>
          <Button onClick={() => setShowMore((enabled) => !enabled)} aria-expanded={showMore}>更多筛选</Button>
        </FilterBar>
        {service && scopedNodes.length > 1 && <details className="log-machines">
          <summary>该服务跨 {scopedNodes.length} 台机器，当前显示 {node?.name || queriedNodes.length + ' 台'}，切换</summary>
          <div className="actions gap-top">
            <Button onClick={() => setNode('')}>全部机器</Button>
            {scopedNodes.map((n) => <label className="check" key={n.id}>
              <input type="checkbox" checked={queriedNodes.some((row) => row.id === n.id)} onChange={(e) => {
                const ids = queriedNodes.filter((row) => row.id !== n.id).map((row) => row.id)
                if (e.target.checked) ids.push(n.id)
                if (ids.length) setParams({ node: undefined, logNodes: ids.join(',') })
              }} /> {n.name}{n.status === 'online' ? '' : '（离线）'}
            </label>)}
          </div>
        </details>}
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
          {!embedded?.host && <LogFilterInput label="域名" value={host} save={(v) => applyField('logHost', v)} />}
          <LogFilterInput label="路径前缀" value={requestPath} save={(v) => applyField('logPath', v)} />
          <LogFilterInput label="客户端 IP / CIDR" value={client} save={(logIP) => setParams({ logIP })} />
          <LogFilterInput label="Request ID" value={requestID} save={(logRequestID) => setParams({ logRequestID })} />
          {kind === 'access' && <>
            <LogFilterInput label="耗时 ≥（ms）" value={minDuration ? String(minDuration) : ''} number save={(logDuration) => setParams({ logDuration })} />
            <label className="check"><input type="checkbox" checked={blocked}
              onChange={(e) => setParams({ logBlocked: e.target.checked ? 1 : undefined })} /> 仅看被封禁请求</label>
          </>}
        </div>}
        {scope === 'custom' && <div className="log-filter-bar gap-top">
          <Field label="开始时间"><input type="datetime-local" step={1} value={from} onChange={(e) => setFrom(e.target.value)}
            onKeyDown={(e) => { if (e.key === 'Enter') runQuery() }} /></Field>
          <Field label="结束时间"><input type="datetime-local" step={1} value={to} onChange={(e) => setTo(e.target.value)}
            onKeyDown={(e) => { if (e.key === 'Enter') runQuery() }} /></Field>
        </div>}
        {scope === 'retained' && pages.earliest && <p className="hint">可回溯到 {time(pages.earliest)}</p>}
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
            <label className="check">
              <input
                type="checkbox"
                checked={following}
                disabled={!supportsFollow}
                onChange={(e) => setParams({ follow: e.target.checked ? 1 : undefined, logScope: undefined })}
              />
              实时跟随
            </label>
          </>
        }
        flush
      >
        <div className="panel-toolbar log-result-tools">
          <Field label="精确状态码"><input aria-label="HTTP 状态码" disabled={kind !== 'access'}
            placeholder="例如 502" inputMode="numeric" maxLength={3} value={code}
            onChange={(e) => setCode(e.target.value)} onBlur={applyStatus}
            onKeyDown={(e) => { if (e.key === 'Enter') applyStatus() }} /></Field>
          {!following && <Field label={paged ? '每页条数' : '返回上限'}>
            <select value={paged ? pageSize : limit} onChange={(e) => {
              if (paged) setParams({ pageSize: Number(e.target.value) })
              else setLimit(Number(e.target.value))
            }}>
              {(paged ? pageSizes : [50, 100, 200, 500]).map((n) => <option key={n} value={n}>{n} 条</option>)}
            </select>
          </Field>}
          <details className="log-options">
            <summary><IconDownload /> 导出</summary>
            <div className="actions gap-top">
              <Button onClick={exportPageCSV} disabled={!displayRows.length}>当前页 CSV</Button>
              <Button onClick={exportAll} disabled={!merged || !online || recentExport.data?.status === 'running'}
                loading={exportBusy}>全部结果 CSV（最多 10,000 行）</Button>
              <Button disabled={!displayRows.length} onClick={() => download(JSON.stringify(displayRows, null, 2), 'application/json', 'json')}>JSON</Button>
            </div>
          </details>
          {exportId && (recentExport.data?.download
            ? <a href={recentExport.data.download} download>下载 CSV · {fmt(recentExport.data.rows)} 行{recentExport.data.partial ? '（部分结果）' : ''}</a>
            : recentExport.data?.status !== 'failed' && <span className="hint">正在导出 · {fmt(recentExport.data?.rows || 0)} 行</span>)}
          {!embedded && <><Button onClick={() => setViewName('')}>保存当前筛选</Button>
            {!!Object.keys(savedViews).length && <select aria-label="已保存视图" value="" onChange={(e) => {
              if (savedViews[e.target.value]) location.hash = savedViews[e.target.value]
            }}>
              <option value="">已保存视图</option>
              {Object.keys(savedViews).map((name) => <option key={name}>{name}</option>)}
            </select>}</>}
          {viewMode === 'table' && <details className="log-options"><summary>显示列</summary>
            <div className="actions gap-top">{['域名', '请求地址', '来源 IP', 'UA', '状态码', '耗时', '字节', '上游', '机器'].map((column) =>
              <label key={column} className="check"><input type="checkbox" checked={!hiddenColumns.includes(column)}
                onChange={(e) => {
                  const next = e.target.checked ? hiddenColumns.filter((name) => name !== column) : [...hiddenColumns, column]
                  setHiddenColumns(next); localStorage.setItem('ngp-log-columns', JSON.stringify(next))
                }} /> {column}</label>)}</div>
          </details>}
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
              <div className="filter-pills" role="group" aria-label="快捷状态筛选">
                {(
                  [
                    ['all', '全部'],
                    ['errors', '异常 4xx+5xx'],
                    ['5xx', '仅 5xx'],
                    ['slow', '慢请求 ≥1s'],
                  ] as const
                ).map(([k, label]) => (
                  <button
                    key={k}
                    type="button"
                    className={
                      'pill' +
                      (preset === k && !exactStatus && !classes.length ? ' active' : '')
                    }
                    onClick={() => setPreset(k)}
                  >
                    {label}
                  </button>
                ))}
              </div>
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
                  <span>本页 {summary.total} 条</span>
                  <span>2xx: {summary.s2}</span>
                  <span>3xx: {summary.s3}</span>
                  <span>4xx: {summary.s4}</span>
                  <span className={summary.s5 > 0 ? 'danger-text' : ''}>5xx: {summary.s5}</span>
                </div>
              </>
            )}
          </div>
        )}

        {paged && pages.data && (
          <div className="log-page-bar" aria-label="日志分页">
            <span className="hint" role="status">第 {pages.index + 1} 页 · {pages.data.length} 条</span>
            <div className="actions">
              <Button size="small" disabled={!pages.index || pages.loading || !online} onClick={() => { setActive(undefined); pages.turn(0) }}>第一页</Button>
              <Button size="small" disabled={!pages.index || pages.loading || !online} onClick={() => { setActive(undefined); pages.turn(pages.index - 1) }}>上一页</Button>
              <Button size="small" loading={pages.loading} disabled={pages.loading || !pages.more || !online} onClick={() => { setActive(undefined); pages.turn(pages.index + 1) }}>
                {pages.scanLimited ? '继续向前查找' : '下一页'}
              </Button>
            </div>
          </div>
        )}
        {paged && pages.scannedUntil && <p className="note log-follow-note" role="status">
          已向前扫描到 {new Date(pages.scannedUntil).toLocaleTimeString('zh-CN', { hour12: false })}
          {pages.scannedBytes ? ' · ' + bytes(pages.scannedBytes) : ''}
          {pages.scanLimited && !displayRows.length ? '，仍无匹配' : ''}
        </p>}
        {paged && pages.gap && (
          <p className="note log-follow-note" role="status">部分查询时的日志已轮转清理或截断。当前页只显示仍可读取的记录。</p>
        )}
        {online && !canPage && !supportsFollow && (
          <p className="note log-follow-note">当前机器支持手动查询。升级后可开启实时跟随。</p>
        )}
        {following && node?.status !== 'online' && (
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
              <p className="hint">{logs.loading ? '正在读取日志…' : empty}</p>
            </div>
          )
        ) : (
          <Grid
            className="log-table log-inventory"
            rows={displayRows}
            rowKey={(r) => String(r.rowId)}
            loading={logs.loading && (paged || !logs.data)}
            empty={empty}
            paginate={!paged && !following}
            columns={([
              { title: '时间', cell: (r) => <span className="num-cell">{logTime(r.time)}</span> },
              {
                title: '类型 / 等级',
                cell: (r) => (
                  <Chip tone={r.level === 'error' || r.level === 'crit' ? 'bad' : 'neutral'}>
                    {r.kind} {r.level}
                  </Chip>
                ),
              },
              {
                title: '域名',
                cell: (r) => {
                  const label = r.host || siteCatalog.data?.find((s) => s.id === r.siteId)?.name
                  return label ? (
                    <button
                      type="button"
                      className="log-chip-btn mono"
                      title="点击按此域名筛选"
                      onClick={() => r.host ? applyField('logHost', r.host) : setActive(r)}
                    >
                      {label} {r.host && <IconFilter />}
                    </button>
                  ) : (
                    '—'
                  )
                },
              },
              {
                title: kind === 'access' ? '请求地址' : '请求 / 消息',
                cell: (r) => (
                  <div className="actions log-request-cell"><button
                    type="button"
                    className="log-chip-btn ellipsis mono"
                    title={r.message || logAddress(r)}
                    onClick={() => setActive(r)}
                  >
                    {[r.method, logAddress(r)].filter(Boolean).join(' ') || r.message || '—'}
                  </button>
                  {r.path && <button type="button" className="log-chip-btn log-filter-icon"
                    aria-label={'按路径筛选 ' + r.path} title="按路径筛选" onClick={() => applyField('logPath', r.path!)}><IconFilter /></button>}
                  </div>
                ),
              },
              ...(kind === 'access' ? [
                {
                  title: '来源 IP',
                  cell: (r: LogRow) => (
                    <>
                      {r.client ? (
                        <div className="actions log-source-actions">
                          <button type="button" className="log-chip-btn mono" title="按此 IP 筛选"
                            onClick={() => structured ? setParams({ logIP: r.client }) : applyQuickKeyword(r.client)}>{r.client} <IconFilter /></button>
                          <LinkButton onClick={() => setBlock(r)}>封禁</LinkButton>
                        </div>
                      ) : '—'}
                      {r.location && <small className="subline log-field" title={r.location}>{r.location}</small>}
                      {forwardedIP(r) && forwardedIP(r) !== r.client && (
                        <small className="subline log-field" title="代理上报，原始请求头">转发头 {forwardedIP(r)}</small>
                      )}
                    </>
                  ),
                },
                {
                  title: 'UA',
                  cell: (r: LogRow) => {
                    const ua = r.headers?.['User-Agent']
                    return ua ? <span className="log-ua" title={ua}>{ua}</span> : '—'
                  },
                },
              ] : []),
              {
                title: '状态码',
                cell: (r) =>
                  r.status ? (
                    <button
                      type="button"
                      className="log-chip-btn"
                      title="点击按此状态码筛选"
                      onClick={() => setStatus(String(r.status))}
                    >
                      <Chip tone={r.status >= 500 ? 'bad' : r.status >= 400 ? 'warn' : 'good'}>
                        {r.status}{r.blockedBy ? ' 封禁' : ''}
                      </Chip>
                    </button>
                  ) : (
                    '—'
                  ),
              },
              {
                title: '耗时',
                cell: (r) => (
                  <span className={'num-cell' + ((r.durationMs || 0) >= 1000 ? ' danger-text' : '')}>
                    {r.durationMs == null ? '—' : fmt(r.durationMs, 1) + ' ms'}
                  </span>
                ),
              },
              { title: '字节', cell: (r) => bytes(r.bytes) },
              { title: '上游', cell: (r) => <span className="ellipsis" title={r.upstream}>{r.upstream || '—'}</span> },
              { title: '机器', cell: (r) => nodes.find((n) => n.id === r.nodeId)?.name || node?.name || '—' },
              { title: '操作', cell: (r) => <LinkButton onClick={() => setActive(r)}>详情</LinkButton> },
            ] satisfies Column<LogRow & { rowId: number }>[]).filter((column) => !hiddenColumns.includes(column.title))}
          />
        )}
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
        <Sheet title={[active.method, active.path, active.status, active.durationMs == null ? '' : fmt(active.durationMs, 1) + ' ms', logTime(active.time)].filter(Boolean).join(' · ')} close={() => setActive(undefined)}>
          <Panel
            title="结构化字段"
            tools={
              <div className="actions">
                {active.client && (
                  <LinkButton onClick={() => structured ? setParams({ logIP: active.client }) : applyQuickKeyword(active.client)}>同 IP 全部请求</LinkButton>
                )}
                {active.kind === 'access' && active.client && (
                  <LinkButton onClick={() => setBlock(active)}>封禁</LinkButton>
                )}
                {active.path && <LinkButton onClick={() => applyField('logPath', active.path!)}>按路径查看</LinkButton>}
                {active.method && active.path && <LinkButton onClick={async () => {
                  const quote = (value: string) => "'" + value.replaceAll("'", "'\"'\"'") + "'"
                  await navigator.clipboard.writeText('curl -X ' + quote(active.method!) + ' ' + quote(logAddress(active)))
                  Message.success('已复制 cURL')
                }}>复制 cURL</LinkButton>}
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
