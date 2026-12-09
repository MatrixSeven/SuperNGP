import { useState } from 'react'
import { Button, Message } from '@arco-design/web-react'
import { ident, message, request, time, useResource } from './api'
import {
  Chip,
  Details,
  ErrorBox,
  Field,
  FormDialog,
  Grid,
  Heading,
  LinkButton,
  Panel,
  Refresh,
  Segments,
} from './ui'

interface Settings {
  enabled: boolean
  barkConfigured: boolean
  webhookConfigured: boolean
}
interface Event {
  id: string
  type: string
  title: string
  message: string
  time: string
  resource?: 'certificate' | 'node'
  resourceId?: string
}
interface Delivery {
  id: string
  state?: string
  attempt?: number
  nextAttemptAt?: string
  canRetry?: boolean
  eventId: string
  channel: string
  time: string
  ok: boolean
  status: number
  error: string
}
const deliveryStateNames: Record<string, string> = {
  pending: '等待投递',
  retrying: '等待自动重试',
  delivered: '已送达',
  failed: '投递失败',
  cancelled: '已取消',
}
function DeliveryState({ receipt }: { receipt: Delivery }) {
  const state = receipt.state || (receipt.ok ? 'delivered' : 'failed')
  return (
    <Chip
      tone={
        state === 'delivered'
          ? 'good'
          : state === 'failed'
            ? 'bad'
            : state === 'cancelled'
              ? 'neutral'
              : 'warn'
      }
    >
      {deliveryStateNames[state] || state}
    </Chip>
  )
}
function Editor({ current, close, saved }: { current: Settings; close: () => void; saved: () => void }) {
  const [enabled, setEnabled] = useState(current.enabled),
    [bark, setBark] = useState(''),
    [webhook, setWebhook] = useState(''),
    [removeBark, setRemoveBark] = useState(false),
    [removeWebhook, setRemoveWebhook] = useState(false)
  const [showEndpoints, setShowEndpoints] = useState(false)
  const changes = {
    enabled,
    ...(removeBark || bark ? { barkUrl: removeBark ? '' : bark } : {}),
    ...(removeWebhook || webhook ? { webhookUrl: removeWebhook ? '' : webhook } : {}),
  }
  return (
    <FormDialog
      title="编辑通知渠道"
      close={close}
      submit={async () => {
        await request('/notifications', 'PUT', changes)
        saved()
        close()
        Message.success('通知渠道已更新，新告警立即使用当前配置')
      }}
    >
      <label className="check">
        <input type="checkbox" checked={enabled} onChange={(e) => setEnabled(e.target.checked)} />
        启用告警通知
      </label>
      <label className="check"><input type="checkbox" checked={showEndpoints}
        onChange={(event) => setShowEndpoints(event.target.checked)} /> 显示输入的推送地址</label>
      <Field
        label="Bark 推送地址"
        hint={
          current.barkConfigured ? '已配置，留空保留原地址。' : '填写包含设备 Key 的完整 Bark 推送 URL。'
        }
      >
        <input
          type={showEndpoints ? 'text' : 'password'}
          autoComplete="new-password"
          disabled={removeBark}
          value={bark}
          onChange={(e) => setBark(e.target.value)}
        />
      </Field>
      {current.barkConfigured && (
        <label className="check">
          <input
            type="checkbox"
            checked={removeBark}
            onChange={(e) => setRemoveBark(e.target.checked)}
          />
          清除已配置的 Bark 地址
        </label>
      )}
      <Field
        label="Webhook 地址"
        hint={
          current.webhookConfigured
            ? '已配置，留空保留原地址。'
            : '接收 POST JSON 告警事件的 HTTP(S) 地址。'
        }
      >
        <input
          type={showEndpoints ? 'text' : 'password'}
          autoComplete="new-password"
          disabled={removeWebhook}
          value={webhook}
          onChange={(e) => setWebhook(e.target.value)}
        />
      </Field>
      {current.webhookConfigured && (
        <label className="check">
          <input
            type="checkbox"
            checked={removeWebhook}
            onChange={(e) => setRemoveWebhook(e.target.checked)}
          />
          清除已配置的 Webhook 地址
        </label>
      )}
    </FormDialog>
  )
}
import { useHashRoute } from './router'

