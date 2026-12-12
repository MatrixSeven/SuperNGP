import { useState } from 'react'
import { Button, Message, Switch } from '@arco-design/web-react'
import { IconCodeBlock, IconEmail, IconMessage, IconNotification, IconPlus, IconSend } from '@arco-design/web-react/icon'
import { ident, message, request } from './api'
import { Chip, ErrorBox, Field, FormDialog, Panel } from './ui'

export type ChannelType = 'bark' | 'feishu' | 'wecom' | 'dingtalk' | 'telegram' | 'webhook'
export interface NotificationChannel {
  oldestPendingSeconds?: number
  id: string
  name: string
  type: ChannelType
  enabled: boolean
  isDefault: boolean
  systemAlerts: boolean
  config: Record<string, string>
  configured: string[]
}
export interface NotificationReceipt {
  id: string
  eventId: string
  channel: string
  channelName?: string
  channelType?: ChannelType
  incidentId?: string
  elapsedMs?: number
  time: string
  ok: boolean
  status: number
  error?: string
  state?: string
  attempt?: number
  nextAttemptAt?: string
  canRetry?: boolean
}

export const channelNames: Record<ChannelType, string> = {
  bark: 'Bark', feishu: '飞书', wecom: '企业微信', dingtalk: '钉钉', telegram: 'Telegram Bot', webhook: '通用 Webhook',
}
const icons = {
  bark: IconNotification, feishu: IconSend, wecom: IconMessage, dingtalk: IconEmail, telegram: IconSend, webhook: IconCodeBlock,
}
const blankChannel: NotificationChannel = { id: '', name: '', type: 'bark', enabled: true, isDefault: false, systemAlerts: false, config: {}, configured: [] }
const channelPath = (id: string) => '/notification-channels' + (id ? '/' + ident(id) : '')

export function receiptMessage(receipt: NotificationReceipt) {
  return [receipt.ok ? '测试消息已送达' : receipt.error || '测试消息发送失败',
    receipt.status ? 'HTTP ' + receipt.status : '', receipt.elapsedMs !== undefined ? receipt.elapsedMs + ' ms' : ''].filter(Boolean).join(' · ')
}

function ChannelEditor({ current, close, saved, tested }: {
  current: NotificationChannel; close: () => void; saved: () => void; tested: () => void
}) {
  const [model, setModel] = useState(current)
  const [busy, setBusy] = useState(false)
  const [receipt, setReceipt] = useState<NotificationReceipt>()
  const [error, setError] = useState('')
  const change = (patch: Partial<NotificationChannel>) => setModel((prev) => ({ ...prev, ...patch }))
  const setConfig = (key: string, value: string) => setModel((prev) => ({ ...prev, config: { ...prev.config, [key]: value } }))
  const configured = (key: string) => current.configured.includes(key)
  const field = (key: string, label: string, required = false, secret = false) => <Field label={label}
    hint={configured(key) ? '已配置，留空保留原值。' : undefined}>
    <input type={secret ? 'password' : 'text'} autoComplete="off" required={required && !configured(key)}
      value={model.config[key] || ''} onChange={(e) => setConfig(key, e.target.value)} />
  </Field>
  const payload = { ...model, name: model.name.trim() || channelNames[model.type] }
  async function test() {
    setBusy(true); setError(''); setReceipt(undefined)
    try {
      setReceipt(await request<NotificationReceipt>(channelPath(model.id) + '/test', 'POST', payload))
      tested()
    } catch (error) {
      setError(message(error))
    } finally {
      setBusy(false)
    }
  }
  return <FormDialog title={current.id ? '编辑通知渠道' : '新建通知渠道'} close={close} disabled={busy} submit={async () => {
    await request(channelPath(model.id), model.id ? 'PUT' : 'POST', payload)
    saved()
    close()
  }}>
    <div className="form-stack monitor-form">
      <Field label="名称"><input autoFocus maxLength={100} placeholder={channelNames[model.type]} value={model.name}
        onChange={(e) => change({ name: e.target.value })} /></Field>
      <Field label="类型"><select disabled={!!model.id} value={model.type} onChange={(e) => change({ type: e.target.value as ChannelType, config: {} })}>
        {Object.entries(channelNames).map(([type, title]) => <option key={type} value={type}>{title}</option>)}
      </select></Field>
      {model.type === 'telegram' ? <>
        {field('token', 'Bot Token', true, true)}
        {field('chatId', 'Chat ID', true)}
        {field('baseUrl', 'API 反代地址（可选）', false, true)}
      </> : <>
        {field('url', model.type === 'bark' ? 'Bark 推送 URL' : 'Webhook URL', true, true)}
        {(model.type === 'feishu' || model.type === 'dingtalk' || model.type === 'webhook') && field('secret', '签名密钥（可选）', false, true)}
      </>}
      {model.type === 'bark' && <>
        <Field label="分组名"><input placeholder="Super NGP" value={model.config.group || ''} onChange={(e) => setConfig('group', e.target.value)} /></Field>
        <Field label="通知级别"><select value={model.config.level || ''} onChange={(e) => setConfig('level', e.target.value)}>
          <option value="">自动</option><option value="active">常规（active）</option>
          <option value="timeSensitive">时效性（timeSensitive）</option><option value="critical">重要（critical）</option>
        </select></Field>
        {field('sound', '铃声（可选）')}
      </>}
      {model.type === 'webhook' && <Field label="自定义请求头（可选）" hint={configured('headers') ? '已配置，留空保留原值，输入 {} 清空。' : '使用 JSON 对象，如 {"Authorization":"Bearer …"}。'}>
        <textarea rows={3} value={model.config.headers || ''} onChange={(e) => setConfig('headers', e.target.value)} />
      </Field>}
      <div className="actions">
        <label className="check"><input type="checkbox" checked={model.enabled} onChange={(e) => change({ enabled: e.target.checked })} />启用</label>
        <label className="check"><input type="checkbox" checked={model.isDefault} onChange={(e) => change({ isDefault: e.target.checked })} />新建监控默认勾选</label>
        <label className="check"><input type="checkbox" checked={model.systemAlerts} onChange={(e) => change({ systemAlerts: e.target.checked })} />接收系统告警</label>
      </div>
      <div className="actions">
        <Button htmlType="button" loading={busy} onClick={() => void test()}>发送测试消息</Button>
        {receipt && <span role="status" className={receipt.ok ? 'hint' : undefined}>{receiptMessage(receipt)}</span>}
      </div>
      <ErrorBox error={error} />
    </div>
  </FormDialog>
}

