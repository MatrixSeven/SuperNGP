import { useState } from 'react'
import { PasskeySettings } from './Passkeys'
import { Button, Message } from '@arco-design/web-react'
import { request, time, useResource } from './api'
import { bytes } from './models'
import type { NodeRow, Policy } from './models'
import { Chip, Details, ErrorBox, Field, FormDialog, Heading, LinkButton, Panel, Refresh, Sheet } from './ui'
import { useHashRoute } from './router'
import GeoIP from './GeoIP'
import Settings from './Settings'
import { BlacklistSettings } from './BlockIP'

interface HistoryRetention {
  days: number
  keep: number
}

export function NginxPolicyDialog({
  initial,
  close,
  saved,
  section = 'all',
}: {
  initial: Policy
  close: () => void
  saved: () => void
  section?: 'all' | 'runtime' | 'logs'
}) {
  const [draft, set] = useState(() => ({
    ...initial,
    workerProcesses: initial.workerProcesses || '',
    workerConnections: initial.workerConnections || 1024,
  }))
  return (
    <FormDialog
      title={section === 'runtime' ? 'Nginx 运行策略' : section === 'logs' ? '日志策略' : 'Nginx 运行与日志策略'}
      close={close}
      ok="保存策略"
      submit={async () => {
        if (draft.workerProcesses !== 'auto' && Number(draft.workerProcesses) > 256)
          throw Error('工作进程数应为 auto 或 1–256。')
        await request('/log-policy', 'PUT', draft)
        saved()
        close()
        Message.success({ content: <>策略已保存，下次发布生效 <a href="#nodes?tab=publish">去发布</a></> })
      }}
    >
      <p className="note">这是全局草稿。保存后，在下一次配置发布时下发到选中的机器。</p>
      {section !== 'logs' && <><div className="form-grid">
        <Field label="Nginx 工作进程数" hint="留空使用默认值。Linux 可填 auto 或 1–256，Windows 固定为 1。">
          <input
            pattern="auto|[1-9][0-9]{0,2}"
            placeholder="auto（Linux 默认）"
            value={draft.workerProcesses}
            onChange={(e) => set({ ...draft, workerProcesses: e.target.value })}
          />
        </Field>
        <Field label="每进程连接数" hint="64–65535，含上游连接；受系统文件描述符上限约束。">
          <input
            required
            type="number"
            min={64}
            max={65535}
            value={draft.workerConnections || ''}
            onChange={(e) => set({ ...draft, workerConnections: Number(e.target.value) })}
          />
        </Field>
      </div>
      <Field label="自定义全局 http 片段" hint="填写 http 块内的指令。机器校验通过后热重载。">
        <textarea rows={4} className="mono" spellCheck={false} value={draft.httpExtra || ''}
          onChange={(e) => set({ ...draft, httpExtra: e.target.value })} />
      </Field></>}
      {section !== 'runtime' && <>
      <label className="check">
        <input
          type="checkbox"
          checked={draft.enabled}
          onChange={(e) => set({ ...draft, enabled: e.target.checked })}
        />
        启用 Nginx 访问日志（Access Log）
      </label>
      <div className="form-grid">
        <Field label="单日志文件上限（MiB）">
          <input
            type="number"
            required
            min={1}
            max={4096}
            value={draft.maxMegabytes}
            onChange={(e) => set({ ...draft, maxMegabytes: Number(e.target.value) })}
          />
        </Field>
        <Field label="保留轮转文件数">
          <input
            type="number"
            required
            min={1}
            max={100}
            value={draft.keepFiles}
            onChange={(e) => set({ ...draft, keepFiles: Number(e.target.value) })}
          />
        </Field>
      </div>
      <Field label="Error 日志等级">
        <select
          value={draft.errorLevel || 'warn'}
          onChange={(e) => set({ ...draft, errorLevel: e.target.value })}
        >
          {['debug', 'info', 'notice', 'warn', 'error', 'crit', 'alert', 'emerg'].map((l) => (
            <option key={l}>{l}</option>
          ))}
        </select>
      </Field></>}
    </FormDialog>
  )
}

const settingsSections = [
  ['runtime', '运行策略'], ['logs', '日志'], ['retention', '数据保留'],
  ['notifications', '告警与通知'], ['security', '访问安全'], ['about', '关于'],
] as const