export default function SettingsPage({ embedded = false }: { embedded?: boolean }) {
  const [retry, setRetry] = useState<Delivery>(),
    [edit, setEdit] = useState(false),
    [testing, setTesting] = useState(''),
    [testError, setTestError] = useState(''),
    [retryAll, setRetryAll] = useState(false)
  const { params, setParams } = useHashRoute()
  const tab = params.get('alertTab') === 'deliveries' || params.get('tab') === 'deliveries' ? 'deliveries' : 'events'
  const { data, error, loading, reload, updatedAt } = useResource(
    async (s) => {
      const [settings, events, deliveries] = await Promise.all([
        request<Settings>('/notifications', 'GET', undefined, s),
        request<Event[]>('/events', 'GET', undefined, s),
        request<Delivery[]>('/deliveries', 'GET', undefined, s),
      ])
      return { settings, events, deliveries }
    },
    [],
    7000,
  )
  async function test(channel: 'webhook' | 'bark') {
    if (testing) return
    setTesting(channel)
    setTestError('')
    try {
      const receipt = await request<Delivery>('/notifications/test', 'POST', { channel })
      if (receipt.ok) Message.success(channel + ' 测试已送达')
      else setTestError(receipt.error || '接收方未确认测试通知')
    } catch (e) {
      setTestError(message(e))
    } finally {
      setTesting('')
      setParams({ alertTab: 'deliveries' })
      reload()
    }
  }
  const channel = (v?: boolean) => (
    <Chip tone={v ? 'good' : 'neutral'}>{v === undefined ? '—' : v ? '已配置' : '未配置'}</Chip>
  )
  return (
    <>
      {!embedded && <Heading
        title="告警与通知"
        description="配置 Bark 与通用 Webhook 通知渠道，测试接收端并追踪每次告警投递状态。"
      >
        <Refresh click={reload} loading={loading} />
      </Heading>}
      <ErrorBox error={testError || error} updatedAt={testError ? undefined : updatedAt} retry={reload} />
      <Panel
        title="Webhook 与 Bark 通知"
        tools={
          <Button type="primary" disabled={!data} onClick={() => setEdit(true)}>
            编辑通知渠道
          </Button>
        }
      >
        <Details
          items={[
            ['通知状态', data ? (data.settings.enabled ? '启用' : '暂停') : '—'],
            ['Bark', channel(data?.settings.barkConfigured)],
            ['通用 Webhook', channel(data?.settings.webhookConfigured)],
            ['告警事件', '证书到期、TLS 检查异常、签发或续期失败、配置部署失败、机器离线'],
          ]}
        />
        <div className="actions gap-top">
          <Button
            disabled={!data?.settings.webhookConfigured || (!!testing && testing !== 'webhook')}
            loading={testing === 'webhook'}
            onClick={() => test('webhook')}
          >
            发送 Webhook 测试
          </Button>
          <Button
            disabled={!data?.settings.barkConfigured || (!!testing && testing !== 'bark')}
            loading={testing === 'bark'}
            onClick={() => test('bark')}
          >
            发送 Bark 测试
          </Button>
        </div>
      </Panel>
      <Panel
        title="告警记录"
        tools={
          <><Segments
            value={tab}
            onChange={(alertTab) => setParams({ alertTab, ...(params.get('tab') === 'deliveries' ? { tab: 'alerts' } : {}) })}
            items={[
              ['events', '事件'],
              ['deliveries', '渠道投递'],
            ]}
          />
          {tab === 'deliveries' && <Button disabled={!data?.deliveries.some((row) => row.canRetry)}
            onClick={() => setRetryAll(true)}>全部重试</Button>}</>
        }
        flush
      >
        {tab === 'events' ? (
          <Grid
            rows={data?.events}
            loading={loading}
            rowKey={(r) => r.id}
            empty="暂无告警事件"
            columns={[
              { title: '时间', cell: (r) => time(r.time) },
              { title: '事件', cell: (r) => r.resourceId && r.resource ? <a className="link-button"
                href={(r.resource === 'node' ? '#nodes/detail?id=' : '#certificates?id=') + ident(r.resourceId)}>
                {r.title}
              </a> : r.title },
              { title: '类型', cell: (r) => <Chip>{r.type}</Chip> },
              { title: '内容', cell: (r) => r.message },
            ]}
          />
        ) : (
          <Grid
            rows={data?.deliveries}
            loading={loading}
            rowKey={(r) => r.id}
            empty="暂无投递记录"
            columns={[
              { title: '时间', cell: (r) => time(r.time) },
              {
                title: '事件',
                cell: (r) => data?.events.find((e) => e.id === r.eventId)?.title || r.eventId,
              },
              { title: '渠道', cell: (r) => r.channel },
              {
                title: '结果',
                cell: (r) => <DeliveryState receipt={r} />,
              },
              { title: 'HTTP', cell: (r) => r.status || '—' },
              { title: '尝试次数', cell: (r) => r.attempt ?? (r.state === 'pending' ? 0 : '—') },
              { title: '下次尝试', cell: (r) => time(r.nextAttemptAt) },
              { title: '原因', cell: (r) => r.error || '—' },
              {
                title: '操作',
                cell: (r) =>
                  r.canRetry ? <LinkButton onClick={() => setRetry(r)}>重新投递</LinkButton> : '—',
              },
            ]}
          />
        )}
      </Panel>
      {retryAll && <FormDialog title="重试失败的告警投递" close={() => setRetryAll(false)} ok="确认重试" submit={async () => {
        let queued = 0
        let failed = 0
        for (const row of data?.deliveries.filter((item) => item.canRetry) || []) {
          try { await request('/deliveries/' + ident(row.id) + '/retry', 'POST', {}); queued++ } catch { failed++ }
        }
        setRetryAll(false); reload()
        if (failed) setTestError(queued + ' 条已排队，' + failed + ' 条无法重试，请刷新投递记录')
        else Message.success(queued + ' 条已加入投递队列')
      }}><p>将当前所有可重试的失败通知加入投递队列。</p></FormDialog>}
      {retry && (
        <FormDialog
          title="重新投递告警"
          ok="加入投递队列"
          close={() => setRetry(undefined)}
          submit={async () => {
            await request('/deliveries/' + ident(retry.id) + '/retry', 'POST', {})
            setRetry(undefined)
            reload()
            Message.success('已加入投递队列')
          }}
        >
          <p>使用当前配置的 {retry.channel} 渠道重新发送这条告警。接收方可能会收到重复通知。</p>
        </FormDialog>
      )}
      {edit && data && <Editor current={data.settings} saved={reload} close={() => setEdit(false)} />}
    </>
  )
}
