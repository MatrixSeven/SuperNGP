import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { Button, Message } from '@arco-design/web-react'
import { IconDownload, IconNotification, IconPlus, IconRefresh } from '@arco-design/web-react/icon'
import { ident, message, request, useResource } from './api'
import { Chip, Collapsible, ErrorBox, FilterBar, FilterPills, FormDialog, Grid, Heading, PageTabs, Panel } from './ui'
import { routeURL, useHashRoute } from './router'
import type { NodeRow, Site } from './models'
import { channelNames } from './NotificationChannels'
import type { NotificationChannel } from './NotificationChannels'
import { checkNames, HeartbeatBar, LatencyChart, latency, rate, uptimeTime } from './UptimeCharts'
import type { UptimeHistory } from './UptimeCharts'
import { ImportMonitors, MonitorForm } from './UptimeForms'
import { monitorStates, monitorTarget, monitorTypes, probeTargetKey } from './uptime-models'
import type { Monitor, MonitorStatus } from './uptime-models'
import './uptime.css'

const monitorsPath = '/uptime/monitors'
type MonitorFilter = 'all' | 'down' | 'up' | 'paused'
type DetailTab = 'incidents' | 'recent' | 'channels'
const tones = { unknown: 'neutral', up: 'good', pending: 'warn', down: 'bad', paused: 'neutral' } as const

function useDesktopMonitors() {
  const [desktop, setDesktop] = useState(() => matchMedia('(min-width: 961px)').matches)
  useEffect(() => {
    const media = matchMedia('(min-width: 961px)')
    const changed = () => setDesktop(media.matches)
    media.addEventListener('change', changed)
    return () => media.removeEventListener('change', changed)
  }, [])
  return desktop
}

function duration(seconds: number) {
  const value = Math.max(0, Math.floor(seconds))
  return [Math.floor(value / 86400) && Math.floor(value / 86400) + ' 天',
    Math.floor(value % 86400 / 3600) && Math.floor(value % 86400 / 3600) + ' 小时',
    Math.floor(value % 3600 / 60) && Math.floor(value % 3600 / 60) + ' 分',
    value % 60 && value % 60 + ' 秒'].filter(Boolean).slice(0, 2).join(' ') || '0 秒'
}

function availabilityTone(status: MonitorStatus, availability?: number) {
  return status === 'down' || (availability != null && availability < 95) ? 'bad'
    : availability == null ? 'neutral' : availability >= 99.9 ? 'good' : 'warn'
}

function MonitorCard({ monitor, active, open }: { monitor: Monitor; active: boolean; open: () => void }) {
  const failed = monitor.status === 'down'
  return <button type="button" className={'uptime-monitor-card' + (active ? ' active' : '') + (failed ? ' failed' : '')}
    onClick={open} aria-pressed={active}>
    <span className="uptime-card-head">
      <span className={'uptime-rate ' + availabilityTone(monitor.status, monitor.availability)}>{failed ? '故障' : rate(monitor.availability)}</span>
      <strong title={monitor.name}>{monitor.name}</strong>
      <small>{failed ? duration(Date.now() / 1000 - (monitor.downSince || Date.now() / 1000))
        : monitor.status === 'up' ? latency(monitor.lastLatencyMs) : monitorStates[monitor.status]}</small>
    </span>
    <HeartbeatBar beats={monitor.status === 'paused' ? [] : monitor.beats} />
  </button>
}