export function PasswordResetDoc({ close }: { close: () => void }) {
  return <Sheet title="部署文档 · 重置管理员密码" close={close}>
    <p>在 Master 主机，用服务用户运行下方命令。通过该进程的 <code>SUPER_NGP_ADMIN_PASSWORD</code> 环境变量提供新密码。</p>
    <pre>master reset-password --data-dir /var/lib/super-ngp</pre>
    <p>如果部署使用其他数据目录，请传入实际路径。重置后所有后台会话失效。</p>
  </Sheet>
}

interface ConsoleAccess {
  allowlist: string[]
  clientIp: string
}
function AccessSecurity() {
  const access = useResource((signal) => request<ConsoleAccess>('/console-access', 'GET', undefined, signal), [])
  const [password, setPassword] = useState(false)
  const [logout, setLogout] = useState(false)
  const [ranges, setRanges] = useState<string>()
  const [current, setCurrent] = useState('')
  const [next, setNext] = useState('')
  function closePassword() { setPassword(false); setCurrent(''); setNext('') }
  return <>
    <Panel title="控制台 IP 白名单" tools={
      <Button disabled={!access.data} onClick={() => setRanges(access.data!.allowlist.join('\n'))}>编辑白名单</Button>
    }>
      <ErrorBox error={access.error} />
      <Details items={[
        ['当前来源 IP', access.data?.clientIp || '—'],
        ['允许访问', access.data?.allowlist.length ? access.data.allowlist.join(' · ') : '未启用'],
      ]} />
    </Panel>
    <Panel title="管理员账户" tools={<Button type="primary" onClick={() => setPassword(true)}>修改密码</Button>}>
      <Details items={[[ '会话时长', '登录后 12 小时' ]]} />
      <LinkButton onClick={() => setLogout(true)}>退出其他会话</LinkButton>
    </Panel>
    <PasskeySettings />
    <BlacklistSettings />
    {password && <FormDialog title="修改管理员密码" close={closePassword} submit={async () => {
      await request('/account/password', 'PUT', { currentPassword: current, newPassword: next })
      closePassword(); Message.success('密码已生效，其他会话已退出')
    }}>
      <Field label="当前密码"><input required type="password" autoComplete="current-password" value={current}
        onChange={(e) => setCurrent(e.target.value)} /></Field>
      <Field label="新密码" hint="10–72 字节"><input required minLength={10} maxLength={72} type="password"
        autoComplete="new-password" value={next} onChange={(e) => setNext(e.target.value)} /></Field>
    </FormDialog>}
    {logout && <FormDialog title="退出其他会话" close={() => setLogout(false)} ok="确认退出" danger submit={async () => {
      const result = await request<{ removed: number }>('/account/logout-others', 'POST', {})
      setLogout(false); Message.success('已退出 ' + result.removed + ' 个其他会话')
    }}><p>其他设备需重新登录，当前会话可以继续使用。</p></FormDialog>}
    {ranges !== undefined && <FormDialog title="控制台 IP 白名单" close={() => setRanges(undefined)} ok="确认保存"
      submit={async () => {
        await request('/console-access', 'PUT', { allowlist: ranges.split(/[,\s]+/).filter(Boolean) })
        setRanges(undefined); access.reload(); Message.success('白名单已生效')
      }}>
      <Field label="允许访问的 IP / CIDR" hint={'每行一项，留空关闭。保留当前来源 ' + (access.data?.clientIp || 'IP') + '，避免断开控制台。'}>
        <textarea rows={5} className="mono" value={ranges} onChange={(e) => setRanges(e.target.value)} />
      </Field>
    </FormDialog>}
  </>
}

function About() {
  const [help, setHelp] = useState(false)
  const data = useResource((signal) => request<{
    version: string; goVersion: string; platform: string; revision?: string; builtAt?: string; dataBytes: number
  }>('/system/about', 'GET', undefined, signal), [])
  return <Panel title="关于" tools={<Refresh click={data.reload} loading={data.loading} />}>
    <ErrorBox error={data.error} />
    <Details items={[
      ['Master 版本', data.data?.version], ['构建平台', data.data?.platform],
      ['Go 版本', data.data?.goVersion], ['源代码版本', data.data?.revision],
      ['提交时间', time(data.data?.builtAt)], ['数据目录用量', data.data && bytes(data.data.dataBytes)],
    ]} />
    <LinkButton onClick={() => setHelp(true)}>查看备份说明</LinkButton>
    {help && <Sheet title="部署文档 · 在线备份" close={() => setHelp(false)}>
      <p>在 Master 主机运行备份命令，目标须是数据目录之外的新目录。备份包含 SQLite、ACME 账户和升级包。</p>
      <pre>master backup --data-dir /var/lib/super-ngp --output /var/lib/super-ngp-backups/backup</pre>
      <p>使用专属系统账号保管备份。外置 HTTPS 证书和配置按部署方式另行保存。</p>
    </Sheet>}
  </Panel>
}

