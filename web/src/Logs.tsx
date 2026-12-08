import { useEffect, useMemo, useState } from 'react'
import { Button, Message } from '@arco-design/web-react'
import { IconDownload, IconSettings } from '@arco-design/web-react/icon'
import { fmt, ident, request, time, useResource } from './api'
import { bytes } from './models'
import { useLogRows } from './log-follow'
import type { LogRow, NodeRow, Site } from './models'
import {
  Chip,
  Details,
  ErrorBox,
  Field,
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
  [10080, '近 7 天'], [43200, '近 30 天'], [129600, '近 90 天'],
] as const
const logLocation = () => new URLSearchParams(location.hash.split('?')[1])
const logRange = (query: URLSearchParams) => logWindows.find(([n]) => n === Number(query.get('minutes')))?.[0] || 60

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

export default function Logs() {
  const [nodeId, setNode] = useState(
      () => logLocation().get('node') || '',
    ),
    [kind, setKind] = useState('access'),
    [service, setService] = useState(() => logLocation().get('service') || ''),
    [range, setRange] = useState<number>(() => logRange(logLocation())),
    [limit, setLimit] = useState(() => logLocation().get('preset') === '5xx' ? 500 : 100),
    [status, setStatus] = useState(''),
    [search, setSearch] = useState(() => logLocation().get('q') || ''),
    [filter, setFilter] = useState(() => logLocation().get('q') || ''),
    [preset, setPreset] = useState<QuickPreset>(() => logLocation().get('preset') === '5xx' ? '5xx' : 'all'),
    [viewMode, setViewMode] = useState<'table' | 'stream'>('table'),
    [tail, setTail] = useState(false),
    [active, setActive] = useState<LogRow>(),
    [machine, setMachine] = useState('')

  useEffect(() => {
    const sync = () => {
      if (location.hash.split('?')[0] !== '#logs') return
      const query = logLocation()
      const errorsOnly = query.get('preset') === '5xx'
      setNode(query.get('node') || '')
      setService(query.get('service') || '')
      setRange(logRange(query))
      setPreset(errorsOnly ? '5xx' : 'all')
      setLimit(errorsOnly ? 500 : 100)
      setKind('access')
      setMachine('')
      setSearch(query.get('q') || '')
      setFilter(query.get('q') || '')
      setStatus('')
      setActive(undefined)
    }
    window.addEventListener('hashchange', sync)
    return () => window.removeEventListener('hashchange', sync)
  }, [])

  const siteCatalog = useResource((signal) => request<Site[]>('/services?view=summary', 'GET', undefined, signal), [])
  const base = useResource(
    async (s) => {
      const [nodes] = await Promise.all([
        request<NodeRow[]>('/nodes?view=summary', 'GET', undefined, s),
      ])
      return { nodes }
    },
    [],
    15000,
  )
  const nodes = base.data?.nodes.filter((n) => n.status !== 'retired') || [],
    machines = Array.from(new Set(nodes.map((n) => n.hostname || n.address || n.name)))
  const targets = siteCatalog.data?.find((site) => site.id === service)?.nodeIds
  const filtered = nodes.filter((n) => !machine || (n.hostname || n.address || n.name) === machine),
    node = filtered.find((n) => n.id === nodeId)
      || filtered.find((n) => n.status === 'online' && targets?.includes(n.id))
      || filtered.find((n) => n.status === 'online') || filtered[0]
  const supportsFollow = !!node?.capabilities?.includes('log-follow')
  const following = tail && supportsFollow
  const filters = new URLSearchParams({ kind })
  if (service) filters.set('service', service)
  if (status && kind === 'access') filters.set('status', status)
  if (filter) filters.set('search', filter)

  const logs = useLogRows(
    node ? '/nodes/' + ident(node.id) + '/logs' : '',
    filters.toString(),
    range,
    limit,
    node?.status === 'online',
    following,
  )

  const orderedRows = useMemo(
    () => (following ? (logs.data || []).slice().reverse() : logs.data || []),
    [logs.data, following],
  )

  const displayRows = useMemo(() => {
    if (kind !== 'access' || preset === 'all') return orderedRows
    if (preset === 'errors') return orderedRows.filter((r) => (r.status || 0) >= 400)
    if (preset === '5xx') return orderedRows.filter((r) => (r.status || 0) >= 500)
    return orderedRows.filter((r) => (r.durationMs || 0) >= 1000)
  }, [orderedRows, kind, preset])

  const summary = useMemo(() => {
    let s2 = 0,
      s3 = 0,
      s4 = 0,
      s5 = 0,
      so = 0,
      slow = 0,
      durSum = 0,
      durCnt = 0
    for (const r of orderedRows) {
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
    return { total: orderedRows.length, s2, s3, s4, s5, so, slow, avgDur: durCnt ? durSum / durCnt : 0 }
  }, [orderedRows])

  const refresh = () => {
    base.reload()
    siteCatalog.reload()
    logs.reload()
  }

  function applyQuickKeyword(kw?: string) {
    if (!kw) return
    setSearch(kw)
    setFilter(kw)
    setActive(undefined)
    Message.info('已按「' + kw + '」筛选日志')
  }

  function exportJson() {
    const blob = new Blob([JSON.stringify(displayRows, null, 2)], { type: 'application/json' })
    const url = URL.createObjectURL(blob)
    const a = document.createElement('a')
    a.href = url
    a.download = `ngp-logs-${node?.name || 'worker'}-${kind}.json`
    a.click()
    URL.revokeObjectURL(url)
  }

  return (
    <>
      <Heading
        title="日志中心"
        description="从受管 Worker 实时读取 Access / Error / Worker 日志，支持快捷异常过滤、点击下钻与增量跟随。"
      >
        <a className="link-button" href="#system">
          <IconSettings /> 日志轮转策略 →
        </a>
        <Button icon={<IconDownload />} disabled={!displayRows.length} onClick={exportJson}>
          导出 JSON
        </Button>
        <Refresh click={refresh} loading={logs.loading} />
      </Heading>
      <ErrorBox error={base.error || siteCatalog.error || logs.error} />

      <Panel title="查询条件">
        <div className="filter-grid">
          <Field label="机器">
            <select
              value={machine}
              onChange={(e) => {
                setMachine(e.target.value)
                setNode('')
              }}
            >
              <option value="">全部机器</option>
              {machines.map((m) => (
                <option key={m}>{m}</option>
              ))}
            </select>
          </Field>
          <Field label="Worker">
            <select
              value={node?.id || ''}
              onChange={(e) => {
                setNode(e.target.value)
              }}
            >
              {!filtered.length && <option value="">暂无 Worker</option>}
              {filtered.map((n) => (
                <option key={n.id} value={n.id}>
                  {n.name} {n.status === 'online' ? '' : '（离线）'}
                </option>
              ))}
            </select>
          </Field>
          <Field label="日志类型">
            <select
              value={kind}
              onChange={(e) => {
                setKind(e.target.value)
                setPreset('all')
              }}
            >
              <option value="access">Access 访问日志</option>
              <option value="error">Error 错误日志</option>
              <option value="worker">Worker 运行日志</option>
            </select>
          </Field>
          <Field label="服务">
            <select value={service} onChange={(e) => setService(e.target.value)}>
              <option value="">全部服务</option>
              {siteCatalog.data?.map((s) => (
                <option key={s.id} value={s.id}>
                  {s.name}
                </option>
              ))}
            </select>
          </Field>
          <Field label="时间范围">
            <select value={range} onChange={(e) => setRange(Number(e.target.value))}>
              {logWindows.map(([v, l]) => (
                <option value={v} key={v}>
                  {l}
                </option>
              ))}
            </select>
          </Field>
          <Field label="返回上限">
            <select value={limit} onChange={(e) => setLimit(Number(e.target.value))}>
              {[50, 100, 200, 500].map((n) => (
                <option key={n} value={n}>
                  {n} 条
                </option>
              ))}
            </select>
          </Field>
          <Field label="精确状态码">
            <input
              aria-label="HTTP 状态码"
              disabled={kind !== 'access'}
              placeholder="例如 502"
              type="number"
              min={100}
              max={599}
              value={status}
              onChange={(e) => setStatus(e.target.value)}
            />
          </Field>
          <Field label="关键词（回车查询）">
            <div className="input-action">
              <input
                aria-label="日志关键词"
                placeholder="路径、IP、Request ID…"
                value={search}
                onChange={(e) => setSearch(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === 'Enter') setFilter(search)
                }}
              />
              <Button type="primary" onClick={() => setFilter(search)}>
                查询
              </Button>
            </div>
          </Field>
        </div>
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
                ['stream', '终端流'],
              ]}
            />
            <label className="check">
              <input
                type="checkbox"
                checked={following}
                disabled={!supportsFollow}
                onChange={(e) => setTail(e.target.checked)}
              />
              实时跟随
            </label>
          </>
        }
        flush
      >
        {kind === 'access' && (
          <div className="log-summary-bar">
            <div className="actions">
              <div className="filter-pills" role="group" aria-label="快捷状态筛选">
                {(
                  [
                    ['all', `全部 ${summary.total}`],
                    ['errors', `异常 4xx+5xx (${summary.s4 + summary.s5})`],
                    ['5xx', `仅 5xx (${summary.s5})`],
                    ['slow', `慢请求 ≥1s (${summary.slow})`],
                  ] as const
                ).map(([k, label]) => (
                  <button
                    key={k}
                    type="button"
                    className={
                      'pill' +
                      (preset === k ? ' active' : '') +
                      (k === '5xx' && summary.s5 > 0 ? ' bad' : k === 'errors' && summary.s4 + summary.s5 > 0 ? ' warn' : '')
                    }
                    onClick={() => setPreset(k)}
                  >
                    {label}
                  </button>
                ))}
              </div>
              {preset === '5xx' && <span className="hint">按 Worker 最近返回的日志筛选</span>}
              {filter && (
                <LinkButton
                  onClick={() => {
                    setSearch('')
                    setFilter('')
                  }}
                >
                  清除关键词「{filter}」
                </LinkButton>
              )}
              {summary.total > 0 && (
                <span className="hint push-right num-cell">
                  平均耗时 {fmt(summary.avgDur, 1)} ms · 点击表格中的域名/路径可快速下钻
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
                  <span>2xx: {summary.s2}</span>
                  <span>3xx: {summary.s3}</span>
                  <span>4xx: {summary.s4}</span>
                  <span className={summary.s5 > 0 ? 'danger-text' : ''}>5xx: {summary.s5}</span>
                </div>
              </>
            )}
          </div>
        )}

        {node?.status === 'online' && !supportsFollow && (
          <p className="note log-follow-note">当前 Worker 支持手动查询。升级后可开启实时跟随。</p>
        )}
        {following && node?.status !== 'online' && (
          <p className="note log-follow-note">实时跟随已暂停，Worker 恢复在线后继续读取。</p>
        )}
        {following && logs.gap && (
          <p className="note log-follow-note" role="status">
            日志轮转或截断导致部分旧记录无法读取，已继续跟随可用记录。
          </p>
        )}

        {viewMode === 'stream' ? (
          displayRows.length ? (
            <div className="log-stream" role="log">
              {displayRows.map((r) => (
                <div
                  key={r.rowId}
                  className="log-stream-row"
                  onClick={() => setActive(r)}
                  title="点击查看完整日志详情"
                >
                  <span className="log-stream-time">{time(r.time)}</span>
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
              <p className="hint">
                {!node
                  ? '先登记并接入 Worker'
                  : node.status !== 'online'
                    ? 'Worker 尚未在线，无法读取本机日志'
                    : '当前条件没有匹配的日志'}
              </p>
            </div>
          )
        ) : (
          <Grid
            className="log-table"
            rows={displayRows}
            rowKey={(r) => String(r.rowId)}
            loading={logs.loading && !logs.data}
            empty={
              !node
                ? '先登记并接入 Worker'
                : node.status !== 'online'
                  ? 'Worker 尚未在线，无法读取本机日志'
                  : '当前条件没有匹配的日志'
            }
            columns={[
              { title: '时间', cell: (r) => <span className="num-cell">{time(r.time)}</span> },
              {
                title: '类型 / 等级',
                cell: (r) => (
                  <Chip tone={r.level === 'error' || r.level === 'crit' ? 'bad' : 'neutral'}>
                    {r.kind} {r.level}
                  </Chip>
                ),
              },
              {
                title: '服务 / 域名',
                cell: (r) => {
                  const label = r.host || siteCatalog.data?.find((s) => s.id === r.siteId)?.name
                  return label ? (
                    <button
                      type="button"
                      className="log-chip-btn mono"
                      title="点击按此域名筛选"
                      onClick={() => applyQuickKeyword(label)}
                    >
                      {label}
                    </button>
                  ) : (
                    '—'
                  )
                },
              },
              {
                title: kind === 'access' ? '请求地址' : '请求 / 消息',
                cell: (r) => (
                  <button
                    type="button"
                    className="log-chip-btn ellipsis mono"
                    title={r.message || logAddress(r)}
                    onClick={() => (r.path ? applyQuickKeyword(r.path) : setActive(r))}
                  >
                    {[r.method, logAddress(r)].filter(Boolean).join(' ') || r.message || '—'}
                  </button>
                ),
              },
              ...(kind === 'access' ? [
                {
                  title: '来源 IP',
                  cell: (r: LogRow) => (
                    <>
                      {r.client ? <button type="button" className="log-chip-btn mono"
                        title="按此 IP 筛选" onClick={() => applyQuickKeyword(r.client)}>
                        {r.client}
                      </button> : '—'}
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
                        {r.status}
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
              { title: '操作', cell: (r) => <LinkButton onClick={() => setActive(r)}>详情</LinkButton> },
            ]}
          />
        )}
      </Panel>

      {active && (
        <Sheet title="日志详情" close={() => setActive(undefined)}>
          <Panel
            title="结构化字段"
            tools={
              <div className="actions">
                {active.client && (
                  <LinkButton onClick={() => applyQuickKeyword(active.client)}>按客户端 IP 筛选</LinkButton>
                )}
                {active.requestId && (
                  <LinkButton onClick={() => applyQuickKeyword(active.requestId)}>
                    按 Request ID 追踪
                  </LinkButton>
                )}
              </div>
            }
          >
            <Details
              items={[
                ['记录时间', time(active.time)],
                ['节点', node?.name],
                ['类型', active.kind],
                ['域名', active.host],
                ['请求地址', <span className="mono log-field">{logAddress(active) || '—'}</span>],
                ['请求方法', active.method],
                ['请求 ID', <span className="mono">{active.requestId || '—'}</span>],
                ['客户端 IP', <span className="mono">{active.client || '—'}</span>],
                ['直连对端 IP', <span className="mono">{active.peer || active.client || '—'}</span>],
                ['HTTP 协议', active.httpProtocol],
                ['HTTP 状态', active.status],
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
              <p className="hint">转发来源头展示的是收到的内容。实际采用的来源见上方客户端 IP。</p>
            </Panel>
          )}
          {active.message && (
            <Panel title="原始消息">
              <pre>{active.message}</pre>
            </Panel>
          )}
        </Sheet>
      )}
    </>
  )
}