function MonitorDetail({ monitor, site, channels, edit, clone, remove, refresh }: {
  monitor: Monitor; site?: Site; channels: NotificationChannel[]
  edit: () => void; clone: () => void; remove: () => void; refresh: () => void
}) {
  const [tab, setTab] = useState<DetailTab>('incidents')
  const [busy, setBusy] = useState('')
  const [error, setError] = useState('')
  const lastCheck = useRef(monitor.lastCheckedAt)
  const path = monitorsPath + '/' + ident(monitor.id)
  const history = useResource((signal) => request<UptimeHistory>(path + '/history', 'GET', undefined, signal), [path])
  useEffect(() => {
    if (lastCheck.current === monitor.lastCheckedAt) return
    lastCheck.current = monitor.lastCheckedAt
    history.reload()
  }, [monitor.lastCheckedAt])
  async function act(action: 'check' | 'pause') {
    setError(''); setBusy(action)
    try {
      await request(path + '/' + action, 'POST', action === 'pause' ? { paused: !monitor.paused } : undefined)
      refresh()
      if (action === 'check') history.reload()
    } catch (error) {
      setError(message(error))
    } finally {
      setBusy('')
    }
  }
  const certEnd = monitor.certExpiresAt
  const days = certEnd === undefined ? undefined : Math.ceil((certEnd * 1000 - Date.now()) / 86400000)
  const selectedChannels = channels.filter((channel) => monitor.channelIds.includes(channel.id))
  const historyData = history.data
  const url = monitorTarget(monitor)
  const from = location.hash
  return <div className="uptime-detail">
    <header className="uptime-detail-header">
      <Panel>
        <div className="uptime-detail-title">
          <div>
            <h2 title={monitor.name}>{monitor.name}</h2>
            <small className="hint" title={url}>{monitorTypes[monitor.type]} · {url}</small>
          </div>
          <Chip tone={tones[monitor.status]}>{monitorStates[monitor.status]}</Chip>
        </div>
        <div className="uptime-detail-links">
          {monitor.group && <span>分组 {monitor.group}</span>}
          {site && <>
            <a className="link-button" href={routeURL('services/detail', { id: site.id, from })}>服务 {site.name} ↗</a>
            {monitor.domain && site.domains.includes(monitor.domain) &&
              <a className="link-button" href={routeURL('domains/detail', { site: site.id, host: monitor.domain, from })}>域名详情 ↗</a>}
            <a className="link-button" href={routeURL('logs', { service: site.id, host: monitor.domain, from })}>查看日志 ↗</a>
          </>}
        </div>
        <div className="actions uptime-detail-actions">
          <Button icon={<IconRefresh />} loading={busy === 'check'} disabled={monitor.paused || !!busy && busy !== 'check'}
            onClick={() => void act('check')}>立即探测</Button>
          <Button loading={busy === 'pause'} disabled={!!busy && busy !== 'pause'} onClick={() => void act('pause')}>{monitor.paused ? '恢复监控' : '暂停'}</Button>
          <Button onClick={edit} disabled={!!busy}>编辑</Button><Button onClick={clone} disabled={!!busy}>复制</Button>
          <Button onClick={remove} disabled={!!busy} status="danger">删除</Button>
        </div>
        <ErrorBox error={error} />
      </Panel>
    </header>
    <div className="uptime-detail-scroll" role="region" aria-label="监控详情内容" tabIndex={0}>
      <div className="uptime-detail-stats">
        <div><small>当前响应</small><strong>{monitor.status === 'up' ? latency(monitor.lastLatencyMs) : '—'}</strong></div>
        <div><small>24h 均耗时</small><strong>{latency(historyData?.avgLatency)}</strong></div>
        <div><small>24h 可用率</small><strong>{rate(historyData?.availability ?? monitor.availability)}</strong></div>
        <div><small>证书有效期</small><strong title={uptimeTime(certEnd)}>{days == null ? '—' : days <= 0 ? '已过期' : days + ' 天'}</strong></div>
      </div>
      <Panel title="心跳时间轴" tools={<span className="hint">最近 60 次探测</span>}>
        <HeartbeatBar beats={monitor.paused ? [] : monitor.beats} large />
        <div className="uptime-beat-range"><span>{monitor.beats[0] ? uptimeTime(monitor.beats[0].ts) : '—'}</span>
          <span>{monitor.lastCheckedAt ? '最近 ' + uptimeTime(monitor.lastCheckedAt) : '待探测'}</span></div>
      </Panel>
      <Panel title="24 小时响应延迟趋势" tools={<span className="hint">
        均值 {latency(historyData?.avgLatency)} · P95 {latency(historyData?.p95)} · 峰值 {latency(historyData?.maxLatency)}
      </span>}>
        <ErrorBox error={history.error} retry={history.reload} updatedAt={history.updatedAt} />
        <LatencyChart history={historyData} />
      </Panel>
      <Panel flush>
        <div className="panel-toolbar">
          <PageTabs label="监控详情" value={tab} onChange={setTab} items={[
            ['incidents', '故障记录', historyData?.incidents.length ? { count: historyData.incidents.length, danger: true } : undefined],
            ['recent', '最近探测明细'], ['channels', '通知渠道'],
          ]} />
        </div>
        {tab === 'incidents' && <Grid rows={historyData?.incidents} loading={history.loading} rowKey={(row) => row.id} empty="暂无故障记录" columns={[
          { title: '开始时间', cell: (row) => uptimeTime(row.startedAt) },
          { title: '恢复时间', cell: (row) => row.resolvedAt ? uptimeTime(row.resolvedAt) : <Chip tone="bad">持续故障</Chip> },
          { title: '持续时长', cell: (row) => duration((row.resolvedAt || Date.now() / 1000) - row.startedAt) },
          { title: '原因', cell: (row) => row.reason || '—' },
          { title: '通知', cell: (row) => <a className="link-button" href={routeURL('alerts', { alertTab: 'deliveries', incident: row.id })}>查看回执</a> },
        ]} />}
        {tab === 'recent' && <Grid rows={historyData?.recent} loading={history.loading} rowKey={(row) => String(row.ts)} empty="暂无探测明细" columns={[
          { title: '探测时间', cell: (row) => uptimeTime(row.ts) },
          { title: '状态', cell: (row) => <Chip tone={row.status === 1 ? 'good' : row.status === 0 ? 'bad' : 'warn'}>{checkNames[row.status]}</Chip> },
          { title: 'HTTP', cell: (row) => row.code || '—' },
          { title: '耗时', cell: (row) => row.status === 1 ? latency(row.latencyMs) : '—' },
          { title: '说明', cell: (row) => row.msg || '—' },
        ]} />}
        {tab === 'channels' && <Grid rows={selectedChannels} rowKey={(row) => row.id} empty="此监控未绑定通知渠道" columns={[
          { title: '渠道', cell: (row) => row.name }, { title: '类型', cell: (row) => channelNames[row.type] },
          { title: '状态', cell: (row) => <Chip tone={row.enabled ? 'good' : 'neutral'}>{row.enabled ? '已启用' : '已停用'}</Chip> },
        ]} />}
      </Panel>
    </div>
  </div>
}