export default function NotificationChannels({ channels, loading, reload, tested }: {
  channels?: NotificationChannel[]; loading?: boolean; reload: () => void; tested: () => void
}) {
  const [editor, setEditor] = useState<NotificationChannel>()
  const [deleting, setDeleting] = useState<NotificationChannel>()
  const [busy, setBusy] = useState('')
  const [receipt, setReceipt] = useState<{ name: string; result: NotificationReceipt }>()
  const [error, setError] = useState('')
  async function act(channel: NotificationChannel, test: boolean) {
    setBusy(channel.id); setError(''); setReceipt(undefined)
    try {
      if (test) {
        const result = await request<NotificationReceipt>(channelPath(channel.id) + '/test', 'POST')
        setReceipt({ name: channel.name, result }); tested()
      } else {
        await request(channelPath(channel.id), 'PUT', { ...channel, enabled: !channel.enabled })
        reload()
      }
    } catch (error) {
      setError(message(error))
    } finally {
      setBusy('')
    }
  }
  return <>
    <Panel title="通知渠道" tools={<Button type="primary" icon={<IconPlus />} onClick={() => setEditor(blankChannel)}>新建渠道</Button>}>
      <ErrorBox error={error} />
      {receipt && <p className="hint" role="status">{receipt.name} · {receiptMessage(receipt.result)}</p>}
      {!channels?.length && <p className="hint">{loading ? '正在读取…' : '暂无通知渠道'}</p>}
      <div className="notification-cards">
        {channels?.map((channel) => {
          const Icon = icons[channel.type]
          return <article key={channel.id} className="notification-card">
            <header>
              <span className="notification-card-icon"><Icon /></span>
              <div><strong>{channel.name}</strong><small>{channelNames[channel.type]}</small></div>
              <Switch size="small" checked={channel.enabled} disabled={!!busy} aria-label={'启用 ' + channel.name}
                onChange={() => void act(channel, false)} />
            </header>
            <div className="actions notification-card-tags">
              {channel.oldestPendingSeconds != null && <Chip tone="warn">最早待发已等待 {channel.oldestPendingSeconds} 秒</Chip>}
              {channel.isDefault && <Chip tone="blue">默认监控渠道</Chip>}
              {channel.systemAlerts && <Chip>系统告警</Chip>}
            </div>
            <div className="actions">
              <Button loading={busy === channel.id} disabled={!!busy && busy !== channel.id} onClick={() => void act(channel, true)}>发送测试</Button>
              <Button onClick={() => setEditor(channel)}>编辑</Button>
              <Button status="danger" onClick={() => setDeleting(channel)}>删除</Button>
            </div>
          </article>
        })}
      </div>
    </Panel>
    {editor && <ChannelEditor current={editor} close={() => setEditor(undefined)} saved={() => {
      reload(); Message.success('渠道已保存')
    }} tested={tested} />}
    {deleting && <FormDialog title="删除通知渠道" ok="删除渠道" danger close={() => setDeleting(undefined)} submit={async () => {
      await request(channelPath(deleting.id), 'DELETE')
      reload(); tested(); setDeleting(undefined)
    }}><p>将删除「{deleting.name}」并从关联的监控项解绑。</p></FormDialog>}
  </>
}