function LogRotationPublish({ close }: { close: () => void }) {
  const nodes = useResource((signal) => request<NodeRow[]>('/nodes?view=summary', 'GET', undefined, signal), [])
  const [nodeId, setNodeId] = useState('')
  const [revision, setRevision] = useState<number>()
  const active = nodes.data?.filter((node) => node.status !== 'retired' && node.appliedRevision === node.desiredRevision)
  const node = active?.find((n) => n.id === nodeId)
  if (revision !== undefined) return <Sheet title="日志轮转策略已下发" close={close}>
    <p>{node?.name || '机器'} · 版本 #{revision}，机器连接后校验并应用。</p>
    <a href={'#nodes/detail?id=' + encodeURIComponent(nodeId) + '&tab=tasks'}>跟踪机器任务</a>
  </Sheet>
  return <FormDialog title="发布轮转策略" close={close} ok="确认下发" disabled={!node} submit={async () => {
    if (!node) return
    const result = await request<{ revision: number }>('/log-policy/publish-rotation', 'POST', {
      nodeId, expectedRevision: node.appliedRevision,
    })
    setRevision(result.revision)
  }}>
    <ErrorBox error={nodes.error} />
    <Field label="机器" hint="将单文件大小和保留份数下发给选中的机器。">
      <select required value={nodeId} onChange={(e) => setNodeId(e.target.value)}>
        <option value="">选择机器</option>
        {active?.map((machine) => <option value={machine.id} key={machine.id}>{machine.name}</option>)}
      </select>
    </Field>
  </FormDialog>
}

