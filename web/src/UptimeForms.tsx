import { useState } from 'react'
import { Button, Message } from '@arco-design/web-react'
import { ident, request } from './api'
import { Collapsible, ErrorBox, Field, FilterBar, FormDialog, Grid } from './ui'
import { rootDomain } from './domains'
import type { NodeRow, Site } from './models'
import { channelNames } from './NotificationChannels'
import type { NotificationChannel } from './NotificationChannels'
import { importMonitorURL, monitorIntervals, monitorTypes, newMonitor, probeTargetKey } from './uptime-models'
import type { Monitor, MonitorInput, MonitorType } from './uptime-models'

export function ChannelPicker({ channels, ids, onChange }: {
  channels: NotificationChannel[]; ids: string[]; onChange: (ids: string[]) => void
}) {
  return <fieldset className="uptime-channel-picker">
    <legend>通知渠道 <a className="link-button" href="#alerts?alertTab=channels" target="_blank" rel="noopener noreferrer">管理渠道 ↗</a></legend>
    {!channels.length && <span className="hint">暂无渠道</span>}
    {channels.map((channel) => <label className="check" key={channel.id}>
      <input type="checkbox" checked={ids.includes(channel.id)} onChange={(e) => onChange(e.target.checked
        ? [...ids, channel.id] : ids.filter((id) => id !== channel.id))} />
      {channel.name} <small className="hint">{channelNames[channel.type]}{!channel.enabled && ' · 已停用'}</small>
    </label>)}
  </fieldset>
}

