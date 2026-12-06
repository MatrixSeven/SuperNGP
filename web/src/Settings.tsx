import { useState } from 'react'
import { Button, Message } from '@arco-design/web-react'
import { message, request, time, useResource } from './api'
import {
  Chip,
  Details,
  ErrorBox,
  Field,
  FormDialog,
  Grid,
  Heading,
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
}
interface Delivery {
  id: string
  eventId: string
  channel: string
  time: string
  ok: boolean
  status: number
  error: string
}
function Editor({ current, close, saved }: { current: Settings; close: () => void; saved: () => void }) {
  const [enabled, setEnabled] = useState(current.enabled),
    [bark, setBark] = useState(''),
    [webhook, setWebhook] = useState(''),
    [removeBark, setRemoveBark] = useState(false),
    [removeWebhook, setRemoveWebhook] = useState(false)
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
      }}
    >
      <label className="check">
        <input type="checkbox" checked={enabled} onChange={(e) => setEnabled(e.target.checked)} />
        启用告警通知
      </label>
      <Field
        label="Bark 推送地址"
        hint={
          current.barkConfigured ? '已配置，留空保留原地址。' : '填写包含设备 Key 的完整 Bark 推送 URL。'
        }
      >
        <input
          type="password"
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
          type="password"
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
export default function SettingsPage() {
  const [retention, setRetention] = useState<number>(),
    [edit, setEdit] = useState(false),
    [testing, setTesting] = useState(''),
    [testError, setTestError] = useState(''),
    [tab, setTab] = useState<'events' | 'deliveries'>('events')
  const { data, error, loading, reload } = useResource(
    async (s) => {
      const [settings, events, deliveries, retention] = await Promise.all([
        request<Settings>('/notifications', 'GET', undefined, s),
        request<Event[]>('/events', 'GET', undefined, s),
        request<Delivery[]>('/deliveries', 'GET', undefined, s),
        request<{ days: number }>('/retention', 'GET', undefined, s),
      ])
      return { settings, events, deliveries, retention }
    },
    [],
    15000,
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
      setTab('deliveries')
      reload()
    }
  }
  const channel = (v?: boolean) => (
    <Chip tone={v ? 'good' : 'neutral'}>{v === undefined ? '—' : v ? '已配置' : '未配置'}</Chip>
  )
  return (
    <>
      <Heading
        title="Webhook 与告警"
        description="设置 Bark 与通用 Webhook，测试接收端并查看每次投递结果。"
      >
        <Refresh click={reload} loading={loading} />
      </Heading>
      <ErrorBox error={testError || error} />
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
            ['告警事件', '证书到期、TLS 检查异常、签发或续期失败、配置部署失败、Worker 离线'],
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
        title="指标数据保留"
        tools={
          <Button disabled={!data} onClick={() => setRetention(data?.retention.days)}>
            修改保留天数
          </Button>
        }
      >
        <p className="hint">
          Master 保存最近 {data?.retention.days ?? '—'} 天的节点采样，供历史趋势和报表查询。
        </p>
      </Panel>
      {retention !== undefined && (
        <FormDialog
          title="修改历史指标保留天数"
          close={() => setRetention(undefined)}
          submit={async () => {
            await request('/retention', 'PUT', { days: retention })
            setRetention(undefined)
            reload()
          }}
        >
          <Field label="保留天数" hint="缩短保留周期后，超出期限的历史采样会被清理。">
            <input
              required
              type="number"
              min={1}
              max={90}
              value={retention}
              onChange={(e) => setRetention(Number(e.target.value))}
            />
          </Field>
        </FormDialog>
      )}
      <Panel
        title="告警记录"
        tools={
          <Segments
            value={tab}
            onChange={setTab}
            items={[
              ['events', '事件'],
              ['deliveries', '渠道投递'],
            ]}
          />
        }
        flush
      >
        {tab === 'events' ? (
          <Grid
            rows={data?.events}
            rowKey={(r) => r.id}
            empty="暂无告警事件"
            columns={[
              { title: '时间', cell: (r) => time(r.time) },
              { title: '事件', cell: (r) => r.title },
              { title: '类型', cell: (r) => <Chip>{r.type}</Chip> },
              { title: '内容', cell: (r) => r.message },
            ]}
          />
        ) : (
          <Grid
            rows={data?.deliveries}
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
                cell: (r) => <Chip tone={r.ok ? 'good' : 'bad'}>{r.ok ? '已送达' : '失败'}</Chip>,
              },
              { title: 'HTTP', cell: (r) => r.status || '—' },
              { title: '原因', cell: (r) => r.error || '—' },
            ]}
          />
        )}
      </Panel>
      {edit && data && <Editor current={data.settings} saved={reload} close={() => setEdit(false)} />}
    </>
  )
}