export default function UptimeMonitors() {
  const { params, setParams } = useHashRoute()
  const state = params.get('state')
  const filter: MonitorFilter = state === 'up' || state === 'down' || state === 'paused' ? state : 'all'
  const search = params.get('q') || ''
  const [editor, setEditor] = useState<{ current?: Monitor; copy?: boolean }>()
  const [importing, setImporting] = useState(false)
  const [removing, setRemoving] = useState<Monitor>()
  const desktop = useDesktopMonitors()
  const selected = params.get('id') || ''
  const pageRef = useRef<HTMLDivElement>(null)
  const mobileListTop = useRef(0)
  const open = (id: string) => {
    if (!desktop && !selected && id) {
      mobileListTop.current = pageRef.current?.closest('.workspace')?.scrollTop || 0
    }
    setParams({ id: id || undefined })
  }
  useLayoutEffect(() => {
    if (!desktop) pageRef.current?.closest('.workspace')?.scrollTo(0, selected ? 0 : mobileListTop.current)
  }, [desktop, selected])
  const monitors = useResource((signal) => request<Monitor[]>(monitorsPath, 'GET', undefined, signal), [], 10000)
  const channels = useResource((signal) => request<NotificationChannel[]>('/notification-channels', 'GET', undefined, signal), [])
  const sites = useResource((signal) => request<Site[]>('/services?view=summary', 'GET', undefined, signal), [])
  const nodes = useResource((signal) => importing
    ? request<NodeRow[]>('/nodes?view=summary', 'GET', undefined, signal) : Promise.resolve(undefined), [importing])
  const items = monitors.data || []
  const channelRows = channels.data || []
  const siteRows = sites.data || []
  const matches = (row: Monitor, status: MonitorFilter, value: string) =>
    (status === 'all' || row.status === status) &&
    (row.name + ' ' + monitorTarget(row)).toLowerCase().includes(value.trim().toLowerCase())
  const visible = items.filter((row) => matches(row, filter, search))
    .sort((a, b) => Number(b.status === 'down') - Number(a.status === 'down') || a.name.localeCompare(b.name, 'zh-CN'))
  const active = visible.find((row) => row.id === selected)
  const initialized = useRef(false)
  useEffect(() => {
    if (initialized.current || !monitors.data) return
    initialized.current = true
    if (desktop && !selected && visible.length) setParams({ id: visible[0].id }, { replace: true })
  }, [monitors.data, desktop, selected, visible, setParams])
  function setFilter(status: MonitorFilter, value = search) {
    setParams({ q: value, state: status === 'all' ? undefined : status,
      id: active && matches(active, status, value) ? active.id : undefined }, { replace: true })
  }
  const healthy = items.filter((row) => row.status === 'up').length
  const failed = items.filter((row) => row.status === 'down').length
  const paused = items.filter((row) => row.status === 'paused').length
  const samples = items.filter((row) => row.status !== 'paused' && row.availability != null)
  const average = samples.length ? samples.reduce((sum, row) => sum + row.availability!, 0) / samples.length : undefined
  const groups = [...new Set(items.flatMap((row) => row.group ? [row.group] : []))].sort()
  const listed = new Map<string, Monitor[]>()
  for (const row of visible) {
    const group = row.status === 'down' ? '' : row.group || '未分组'
    const members = listed.get(group)
    if (members) members.push(row)
    else listed.set(group, [row])
  }
  const refresh = () => { monitors.reload(); channels.reload(); sites.reload() }
  return <div ref={pageRef} className={'uptime-page' + (active && selected ? ' showing-detail' : '')}>
    <Heading title="服务监控">
      <Button icon={<IconDownload />} disabled={channels.loading} onClick={() => setImporting(true)}>从服务导入</Button>
      <a className="link-button uptime-channel-link" href="#alerts?alertTab=channels"><IconNotification /> 通知渠道</a>
      <Button type="primary" icon={<IconPlus />} disabled={channels.loading} onClick={() => setEditor({})}>新建监控</Button>
    </Heading>
    <ErrorBox error={monitors.error || channels.error || sites.error} updatedAt={monitors.updatedAt} retry={refresh} />
    <div className="uptime-rollup">
      <button type="button" className="uptime-overview-chip good" onClick={() => setFilter('up')}><span />正常 <b>{healthy}</b></button>
      <button type="button" className={'uptime-overview-chip ' + (failed ? 'bad' : '')} onClick={() => setFilter('down')}><span />故障 <b>{failed}</b></button>
      <button type="button" className="uptime-overview-chip" onClick={() => setFilter('paused')}><span />暂停 <b>{paused}</b></button>
      <div>24h 平均可用率 <b>{rate(average)}</b></div>
    </div>
    <div className="uptime-workspace">
      <aside className="uptime-list" aria-label="监控列表">
        <FilterBar className="uptime-search"><input type="search" className="compact-select" placeholder="搜索名称 / URL" aria-label="搜索名称或 URL"
          value={search} onChange={(e) => setFilter(filter, e.target.value)} /></FilterBar>
        <FilterPills label="监控状态" value={filter} onChange={(value) => setFilter(value)} items={[
          ['all', '全部 ' + items.length], ['down', '故障 ' + failed, { danger: failed > 0 }], ['up', '正常'], ['paused', '暂停'],
        ]} />
        <div className="uptime-groups" role="region" aria-label="监控列表结果" tabIndex={0}>
          {!visible.length && <p className="hint">{monitors.loading ? '正在读取监控…' : '暂无匹配的监控'}</p>}
          {[...listed].map(([name, members]) => {
            const cards = members.map((row) => <MonitorCard key={row.id} monitor={row} active={active?.id === row.id} open={() => open(row.id)} />)
            return name ? <Collapsible key={name} title={name} summary={members.length} open>{cards}</Collapsible>
              : <div key="failures" className="uptime-failing">{cards}</div>
          })}
        </div>
      </aside>
      <div className="uptime-selected">
        {active ? <>
          <div className="uptime-mobile-back"><Button onClick={() => open('')}>← 返回监控列表</Button></div>
          <MonitorDetail key={active.id + probeTargetKey(active)} monitor={active} site={siteRows.find((row) => row.id === active.siteId)}
            channels={channelRows} refresh={monitors.reload} edit={() => setEditor({ current: active })}
            clone={() => setEditor({ current: active, copy: true })} remove={() => setRemoving(active)} />
        </> : <Panel><p className="hint" role="status">{selected && monitors.data ? '原监控已不在筛选结果中，请重新选择。'
          : items.length ? '请选择监控查看详情' : '添加监控或从受管服务导入域名'}</p></Panel>}
      </div>
    </div>
    {editor && <MonitorForm current={editor.current} copy={editor.copy} close={() => setEditor(undefined)} channels={channelRows}
      sites={siteRows} groups={groups} saved={(monitor) => {
        setEditor(undefined); monitors.reload(); open(monitor.id); Message.success('监控已保存')
      }} />}
    {importing && <ImportMonitors sites={siteRows} nodes={nodes.data || []} channels={channelRows} monitors={items}
      loading={sites.loading || nodes.loading} error={sites.error || nodes.error || channels.error} close={() => setImporting(false)} saved={monitors.reload} />}
    {removing && <FormDialog title="删除监控" ok="删除监控" danger close={() => setRemoving(undefined)} submit={async () => {
      await request(monitorsPath + '/' + ident(removing.id), 'DELETE')
      if (selected === removing.id) open('')
      setRemoving(undefined); monitors.reload()
    }}><p>删除「{removing.name}」及其探测明细、故障记录。</p></FormDialog>}
  </div>
}
