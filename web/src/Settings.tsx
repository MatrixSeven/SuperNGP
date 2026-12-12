import { useState } from 'react'
import { Button } from '@arco-design/web-react'
import { ident, request, time, useResource } from './api'
import { Chip, ErrorBox, FilterBar, FormDialog, Grid, Heading, LinkButton, Panel, Refresh, PageTabs } from './ui'
import { routeURL, useHashRoute } from './router'
import NotificationChannels, { channelNames } from './NotificationChannels'
import type { NotificationChannel, NotificationReceipt } from './NotificationChannels'
import './notification-channels.css'

interface AlertEvent {
  id: string
  type: string
  title: string
  message: string
  time: string
  resource?: 'certificate' | 'node' | 'monitor'
  resourceId?: string
}

const stateNames: Record<string, string> = {
  pending: '等待投递', sending: '投递中', retrying: '等待自动重试', delivered: '已送达', failed: '投递失败', cancelled: '已取消',
}
const types: Record<string, string> = { uptime_down: '服务故障', uptime_recovered: '服务恢复', uptime_reminder: '持续故障' }
function alertLink(event: AlertEvent) {
  if (!event.resource || !event.resourceId) return
  if (event.resource === 'monitor') return routeURL('monitors', { id: event.resourceId })
  return routeURL(event.resource === 'node' ? 'nodes/detail' : 'certificates', { id: event.resourceId })
}

export default function Settings({ embedded = false }: { embedded?: boolean }) {
  const { params, setParams } = useHashRoute()
  const requested = params.get('alertTab') || params.get('tab')
  const tab = requested === 'events' || requested === 'deliveries' ? requested : 'channels'
  const [channel, setChannel] = useState('')
  const [state, setState] = useState('')
  const [retry, setRetry] = useState<NotificationReceipt[]>()
  const incident = params.get('incident') || ''
  const query = new URLSearchParams()
  if (channel) query.set('channel', channel)
  if (state) query.set('state', state)
  if (incident) query.set('incident', incident)
  const deliveryPath = '/deliveries' + (query.size ? '?' + query : '')
  const channels = useResource((signal) => request<NotificationChannel[]>('/notification-channels', 'GET', undefined, signal), [])
  const events = useResource((signal) => tab === 'events'
    ? request<AlertEvent[]>('/events', 'GET', undefined, signal) : Promise.resolve(undefined), [tab], tab === 'events' ? 7000 : 0)
  const deliveries = useResource((signal) => tab === 'deliveries'
    ? request<NotificationReceipt[]>(deliveryPath, 'GET', undefined, signal) : Promise.resolve(undefined),
  [tab, deliveryPath], tab === 'deliveries' ? 7000 : 0)
  const refresh = () => { channels.reload(); events.reload(); deliveries.reload() }
  const retryable = deliveries.data?.filter((r) => r.canRetry) || []
  const changedTab = (alertTab: string) => setParams({ alertTab, incident: undefined,
    ...(params.get('tab') === 'deliveries' ? { tab: 'alerts' } : {}) })

  return <>
    {!embedded && <Heading title="告警与通知"><Refresh click={refresh} loading={channels.refreshing || events.refreshing || deliveries.refreshing} /></Heading>}
    <div className="notification-tabs">
      <PageTabs label="告警中心" value={tab} onChange={changedTab} items={[
        ['channels', '通知渠道', { count: channels.data?.length }], ['events', '告警事件', { count: events.data?.length }],
        ['deliveries', '投递回执', retryable.length ? { count: retryable.length, danger: true } : undefined],
      ]} />
    </div>
    <ErrorBox error={channels.error || events.error || deliveries.error} retry={refresh} updatedAt={channels.updatedAt} />
    {tab === 'channels' && <NotificationChannels channels={channels.data} loading={channels.loading} reload={channels.reload} tested={deliveries.reload} />}
    {tab === 'events' && <Panel title="告警事件" flush>
      <Grid rows={events.data} loading={events.loading} rowKey={(row) => row.id} empty="暂无告警事件" columns={[
        { title: '时间', cell: (event) => time(event.time) },
        { title: '事件', cell: (event) => alertLink(event)
          ? <a className="link-button" href={alertLink(event)}>{event.title}</a> : event.title },
        { title: '类型', cell: (event) => <Chip>{types[event.type] || event.type}</Chip> },
        { title: '内容', cell: (event) => event.message },
      ]} />
    </Panel>}
    {tab === 'deliveries' && <Panel title="投递回执" flush tools={<Button disabled={!retryable.length} onClick={() => setRetry(retryable)}>重试筛选结果</Button>}>
      <FilterBar className="panel-toolbar" reset={channel || state || incident ? () => {
        setChannel(''); setState(''); setParams({ incident: undefined })
      } : undefined}>
        <select className="compact-select" aria-label="按通知渠道筛选" value={channel} onChange={(e) => setChannel(e.target.value)}>
          <option value="">全部渠道</option>
          {channels.data?.map((row) => <option key={row.id} value={row.id}>{row.name}</option>)}
        </select>
        <select className="compact-select" aria-label="按投递状态筛选" value={state} onChange={(e) => setState(e.target.value)}>
          <option value="">全部状态</option>
          {Object.entries(stateNames).map(([value, label]) => <option key={value} value={value}>{label}</option>)}
        </select>
        {incident && <Chip tone="blue">当前故障的通知</Chip>}
      </FilterBar>
      <Grid rows={deliveries.data} loading={deliveries.loading} rowKey={(row) => row.id} empty="暂无投递记录" columns={[
        { title: '时间', cell: (row) => time(row.time) },
        { title: '渠道', cell: (row) => row.channelName || (row.channelType && channelNames[row.channelType]) || row.channel },
        { title: '状态', cell: (row) => {
          const value = row.state || (row.ok ? 'delivered' : 'failed')
          return <Chip tone={value === 'delivered' ? 'good' : value === 'failed' ? 'bad' : value === 'cancelled' ? 'neutral' : 'warn'}>{stateNames[value] || value}</Chip>
        } },
        { title: 'HTTP / 耗时', cell: (row) => [row.status || '—', row.elapsedMs !== undefined ? row.elapsedMs + ' ms' : ''].filter(Boolean).join(' · ') },
        { title: '尝试', cell: (row) => row.attempt || 0 },
        { title: '说明', cell: (row) => row.nextAttemptAt ? '下次 ' + time(row.nextAttemptAt) : row.error || '—' },
        { title: '操作', cell: (row) => row.canRetry && <LinkButton onClick={() => setRetry([row])}>重试</LinkButton> },
      ]} />
    </Panel>}
    {retry && <FormDialog title="重试投递" ok="重试" close={() => setRetry(undefined)} submit={async () => {
      const results = await Promise.allSettled(retry.map((row) => request('/deliveries/' + ident(row.id) + '/retry', 'POST')))
      deliveries.reload()
      const failed = results.filter((result) => result.status === 'rejected')
      if (failed.length) {
        setRetry(retry.filter((_, i) => results[i].status === 'rejected'))
        throw failed[0].reason
      }
      setRetry(undefined)
    }}><p>将重新排队 {retry.length} 条失败回执。</p></FormDialog>}
  </>
}