export function MonitorForm({ current, copy, channels, sites, groups, close, saved }: {
  current?: Monitor; copy?: boolean; channels: NotificationChannel[]; sites: Site[]; groups: string[]
  close: () => void; saved: (monitor: Monitor) => void
}) {
  const [form, setForm] = useState<MonitorInput>(() => current ? { ...current, name: current.name + (copy ? ' 副本' : '') } :
    newMonitor(channels.filter((c) => c.enabled && c.isDefault).map((c) => c.id)))
  const [rawHeaders, setRawHeaders] = useState('')
  const edit = current && !copy
  const change = (patch: Partial<MonitorInput>) => setForm((prev) => ({ ...prev, ...patch }))
  const input = (field: 'name' | 'url' | 'host' | 'keyword' | 'expected' | 'resolver' | 'statusCodes', label: string, required = false, placeholder = '') =>
    <Field label={label}><input required={required} placeholder={placeholder} value={form[field] || ''}
      onChange={(e) => change({ [field]: e.target.value })} /></Field>
  const integer = (field: 'port' | 'timeout' | 'retries' | 'retryInterval', label: string, min: number, max: number) =>
    <Field label={label}><input type="number" required min={min} max={max} value={form[field] ?? ''}
      onChange={(e) => change({ [field]: Number(e.target.value) })} /></Field>
  const web = form.type === 'http' || form.type === 'keyword'
  const changedTarget = edit && probeTargetKey(form) !== probeTargetKey(current)
  const bound = sites.find((row) => row.id === form.siteId)
  return <FormDialog title={edit ? '编辑监控' : copy ? '复制监控' : '新建监控'} drawer close={close} submit={async () => {
    let headers: Record<string, string> | undefined
    if (rawHeaders.trim()) {
      try { headers = JSON.parse(rawHeaders) } catch { throw Error('请求头需要使用 JSON 对象') }
      if (!headers || Array.isArray(headers) || typeof headers !== 'object' || Object.values(headers).some((v) => typeof v !== 'string')) {
        throw Error('请求头需要使用名称到字符串值的 JSON 对象')
      }
    }
    const row = await request<Monitor>('/uptime/monitors' + (edit ? '/' + ident(current.id) : ''), edit ? 'PUT' : 'POST',
      { ...form, headers, ...(copy && current ? { copyFrom: current.id } : {}) })
    saved(row)
  }}>
    <div className="form-stack monitor-form">
      <section><h3>基础</h3>
        {input('name', '监控名称', true)}
        <Field label="分组"><input list="uptime-groups" value={form.group} placeholder="选择或输入分组"
          onChange={(e) => change({ group: e.target.value })} /></Field>
        <datalist id="uptime-groups">{groups.map((item) => <option key={item} value={item} />)}</datalist>
        <Field label="探测类型"><select value={form.type} onChange={(e) => {
          const type = e.target.value as MonitorType
          change({ type, method: type === 'keyword' && form.method === 'HEAD' ? 'GET' : form.method })
        }}>
          {Object.entries(monitorTypes).map(([key, label]) => <option key={key} value={key}>{label}</option>)}
        </select></Field>
        {web ? input('url', '目标 URL', true, 'https://example.com/healthz') : input('host', form.type === 'dns' ? '域名' : '主机名或 IP', true)}
        {form.type === 'tcp' && integer('port', '端口', 1, 65535)}
        {form.type === 'keyword' && <>
          {input('keyword', '关键字', true)}
          <Field label="匹配模式"><select value={form.keywordAbsent ? 'absent' : 'present'} onChange={(e) => change({ keywordAbsent: e.target.value === 'absent' })}>
            <option value="present">包含</option><option value="absent">不包含</option>
          </select></Field>
        </>}
        {form.type === 'dns' && <>
          <Field label="记录类型"><select value={form.recordType} onChange={(e) => change({ recordType: e.target.value })}>
            {['A', 'AAAA', 'CNAME', 'TXT'].map((item) => <option key={item} value={item}>{item}</option>)}
          </select></Field>
          {input('expected', '期望包含值（可选）')}
          {input('resolver', '解析器（可选）', false, '系统 DNS')}
        </>}
      </section>
      {changedTarget && <div className="note" role="status">
        探测目标已改变。保存将结束原事件，取消待发通知，清空探测历史并重新统计可用率。原告警及投递回执仍可查看。如需保留原监控，请取消并使用「复制」。
      </div>}
      <section><h3>调度与告警</h3>
        <div className="uptime-form-grid">
          <Field label="探测间隔"><select value={form.interval} onChange={(e) => {
            const interval = Number(e.target.value)
            change({ interval, timeout: Math.min(form.timeout, interval - 1) })
          }}>{monitorIntervals.map((n) => <option key={n} value={n}>{n} 秒</option>)}</select></Field>
          {integer('timeout', '超时（秒）', 1, Math.min(30, form.interval - 1))}
          {integer('retries', '失败后重试次数', 0, 5)}
          {integer('retryInterval', '重试间隔（秒）', 1, 300)}
          <Field label="故障重发间隔"><select value={form.resendMinutes} onChange={(e) => change({ resendMinutes: Number(e.target.value) })}>
            <option value={0}>仅变化时通知</option>{[30, 60, 180].map((n) => <option key={n} value={n}>每 {n} 分钟</option>)}
          </select></Field>
        </div>
        <ChannelPicker channels={channels} ids={form.channelIds} onChange={(channelIds) => change({ channelIds })} />
      </section>
      <Collapsible className="uptime-advanced" title="高级选项">
        {web && <>
          <Field label="HTTP 方法"><select value={form.method} onChange={(e) => change({ method: e.target.value })}>
            {['GET', 'HEAD', 'POST'].map((item) => <option key={item} value={item} disabled={item === 'HEAD' && form.type === 'keyword'}>{item}</option>)}
          </select></Field>
          {input('statusCodes', '期望状态码', true, '200-299 或 200,301,401')}
          <Field label="自定义 Headers" hint={current?.headersConfigured ? '已配置，留空保留。填写 {} 清空。' : '使用名称到字符串值的 JSON 对象。'}>
            <textarea rows={3} value={rawHeaders} onChange={(e) => setRawHeaders(e.target.value)} />
          </Field>
          <label className="check"><input type="checkbox" checked={form.followRedirect} onChange={(e) => change({ followRedirect: e.target.checked })} />跟随重定向</label>
          <label className="check"><input type="checkbox" checked={form.ignoreTLS} onChange={(e) => change({ ignoreTLS: e.target.checked })} />忽略证书校验错误</label>
        </>}
        <Field label="关联服务"><select value={form.siteId || ''} onChange={(e) => change({ siteId: e.target.value, domain: '' })}>
          <option value="">无</option>
          {sites.map((row) => <option key={row.id} value={row.id}>{row.name}</option>)}
          {form.siteId && !bound && <option value={form.siteId}>原服务已移除</option>}
        </select></Field>
        {bound && <Field label="关联域名"><select value={form.domain || ''} onChange={(e) => change({ domain: e.target.value })}>
          <option value="">整个服务</option>{bound.domains.map((domain) => <option key={domain} value={domain}>{domain}</option>)}
          {form.domain && !bound.domains.includes(form.domain) && <option value={form.domain}>原域名已解绑</option>}
        </select></Field>}
      </Collapsible>
    </div>
  </FormDialog>
}