export default function SystemSettings() {
  const { params, setParams } = useHashRoute()
  const section = settingsSections.find(([key]) => key === params.get('section'))?.[0] || 'runtime'
  const [editPolicy, setEditPolicy] = useState<'runtime' | 'logs'>()
  const [editMetricDays, setEditMetricDays] = useState<number>()
  const [editHistory, setEditHistory] = useState<HistoryRetention>()
  const [prune, setPrune] = useState(false)
  const [rotation, setRotation] = useState(false)
  const isPolicy = section === 'runtime' || section === 'logs'
  const policy = useResource((signal) => isPolicy
    ? request<Policy>('/log-policy', 'GET', undefined, signal) : Promise.resolve(undefined), [isPolicy])
  const historyState = useResource(async (signal) => {
    if (section !== 'retention') return undefined
    const [retention, history] = await Promise.all([
      request<{ days: number; nextMaintenance?: string }>('/retention', 'GET', undefined, signal),
      request<HistoryRetention>('/history-retention', 'GET', undefined, signal),
    ])
    return { retention, history }
  }, [section === 'retention'])
  const data = historyState.data
  const saved = () => { policy.reload(); historyState.reload() }
  return <>
    <Heading title="系统设置" />
    <div className="ngp-settings-layout">
      <nav className="ngp-settings-nav" aria-label="系统设置分区">
        {settingsSections.map(([id, label]) => <button type="button" className={id === section ? 'active' : ''}
          key={id} aria-current={id === section ? 'page' : undefined} onClick={() => setParams({ section: id })}>{label}</button>)}
      </nav>
      <div className="stack">
        <ErrorBox error={policy.error || historyState.error} />
        {section === 'runtime' && <Panel title="Nginx 运行策略" tools={
          <Button type="primary" disabled={!policy.data} onClick={() => setEditPolicy('runtime')}>编辑运行策略</Button>
        }>
          <Details items={[
            ['工作进程数', policy.data?.workerProcesses || 'auto（Linux 默认）'],
            ['每进程连接数', policy.data?.workerConnections || 1024],
            ['HTTP/2', '机器上的 Nginx 支持 HTTP/2 时，可在服务的 HTTPS 入口启用。'],
            ['全局 http 片段', policy.data?.httpExtra ? <pre>{policy.data.httpExtra}</pre> : '—'],
          ]} />
          <p className="hint">保存后在 <a href="#nodes?tab=publish">配置发布</a> 下发生效。</p>
        </Panel>}
        {section === 'logs' && <>
          <Panel title="日志策略" tools={<>
            <Button disabled={!policy.data} onClick={() => setRotation(true)}>发布轮转策略</Button>
            <Button type="primary" disabled={!policy.data} onClick={() => setEditPolicy('logs')}>编辑日志策略</Button>
          </>}>
            <Details items={[
              ['访问日志', policy.data && <Chip tone={policy.data.enabled ? 'good' : 'neutral'}>{policy.data.enabled ? '已启用' : '已关闭'}</Chip>],
              ['错误日志等级', policy.data?.errorLevel || 'warn'],
              ['单文件轮转上限', policy.data && policy.data.maxMegabytes + ' MiB'],
              ['保留份数', policy.data && policy.data.keepFiles + ' 份'],
            ]} />
          </Panel>
          <GeoIP embedded />
        </>}
        {section === 'retention' && <Panel title="数据保留" tools={<>
          <Button disabled={!data} onClick={() => setPrune(true)}>立即清理</Button>
          <Button disabled={!data} onClick={() => setEditMetricDays(data?.retention.days)}>修改指标保留</Button>
          <Button type="primary" disabled={!data} onClick={() => setEditHistory(data?.history)}>修改修订保留</Button>
        </>}>
          <Details items={[
            ['历史指标保留', data && data.retention.days + ' 天'],
            ['配置修订保留', data && data.history.days + ' 天'],
            ['每台至少保留', data && data.history.keep + ' 个修订'],
            ['下次维护', time(data?.retention.nextMaintenance)],
          ]} />
        </Panel>}
        {section === 'notifications' && <Settings embedded />}
        {section === 'security' && <AccessSecurity />}
        {section === 'about' && <About />}
      </div>
    </div>
    {editPolicy && policy.data && <NginxPolicyDialog section={editPolicy} initial={policy.data}
      close={() => setEditPolicy(undefined)} saved={saved} />}
    {rotation && <LogRotationPublish close={() => setRotation(false)} />}
    {prune && <FormDialog title="清理历史修订" close={() => setPrune(false)} ok="确认清理" danger submit={async () => {
      const result = await request<{ removed: number }>('/history-retention/prune', 'POST', {})
      setPrune(false); saved(); Message.success('已清理 ' + result.removed + ' 个历史修订')
    }}><p>按当前保留规则清理历史修订。机器使用中、待生效、恢复与迁移涉及的修订受保护。</p></FormDialog>}

      {editMetricDays !== undefined && (
        <FormDialog
          title="修改历史指标保留天数"
          ok="保存"
          close={() => setEditMetricDays(undefined)}
          submit={async () => {
            await request('/retention', 'PUT', { days: editMetricDays })
            setEditMetricDays(undefined)
            saved()
            Message.success('指标保留天数已更新')
          }}
        >
          <Field label="保留天数" hint="缩短保留周期后，超出期限的历史采样将在维护周期被清理。">
            <input
              required
              type="number"
              min={1}
              max={90}
              value={editMetricDays}
              onChange={(e) => setEditMetricDays(Number(e.target.value))}
            />
          </Field>
        </FormDialog>
      )}

      {editHistory && (
        <FormDialog
          title="修改配置修订保留策略"
          ok="保存"
          close={() => setEditHistory(undefined)}
          submit={async () => {
            await request('/history-retention', 'PUT', editHistory)
            setEditHistory(undefined)
            saved()
            Message.success('修订保留策略已保存')
          }}
        >
          <Field label="保留最近天数">
            <input
              type="number"
              min={1}
              max={3650}
              required
              value={editHistory.days}
              onChange={(e) => setEditHistory({ ...editHistory, days: Number(e.target.value) })}
            />
          </Field>
          <Field label="每台机器至少保留的版本数">
            <input
              type="number"
              min={1}
              max={1000}
              required
              value={editHistory.keep}
              onChange={(e) => setEditHistory({ ...editHistory, keep: Number(e.target.value) })}
            />
          </Field>
          <p className="hint">
            正在使用的版本、未确认的下发版本，以及恢复、迁移和 HTTP-01 签发任务涉及的历史会额外保留。
          </p>
        </FormDialog>
      )}
    </>
}