export function ImportMonitors({ sites, nodes, monitors, channels, loading, error, close, saved }: {
  sites: Site[]; nodes: NodeRow[]; monitors: Monitor[]; channels: NotificationChannel[]
  loading: boolean; error?: string; close: () => void; saved: () => void
}) {
  const [root, setRoot] = useState('')
  const [node, setNode] = useState('')
  const [group, setGroup] = useState('')
  const [interval, setInterval] = useState(60)
  const [ids, setIDs] = useState(() => channels.filter((c) => c.enabled && c.isDefault).map((c) => c.id))
  const [selected, setSelected] = useState<string[]>([])
  const existing = new Set(monitors.filter((m) => m.siteId && m.domain).map((m) => m.siteId + '|' + m.domain))
  const existingURLs = new Set(monitors.filter((m) => m.type === 'http' || m.type === 'keyword').map((m) => m.url?.replace(/\/$/, '')))
  const entries = sites.flatMap((site) => [...new Set(site.domains)].flatMap((domain) => {
    const key = site.id + '|' + domain
    const url = importMonitorURL(site, domain)
    return url && !existing.has(key) && !existingURLs.has(url.replace(/\/$/, '')) ? [{ site, domain, url, key, zone: rootDomain(domain) }] : []
  }))
  const rows = entries.filter((row) => (!root || row.zone === root) && (!node || row.site.nodeIds?.includes(node)))
  const eligible = new Set(entries.map((row) => row.key))
  const keys = selected.filter((key) => eligible.has(key))
  return <FormDialog title="从受管服务导入" wide close={close} ok={'导入 ' + keys.length + ' 个监控项'} disabled={!keys.length || !!error}
    submit={async () => {
      const result = await request<{ created: number; skipped: number }>('/uptime/monitors/import-services', 'POST', {
        entries: entries.filter((row) => keys.includes(row.key)).map(({ site, domain }) => ({ siteId: site.id, domain })), group, interval, channelIds: ids,
      })
      Message.success('已导入 ' + result.created + ' 个监控项' + (result.skipped ? '，跳过 ' + result.skipped + ' 个' : ''))
      close(); saved()
    }}>
    <div className="form-stack">
      <ErrorBox error={error} />
      <FilterBar>
        <select className="compact-select" aria-label="按根域名筛选" value={root} onChange={(e) => setRoot(e.target.value)}>
          <option value="">全部根域名</option>{[...new Set(entries.map((row) => row.zone))].sort().map((zone) => <option key={zone}>{zone}</option>)}
        </select>
        <select className="compact-select" aria-label="按机器筛选" value={node} onChange={(e) => setNode(e.target.value)}>
          <option value="">全部机器</option>{nodes.map((n) => <option key={n.id} value={n.id}>{n.name}</option>)}
        </select>
        <Button htmlType="button" disabled={!rows.length} onClick={() => setSelected([...new Set([...keys, ...rows.map((row) => row.key)])])}>全选当前结果</Button>
        <Button htmlType="button" disabled={!keys.length} onClick={() => setSelected([])}>清空选择</Button>
      </FilterBar>
      <Grid rows={rows} loading={loading} rowKey={(row) => row.key} empty="没有可导入的域名" paginate
        rowSelection={{ selectedRowKeys: keys, onChange: (keys) => setSelected(keys.map(String)) }}
        columns={[{ title: '域名', cell: (row) => row.domain }, { title: '服务', cell: (row) => row.site.name }, { title: '地址', cell: (row) => row.url }]} />
      <div className="uptime-form-grid">
        <Field label="默认分组"><input value={group} onChange={(e) => setGroup(e.target.value)} /></Field>
        <Field label="探测间隔"><select value={interval} onChange={(e) => setInterval(+e.target.value)}>
          {monitorIntervals.map((n) => <option key={n} value={n}>{n} 秒</option>)}
        </select></Field>
      </div>
      <ChannelPicker channels={channels} ids={ids} onChange={setIDs} />
    </div>
  </FormDialog>
}
