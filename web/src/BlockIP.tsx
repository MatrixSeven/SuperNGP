import { useState } from 'react'
import { Button, Input, Message, Radio, Select } from '@arco-design/web-react'
import { ident, message, request, time, useResource } from './api'
import type { NodeRow, Site } from './models'
import { Chip, Collapsible, ErrorBox, Field, FilterBar, FilterPills, FloatingBulkBar, FormDialog, Grid, Heading, LinkButton, Panel, Refresh } from './ui'

import { useHashRoute } from './router'
import { AutoBan } from './AutoBan'

type Receipt = { state: 'draft' | 'queued' | 'applied' | 'failed' | 'outdated' | 'revoke' | 'removing'; error?: string }
export type BlacklistRule = {
  automatic?: boolean
  id: string
  cidr: string
  note?: string
  siteId?: string
  domain?: string
  nodeIds?: string[]
  nodes?: Record<string, Receipt>
  deleted?: boolean
  expired?: boolean
  expiresAt?: string
  hits24h?: number
}
type Rule = BlacklistRule
type Machine = {
  state: 'draft' | 'queued' | 'applied' | 'failed' | 'unchanged' | 'blocked'
  desiredRevision: number
  appliedRevision: number
  draftCount: number
  appliedCount: number
  added: number
  removed: number
  changed: number
  error?: string
  blockedReason?: string
}
export type BlacklistData = { rules: Rule[]; protectedHosts: string[]; machines: Record<string, Machine>; settings: Settings }
type ImportLine = { line: number; address: string; cidr?: string; state: 'valid' | 'duplicate' | 'invalid'; error?: string }
type Publication = { revisions: Record<string, number>; machines: Record<string, Machine>; rules?: Rule[]; skipped?: ImportLine[] }
type Settings = { defaultHours: number }
type LogSource = {
  client?: string
  peer?: string
  headers?: Record<string, string>
  host?: string
  siteId?: string
  path?: string
  status?: number
  initialScope?: 'global' | 'domain'
}

const statusLabels: Record<Receipt['state'], string> = {
  draft: '待下发', queued: '等待回执', applied: '已生效', failed: '下发失败', outdated: '待更新', revoke: '待撤销', removing: '等待撤销回执',
}

const blacklistCapability = 'ip-blacklist'
const supported = (node?: NodeRow) => node?.capabilities?.includes(blacklistCapability) === true
const active = (node: NodeRow) => !node.retiredAt && !node.detachPending && node.status !== 'pending'
const needsPublication = (machine?: Machine) => machine?.state === 'draft' || machine?.state === 'failed'
const normalizeHost = (host?: string) => (host || '').trim().toLowerCase().replace(/\.$/, '')
const covers = (site: Site, host: string) => site.domains.some((name) =>
  name === host || !host.startsWith('*.') && name.startsWith('*.') && host.endsWith(name.slice(1)))
const lifetimes = [[1, '1 小时'], [24, '24 小时'], [168, '7 天'], [720, '30 天'], [0, '永久']] as const

function Expiry({ rule }: { rule: Rule }) {
  if (!rule.expiresAt) return <span>永久</span>
  const days = (new Date(rule.expiresAt).getTime() - Date.now()) / 86400000
  const label = days <= 0 || rule.expired ? '已过期' : days > 1 ? `剩余 ${Math.ceil(days)} 天` :
    days < 1 / 24 ? `剩余 ${Math.ceil(days * 1440)} 分钟` : `剩余 ${Math.ceil(days * 24)} 小时`
  return <span title={time(rule.expiresAt)}>{label}</span>
}

export function BlacklistSettings() {
  const resource = useResource((signal) => request<Settings>('/blacklist/settings', 'GET', undefined, signal), [])
  const [value, setValue] = useState<number>()
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState('')
  async function save() {
    if (value == null) return
    setSaving(true)
    setError('')
    try {
      await request('/blacklist/settings', 'PUT', { defaultHours: value })
      resource.reload()
      setValue(undefined)
      Message.success('默认封禁时长已保存。新规则将采用此时长。')
    } catch (e) {
      setError(message(e))
    } finally {
      setSaving(false)
    }
  }
  return <Panel title="IP 黑名单" tools={<Button type="primary" loading={saving} onClick={() => void save()} disabled={value == null || value === resource.data?.defaultHours}>保存</Button>}>
    <ErrorBox error={error || resource.error} />
    <Field label="默认封禁时长" hint="修改后用于新建封禁规则。">
      <select disabled={resource.loading} value={value ?? resource.data?.defaultHours ?? 24} onChange={(event) => setValue(Number(event.target.value))}>
        {lifetimes.map(([hours, text]) => <option key={hours} value={hours}>{text}</option>)}
      </select>
    </Field>
  </Panel>
}

function nodeOptions(nodes: NodeRow[]) {
  return nodes.map((node) => ({ value: node.id, label: node.name + (node.status === 'offline' ? '（离线）' : '') }))
}

function useTargets() {
  const nodes = useResource((signal) => request<NodeRow[]>('/nodes?view=summary', 'GET', undefined, signal), [], 15000)
  const sites = useResource((signal) => request<Site[]>('/services?view=summary', 'GET', undefined, signal), [])
  return { nodes: nodes.data?.filter(active) || [], sites: sites.data || [], error: nodes.error || sites.error,
    loading: (nodes.loading || sites.loading) && (!nodes.data || !sites.data), refresh: () => { nodes.reload(); sites.reload() } }
}

function proposedForwardedIP(source: LogSource) {
  if (source.client && source.peer && source.client !== source.peer) {
    return { address: source.client, verified: true, via: 'Nginx 实际用于访问控制' }
  }
  for (const name of ['CF-Connecting-IP', 'X-Forwarded-For', 'X-Real-IP']) {
    const address = source.headers?.[name]?.split(',')[0].trim()
    if (!address || address === source.peer || address === source.client || !/^[\da-f.:]+$/i.test(address)) continue
    try {
      const parsed = new URL('http://' + (address.includes(':') ? '[' + address + ']' : address))
      if (parsed.hostname.startsWith('[') || /^\d{1,3}(\.\d{1,3}){3}$/.test(address)) {
        return { address, verified: false, via: name }
      }
    } catch {
      // An invalid forwarding header cannot be a blocking candidate.
    }
  }
}

function PublicationReceipts({ result, nodes, close }: { result: Publication; nodes: NodeRow[]; close: () => void }) {
  const records = useResource((signal) => request<BlacklistData>('/blacklist', 'GET', undefined, signal), [], 5000)
  const liveNodes = useResource((signal) => request<NodeRow[]>('/nodes?view=summary', 'GET', undefined, signal), [], 5000)
  const rows = Object.entries(result.machines).map(([id, saved]) => {
    const live = records.data?.machines[id]
    const node = liveNodes.data?.find((node) => node.id === id) || nodes.find((node) => node.id === id)
    const machine = live?.appliedRevision != null && live.appliedRevision >= saved.desiredRevision &&
      saved.state !== 'blocked' ? { ...saved, state: 'applied' as const } : live &&
      live.desiredRevision >= saved.desiredRevision && live.state === 'failed' ? live : saved
    return { id, machine, node }
  })
  return <FormDialog title="黑名单下发回执" close={close} ok="完成" submit={async () => close()}>
    <ErrorBox error={records.error || liveNodes.error} />
    {result.skipped && <p>导入 {result.rules?.length || 0} 条，跳过 {result.skipped.length} 条。{result.skipped.length > 0 &&
      ` 重复 ${result.skipped.filter((row) => row.state === 'duplicate').length} 条，无效 ${result.skipped.filter((row) => row.state === 'invalid').length} 条。`}</p>}
    <div className="actions"><Refresh click={() => { records.reload(); liveNodes.reload() }} /></div>
    <Grid rows={rows} rowKey={(row) => row.id} empty="规则已保存，暂无承载该规则的机器" columns={[
      { title: '机器', cell: ({ id, node }) => node?.name || id },
      { title: '回执', cell: ({ machine, node }) => <MachineStatus machine={machine} node={node} /> },
    ]} />
  </FormDialog>
}

function addressKey(address: string) {
  try {
    const ip = address.split('/')[0]
    const host = ip.includes(':') ? new URL('http://[' + ip + ']').hostname.slice(1, -1) : new URL('http://' + ip).hostname
    return host + '/' + (address.split('/')[1] || (ip.includes(':') ? '128' : '32'))
  } catch {
    return address
  }
}

type BlacklistScope = Pick<Rule, 'siteId' | 'domain' | 'nodeIds'>

function ScopeFields({ nodes, sites, protectedHosts, source, initial, scope, setScope, setKind }: {
  nodes: NodeRow[]
  sites: Site[]
  protectedHosts: string[]
  source?: LogSource
  initial?: BlacklistScope
  scope: BlacklistScope
  setScope: (scope: BlacklistScope) => void
  setKind: (kind: 'global' | 'domain' | 'nodes') => void
}) {
  const kind = scope.siteId != null ? 'domain' : scope.nodeIds != null ? 'nodes' : 'global'
  const loggedHost = normalizeHost(source?.host)
  const domainRows = sites.flatMap((site) => {
    const names = [...site.domains]
    if (site.id === source?.siteId && loggedHost && covers(site, loggedHost) && !names.includes(loggedHost)) names.push(loggedHost)
    if (site.id === initial?.siteId && initial.domain && covers(site, initial.domain) && !names.includes(initial.domain)) names.push(initial.domain)
    return names.filter((name) => !protectedHosts.includes(name)).map((name) => ({
      site, name, value: site.id + '/' + name, label: name + ' · ' + site.name,
    }))
  })
  const selectedDomain = domainRows.find((entry) => entry.site.id === scope.siteId && entry.name === scope.domain)
  return <>
    <Field label="作用范围">
      <select value={kind} onChange={(event) => setKind(event.target.value as typeof kind)}>
        <option value="global">全局（所有机器、所有域名）</option>
        <option value="domain">仅指定域名</option>
        <option value="nodes">指定机器</option>
      </select>
    </Field>
    {kind === 'nodes' && <Field label="作用机器">
      <Select mode="multiple" allowClear placeholder="选择机器" value={scope.nodeIds || []}
        onChange={(nodeIds) => setScope({ nodeIds })} options={nodeOptions(nodes)} />
    </Field>}
    {kind === 'domain' && <Field label="域名" hint="同一服务的其他域名独立生效。">
      <Select showSearch value={selectedDomain?.value} placeholder="选择域名" onChange={(value) => {
        const entry = domainRows.find((candidate) => candidate.value === value)
        if (entry) setScope({ siteId: entry.site.id, domain: entry.name })
      }} options={domainRows.map(({ value, label }) => ({ value, label }))} />
    </Field>}
  </>
}

function scopeIncomplete(scope: BlacklistScope) {
  return scope.siteId != null && (!scope.siteId || !scope.domain) || Array.isArray(scope.nodeIds) && scope.nodeIds.length === 0
}

function RuleEditor({ initial, nodes, sites, protectedHosts, records, defaultHours, source, importing, close, reload, error, loading }: {
  initial: Rule
  nodes: NodeRow[]
  sites: Site[]
  protectedHosts: string[]
  records: Rule[]
  defaultHours: number
  source?: LogSource
  importing?: boolean
  close: () => void
  reload?: () => void
  error?: string
  loading?: boolean
}) {
  const [result, setResult] = useState<Publication>()
  const [rule, setRule] = useState(initial)
  const loggedHost = normalizeHost(source?.host)
  const [scope, setScope] = useState<BlacklistScope>(() => initial.siteId ? { siteId: initial.siteId, domain: initial.domain } :
    initial.nodeIds?.length ? { nodeIds: initial.nodeIds } :
      source?.initialScope === 'domain' ? { siteId: source.siteId || '', domain: protectedHosts.includes(loggedHost) ? '' : loggedHost } : {})
  const [hours, setHours] = useState<number | ''>(initial.id ? '' : defaultHours)
  const [reviewImport, setReviewImport] = useState(false)
  const [fileError, setFileError] = useState('')
  const tokenized = rule.cidr.trim().split(/[\s,，]+/).filter(Boolean)
  const preview = useResource((signal) => reviewImport && !scopeIncomplete(scope)
    ? request<ImportLine[]>('/blacklist/import/preview', 'POST', { ...scope, cidrs: tokenized }, signal)
    : Promise.resolve([]), [reviewImport, scope, rule.cidr])
  const duplicate = !importing && !initial.id && records.find((item) => !item.deleted && !item.expired && addressKey(item.cidr) === addressKey(rule.cidr) &&
    (scope.domain || '') === (item.domain || '') && (scope.siteId || '') === (item.siteId || '') &&
    [...(scope.nodeIds || [])].sort().join() === [...(item.nodeIds || [])].sort().join())
  const invalid = tokenized.length === 0 || tokenized.length > 1024 || scopeIncomplete(scope)
  const forwarded = source && proposedForwardedIP(source)
  const direct = source?.peer || source?.client
  const scopeIDs = scope.siteId ? sites.find((site) => site.id === scope.siteId)?.nodeIds || [] : scope.nodeIds
  const scopeNodes = scopeIDs == null ? nodes : nodes.filter((node) => scopeIDs.includes(node.id))
  const offline = scopeNodes.filter((node) => node.status === 'offline').length
  const save = async (publish: boolean) => {
    const { id, cidr, note } = rule
    if (importing && !reviewImport) {
      setReviewImport(true)
      return
    }
    const payload = await request<Publication>('/blacklist' + (id ? '/' + ident(id) : ''), id ? 'PUT' : 'POST', {
      ...(importing ? { cidrs: tokenized } : { cidr }), note, siteId: scope.siteId,
      domain: scope.domain, lifetimeHours: hours === '' ? undefined : hours, source: importing ? 'import' : source?.client ? 'log' : 'manual',
      ...(publish ? { publish, scopeNodeIds: scope.nodeIds } : { nodeIds: scope.nodeIds }),
    })
    reload?.()
    if (publish) {
      setResult(payload)
    } else {
      Message.success('已保存草稿。可以在 IP 黑名单中下发整份名单。')
      close()
    }
  }
  if (result) return <PublicationReceipts result={result} nodes={nodes} close={close} />
  if (duplicate) return <FormDialog title={'封禁规则已存在 · ' + duplicate.cidr} close={close} ok="改为永久"
    disabled={!duplicate.expiresAt} secondaryOK="延长 24 小时" secondarySubmit={duplicate.expiresAt ? async () => {
      setResult(await request('/blacklist/batch-extend', 'POST', { ids: [duplicate.id], hours: 24, publish: true }))
      reload?.()
    } : undefined} submit={async () => {
      setResult(await request('/blacklist/batch-extend', 'POST', { ids: [duplicate.id], hours: 0, publish: true }))
      reload?.()
    }}>
    <p>已有规则 · {duplicate.domain || (duplicate.nodeIds?.length ? '指定机器' : '全局')} · <Expiry rule={duplicate} />{duplicate.note && ' · ' + duplicate.note}</p>
    <LinkButton onClick={() => setScope({ nodeIds: [] })}>更改作用范围</LinkButton>
  </FormDialog>
  const validRows = preview.data?.filter((row) => row.state === 'valid').length || 0
  return <FormDialog wide={importing} title={importing ? '导入 IP 黑名单' : initial.id ? '编辑黑名单' : '封禁 IP'} close={close}
    disabled={invalid || loading || reviewImport && (preview.loading || validRows === 0)}
    ok={importing ? reviewImport ? `导入 ${validRows} 条并下发` : '预览' : '保存并立即下发'}
    submit={() => save(true)} secondarySubmit={importing ? undefined : () => save(false)}>
    <ErrorBox error={error || fileError} />
    {forwarded && direct && <Field label="从日志选择 IP">
      <Radio.Group value={rule.cidr} onChange={(cidr: string) => setRule({ ...rule, cidr })}>
        <Radio value={forwarded.address}>透传 IP <span className="mono">{forwarded.address}</span> · {forwarded.via}</Radio>
        <Radio value={direct}>直连 IP <span className="mono">{direct}</span></Radio>
      </Radio.Group>
      <p className="hint">前方有 CDN 时请勿封禁回源 IP。{!forwarded.verified && '透传请求头尚未由 Nginx 验证，封禁前请核对代理设置与来源。'}</p>
    </Field>}
    {!reviewImport && (!forwarded || !direct) && <Field label="IP / CIDR" hint={importing ? '可以粘贴或上传文本，每行一条，最多 1,024 条。' : undefined}>
      {importing
        ? <textarea required autoFocus rows={6} placeholder={'192.0.2.15\n2001:db8::/64'} value={rule.cidr} onChange={(event) => setRule({ ...rule, cidr: event.target.value })} />
        : <input required placeholder="192.0.2.15 或 2001:db8::/64" value={rule.cidr} onChange={(event) => setRule({ ...rule, cidr: event.target.value })} />}
    </Field>}
    {importing && !reviewImport && <Field label="上传文本">
      <input type="file" accept=".txt,.csv,text/plain" onChange={async (event) => {
        const file = event.target.files?.[0]
        if (!file) return
        setFileError('')
        if (file.size > 128 * 1024) { setFileError('文件不能超过 128 KiB'); return }
        try { setRule({ ...rule, cidr: await file.text() }) } catch (e) { setFileError(message(e)) }
      }} />
    </Field>}
    {reviewImport && <>
      <LinkButton onClick={() => setReviewImport(false)}>返回修改</LinkButton>
      <ErrorBox error={preview.error} />
      <Grid rows={preview.data} loading={preview.loading} rowKey={(entry) => String(entry.line)} empty={scopeIncomplete(scope) ? '请选择导入范围' : '暂无导入记录'} columns={[
        { title: '行', cell: (entry) => entry.line },
        { title: 'IP / CIDR', cell: (entry) => entry.cidr || entry.address },
        { title: '校验结果', cell: (entry) => entry.state === 'valid' ? '可导入' : entry.state === 'duplicate' ? '重复，跳过' : entry.error || '无效' },
      ]} />
    </>}
    {(!importing || reviewImport) && <ScopeFields nodes={nodes} sites={sites} protectedHosts={protectedHosts} initial={initial} source={source}
      scope={scope} setScope={setScope} setKind={(kind) => setScope(kind === 'nodes' ? { nodeIds: [] } : kind === 'domain' ? {
        siteId: source?.siteId || initial.siteId || '', domain: protectedHosts.includes(loggedHost) ? '' : loggedHost || initial.domain,
      } : {})} />}
    {(!importing || reviewImport) && <Field label="有效期">
      <select value={hours} onChange={(event) => setHours(event.target.value === '' ? '' : Number(event.target.value))}>
        {initial.id && <option value="">保留当前有效期</option>}
        {lifetimes.map(([value, text]) => <option key={value} value={value}>{text}</option>)}
      </select>
    </Field>}
    {(!importing || reviewImport) && <Field label="备注">
      <textarea rows={2} value={rule.note || ''} onChange={(event) => setRule({ ...rule, note: event.target.value })} />
    </Field>}
    {(!importing || reviewImport) && <p className="hint">{!initial.id && `本次编辑 +${importing ? validRows : 1} 新增。`}立即下发时，{scope.siteId ? '该域名的承载机器' : `${scopeNodes.length} 台机器`}将收到整份名单并热重载。{offline > 0 && ` 含离线 ${offline} 台，上线后生效。`}</p>}
    {protectedHosts.length > 0 && <p className="hint">控制台域名 {protectedHosts.join('、')} 保持可访问。</p>}
  </FormDialog>
}

export default function BlockIP({ close, ...source }: LogSource & { close: () => void }) {
  const targets = useTargets()
  const records = useResource((signal) => request<BlacklistData>('/blacklist', 'GET', undefined, signal), [])
  if (targets.loading || !records.data) return <FormDialog title="封禁 IP" close={close} submit={async () => {}} disabled>
    <ErrorBox error={targets.error || records.error} />
    {targets.loading || records.loading ? <p>正在获取作用范围和机器</p> : <Refresh click={() => { records.reload(); targets.refresh() }} />}
  </FormDialog>
  const forwarded = proposedForwardedIP(source)
  const note = source.path ? `日志 · ${source.host || ''} ${source.path.slice(0, 100)} ${source.status || ''}`.trim() : undefined
  return <RuleEditor initial={{ id: '', cidr: forwarded?.address || source.peer || source.client || '', note }}
    nodes={targets.nodes} sites={targets.sites} protectedHosts={records.data.protectedHosts}
    records={records.data.rules} defaultHours={records.data.settings?.defaultHours ?? 24}
    source={source} close={close} error={targets.error} loading={!!targets.error} />
}

function PublishRules({ machines, nodes, close, reload }: {
  machines: Record<string, Machine>; nodes: NodeRow[]; close: () => void; reload: () => void
}) {
  const targets = nodes.filter((node) => supported(node) && needsPublication(machines[node.id]))
  const [selected, setSelected] = useState(() => targets.map((node) => node.id))
  const nodeIds = selected.filter((id) => targets.some((node) => node.id === id))
  const options = nodeOptions(targets).map((option) => ({ ...option, label: `${option.label} · ${machines[option.value].draftCount} 条` }))
  const [result, setResult] = useState<Publication>()
  if (result) return <PublicationReceipts result={result} nodes={nodes} close={close} />
  return <FormDialog title="下发完整黑名单" close={close} ok="确认下发" disabled={!nodeIds.length} submit={async () => {
    setResult(await request<Publication>('/blacklist/publish', 'POST', { nodeIds }))
    reload()
  }}>
    <Field label="下发机器" hint="每台机器收到符合其作用范围的完整名单，也会移除已从草稿删掉的规则。">
      <Select mode="multiple" value={nodeIds} onChange={setSelected} options={options} />
    </Field>
    <Grid rows={targets.filter((node) => nodeIds.includes(node.id))} rowKey={(node) => node.id} columns={[
      { title: '机器', cell: (node) => node.name },
      { title: '变更摘要', cell: (node) => {
        const { added, removed, changed } = machines[node.id]
        return `+${added} 新增 / -${removed} 撤销${changed ? ` / ~${changed} 修改` : ''}`
      } },
    ]} />
    <p className="hint">离线机器连接后接收。每台机器检查配置通过后热重载一次。</p>
  </FormDialog>
}

function MachineStatus({ machine, node }: { machine: Machine; node?: NodeRow }) {
  const state = {
    draft: { tone: 'warn', label: '草稿待下发' },
    queued: { tone: 'warn', label: node?.status === 'offline' ? '离线，上线后生效' : '等待机器回报' },
    failed: { tone: 'bad', label: '下发失败' },
    applied: { tone: 'good', label: '已生效' },
    unchanged: { tone: 'neutral', label: '配置一致' },
    blocked: { tone: 'neutral', label: supported(node) ? '暂不可下发' : '需升级接入程序' },
  } as const
  const { tone, label } = state[machine.state]
  return <>
    <span title={machine.desiredRevision ? `已下发版本 #${machine.desiredRevision} · 已生效版本 #${machine.appliedRevision}` : undefined}>
      <Chip tone={tone}>{label}</Chip>
    </span>
    {machine.error && <small className="subline danger-text">{machine.error}</small>}
    {machine.blockedReason && <small className="subline">{machine.blockedReason}</small>}
    {machine.state === 'blocked' && node && !supported(node) && <a href="#nodes?tab=releases" className="link-button">去升级</a>}
  </>
}

function BatchScope({ rules, nodes, sites, protectedHosts, close, success }: {
  rules: Rule[]
  nodes: NodeRow[]
  sites: Site[]
  protectedHosts: string[]
  close: () => void
  success: (result?: Publication) => void
}) {
  const [scope, setScope] = useState<BlacklistScope>({})
  async function save(publish: boolean) {
    const result = await request<Publication>('/blacklist/batch-scope', 'POST', { ids: rules.map((rule) => rule.id), ...scope, publish })
    success(publish ? result : undefined)
  }
  return <FormDialog title={`更改 ${rules.length} 条规则的作用范围`} disabled={scopeIncomplete(scope)}
    close={close} ok="保存并立即下发" submit={() => save(true)} secondarySubmit={() => save(false)}>
    <ScopeFields nodes={nodes} sites={sites} protectedHosts={protectedHosts} scope={scope} setScope={setScope}
      setKind={(kind) => setScope(kind === 'nodes' ? { nodeIds: [] } : kind === 'domain' ? { siteId: '' } : {})} />
    <p className="hint">立即下发会更新原范围和新范围内的机器。每台机器收到完整名单，离线机器上线后生效。</p>
  </FormDialog>
}

type AuditRow = { id: string; time: string; actor: string; action: string; source: string; beforeNote?: string; rules?: Rule[] }

function AuditList() {
  const [before, setBefore] = useState('')
  const audit = useResource((signal) => request<{ rows: AuditRow[]; next: string }>('/blacklist/audit' + (before ? '?before=' + ident(before) : ''), 'GET', undefined, signal), [before])
  const actions: Record<string, string> = {
    auto: '自动封禁', released: '提前解封',
    created: '添加', updated: '编辑', removed: '移除', restored: '恢复', expired: '到期撤销', published: '下发', imported: '导入', extended: '延长有效期', scope: '更改范围',
  }
  const sources: Record<string, string> = { manual: '手动', log: '日志', import: '导入', system: '系统' }
  return <Panel title="操作记录" flush tools={<>
    <Button disabled={!before || audit.loading} onClick={() => setBefore('')}>回到最新</Button>
    <Button disabled={!audit.data?.next || audit.loading} onClick={() => setBefore(audit.data?.next || '')}>更早记录</Button>
  </>}>
    <ErrorBox error={audit.error} />
    <Grid rows={audit.data?.rows} rowKey={(row) => row.id} loading={audit.loading} empty="暂无操作记录" columns={[
      { title: '时间', cell: (row) => time(row.time) },
      { title: '操作人', cell: (row) => row.actor },
      { title: '动作', cell: (row) => actions[row.action] || row.action },
      { title: '来源', cell: (row) => sources[row.source] || row.source },
      { title: '规则', cell: (row) => row.rules?.length === 1 ? row.rules[0].cidr : row.rules?.length ? `${row.rules.length} 条` : '—' },
      { title: '备注', cell: (row) => row.rules?.[0]?.note || row.beforeNote ? <>{row.beforeNote && <>原备注 {row.beforeNote}<br /></>}新备注 {row.rules?.[0]?.note || '—'}</> : '—' },
    ]} />
  </Panel>
}

export function SecurityActivity({ eventsOnly = false }: { eventsOnly?: boolean }) {
  const targets = useTargets()
  const records = useResource((signal) => eventsOnly ? Promise.resolve(undefined) : request<BlacklistData>('/blacklist', 'GET', undefined, signal), [])
  return <>
    <Heading title={eventsOnly ? '安全事件' : '自动封禁'} description={eventsOnly ? '查看达标 IP 和黑名单操作记录。' : '选择扫描预设或自定义条件。首次设置默认仅观察。'} />
    <ErrorBox error={records.error || targets.error} />
    <AutoBan sites={targets.sites} nodes={targets.nodes} protectedHosts={records.data?.protectedHosts || []} eventsOnly={eventsOnly} />
    {eventsOnly && <AuditList />}
  </>
}

export function Blocklist() {
  const records = useResource((signal) => request<BlacklistData>('/blacklist', 'GET', undefined, signal), [], 5000)
  const targets = useTargets()
  const { params, setParams } = useHashRoute()
  const query = params.get('blacklistQ') || ''
  const state = params.get('blacklistStatus')
  const status = state === 'applied' || state === 'draft' || state === 'removed' || state === 'failed' || state === 'expired' ? state : 'all'
  const scope = params.get('blacklistScope') || 'all'
  const setStatus = (blacklistStatus: string) => setParams({ blacklistStatus })
  const setScope = (blacklistScope: string) => setParams({ blacklistScope })
  const setQuery = (blacklistQ: string) => setParams({ blacklistQ }, { replace: true })
  const [selected, setSelected] = useState<string[]>([])
  const [editing, setEditing] = useState<Rule>()
  const [importing, setImporting] = useState(false)
  const [deleting, setDeleting] = useState<Rule[]>()
  const [restoring, setRestoring] = useState<Rule[]>()
  const [extending, setExtending] = useState<Rule[]>()
  const [changing, setChanging] = useState<Rule[]>()
  const [removalReceipts, setRemovalReceipts] = useState<Publication>()
  const [publishing, setPublishing] = useState(false)
  const [reviewing, setReviewing] = useState<string>()
  const [releasing, setReleasing] = useState<Rule>()
  const nodeName = (id: string) => targets.nodes.find((node) => node.id === id)?.name || id
  const rules = records.data?.rules || []
  const machines = records.data?.machines || {}
  const publishable = targets.nodes.filter((node) => supported(node) && needsPublication(machines[node.id]))
  const summaries = targets.nodes.flatMap((node) => machines[node.id] ? [{ node, machine: machines[node.id] }] : [])
  const draftCount = rules.filter((rule) => !rule.deleted).length
  const needsRemoval = (rule: Rule) => rule.deleted && !rule.expired || Object.values(rule.nodes || {}).some(({ state }) => state === 'revoke' || state === 'removing')
  const hasStatus = (rule: Rule, filter: typeof status) => {
    const receipts = Object.values(rule.nodes || {})
    switch (filter) {
      case 'all': return true
      case 'removed': return needsRemoval(rule)
      case 'expired': return !!rule.expired
      case 'applied': return !rule.deleted && receipts.length > 0 && receipts.every(({ state }) => state === 'applied')
      case 'failed': return receipts.some(({ state }) => state === 'failed')
      case 'draft': return !rule.deleted && (receipts.length === 0 || receipts.some(({ state }) => ['draft', 'outdated', 'queued'].includes(state)))
    }
  }
  const matching = rules.filter((rule) => hasStatus(rule, status) &&
    (scope === 'all' || scope === (rule.domain ? 'domain' : rule.nodeIds?.length ? 'nodes' : 'global')) &&
    [rule.cidr, rule.domain, rule.note].some((value) => value?.toLowerCase().includes(query.trim().toLowerCase())))
  const selection = matching.filter((rule) => selected.includes(rule.id))
  const removedSelection = selection.filter((rule) => rule.deleted && !rule.expired)
  const activeSelection = selection.filter((rule) => !rule.deleted)
  const extendSelection = selection.filter((rule) => !!rule.expiresAt && (!rule.deleted || rule.expired))
  const reviewed = rules.find((rule) => rule.id === reviewing)
  const refresh = () => { records.reload(); targets.refresh() }
  return <>
    <Heading title="IP 黑名单" description="编辑完整名单草稿，按机器一次下发。">
      <Refresh click={refresh} loading={targets.loading || records.loading && !records.data} />
      <Button disabled={!records.data || !!records.error} onClick={() => setImporting(true)}>导入</Button>
      <Button type="primary" disabled={!records.data || !!records.error} onClick={() => setEditing({ id: '', cidr: '' })}>添加规则</Button>
    </Heading>
    <ErrorBox error={records.error || targets.error} />
    {publishable.length > 0 && !records.error && <div className="attention-line">
      <span>{publishable.length} 台机器有未下发或失败的黑名单变更</span>
      <Button onClick={() => setPublishing(true)}>下发完整名单</Button>
    </div>}
    <Panel flush>
      <FilterBar className="panel-toolbar" reset={status !== 'all' || scope !== 'all' || query ? () => {
        setParams({ blacklistStatus: undefined, blacklistScope: undefined, blacklistQ: undefined }); setSelected([])
      } : undefined}>
        <FilterPills label="黑名单规则状态" value={status} onChange={(value) => { setStatus(value); setSelected([]) }} items={[
          ['all', '全部'], ['applied', '已生效'], ['draft', '待下发'], ['removed', '待撤销'], ['failed', '下发失败', { danger: rules.some((rule) => Object.values(rule.nodes || {}).some((receipt) => receipt.state === 'failed')) }], ['expired', '已过期'],
        ]} />
        <Select aria-label="作用范围" value={scope} onChange={(value) => { setScope(value); setSelected([]) }} options={[
          { value: 'all', label: '全部范围' }, { value: 'nodes', label: '指定机器' }, { value: 'domain', label: '按域名' }, { value: 'global', label: '全局' },
        ]} />
        <Input allowClear value={query} onChange={(value) => { setQuery(value); setSelected([]) }} aria-label="搜索黑名单" placeholder="搜索 IP、域名或备注" />
        <small className="hint">{draftCount} 条</small>
      </FilterBar>
      <Grid rows={matching} rowKey={(item) => item.id} empty={rules.length ? '无匹配规则' : '暂无黑名单规则'} loading={records.loading && !records.data}
        rowSelection={{ selectedRowKeys: selection.map((rule) => rule.id), onChange: (keys) => setSelected(keys.map(String)),
          checkboxProps: (rule) => ({ disabled: !!rule.automatic }) }}
        columns={[
          { title: 'IP / CIDR', cell: (item) => <strong className="mono">{item.cidr}</strong> },
          { title: '作用范围', cell: (item) => item.domain ? <><Chip tone="blue">域名</Chip> {item.domain}</> : <>
            <Chip>{item.nodeIds?.length ? '指定机器' : '全局'}</Chip> {item.nodeIds?.length ? item.nodeIds.map(nodeName).join('、') : '所有机器'}
          </> },
          { title: '到期', cell: (item) => <Expiry rule={item} /> },
          { title: '命中(24h)', cell: (item) => item.hits24h?.toLocaleString() ?? '—' },
          { title: '备注', cell: (item) => item.note || '—' },
          { title: '生效机器', cell: (item) => {
            const receipts = Object.values(item.nodes || {})
            const summary = Object.entries(statusLabels).flatMap(([state, label]) => {
              const count = receipts.filter((receipt) => receipt.state === state).length
              return count ? [label + ' ' + count] : []
            }).join(' · ')
            if (!summary) return <Chip>{item.expired ? '已撤销' : item.deleted ? '待撤销' : '暂无可下发目标'}</Chip>
            const applied = receipts.filter(({ state }) => state === 'applied').length
            return <span title={Object.entries(item.nodes || {}).map(([id, receipt]) => `${nodeName(id)} · ${statusLabels[receipt.state]}`).join('、')}>
              <LinkButton onClick={() => setReviewing(item.id)}>{applied}/{receipts.length} 台 · {summary}</LinkButton>
            </span>
          } },
          { title: '操作', cell: (item) => <div className="actions">
            {item.expired && item.automatic ? '—' : item.expired ? <LinkButton onClick={() => setExtending([item])}>延长有效期</LinkButton> : item.deleted ? <LinkButton onClick={() => setRestoring([item])}>恢复</LinkButton> : <>
              {item.automatic ? <LinkButton danger onClick={() => setReleasing(item)}>提前解封</LinkButton> : <>
                <LinkButton onClick={() => setEditing(item)}>编辑</LinkButton>
                <LinkButton danger onClick={() => setDeleting([item])}>移除</LinkButton>
              </>}
            </>}
          </div> },
        ]} />
      <FloatingBulkBar count={selection.length} clear={() => setSelected([])}>
        {!!publishable.length && <Button type="primary" onClick={() => setPublishing(true)}>批量下发</Button>}
        {!!activeSelection.length && <Button status="danger" onClick={() => setDeleting(activeSelection)}>批量移除</Button>}
        {!!removedSelection.length && <Button onClick={() => setRestoring(removedSelection)}>恢复</Button>}
        {!!extendSelection.length && <Button onClick={() => setExtending(extendSelection)}>延长 24 小时</Button>}
        {!!activeSelection.length && <Button onClick={() => setChanging(activeSelection)}>改范围</Button>}
      </FloatingBulkBar>
    </Panel>
    <Collapsible className="panel" title="按机器查看">
      <Grid rows={summaries} paginate={false} rowKey={(item) => item.node.id} empty="暂无机器"
        loading={records.loading && !records.data || targets.loading} columns={[
        { title: '机器', cell: ({ node }) => node.name },
        { title: '草稿规则', cell: ({ machine }) => machine.draftCount },
        { title: '生效规则', cell: ({ machine }) => machine.appliedCount },
        { title: '下发状态', cell: ({ machine, node }) => <MachineStatus machine={machine} node={node} /> },
      ]} />
    </Collapsible>
    {editing && <RuleEditor initial={editing} nodes={targets.nodes} sites={targets.sites}
      records={rules} defaultHours={records.data?.settings?.defaultHours ?? 24}
      protectedHosts={records.data?.protectedHosts || []} close={() => setEditing(undefined)} reload={records.reload} loading={targets.loading} />}
    {importing && <RuleEditor initial={{ id: '', cidr: '' }} nodes={targets.nodes} sites={targets.sites} importing
      records={rules} defaultHours={records.data?.settings?.defaultHours ?? 24}
      protectedHosts={records.data?.protectedHosts || []} close={() => setImporting(false)} reload={records.reload} loading={targets.loading} />}
    {publishing && <PublishRules machines={machines} nodes={targets.nodes}
      close={() => setPublishing(false)} reload={records.reload} />}
    {reviewing && <FormDialog title={reviewed?.cidr || '下发状态'} close={() => setReviewing(undefined)} ok="关闭" submit={async () => setReviewing(undefined)}>
      <Grid rows={Object.entries(reviewed?.nodes || {}).map(([id, receipt]) => ({ id, ...receipt }))} rowKey={(item) => item.id}
        loading={records.loading && !records.data} columns={[
        { title: '机器', cell: (item) => <a href={'#nodes/detail?id=' + ident(item.id)} className="link-button">{nodeName(item.id)}</a> },
        { title: '状态', cell: (item) => machines[item.id]?.state === 'blocked'
          ? <Chip>{supported(targets.nodes.find((node) => node.id === item.id)) ? '暂不可下发' : '需升级接入程序'}</Chip>
          : <Chip tone={item.state === 'applied' ? 'good' : item.state === 'failed' ? 'bad' : 'neutral'}>{statusLabels[item.state]}</Chip> },
        { title: '失败原因', cell: (item) => item.error || '—' },
      ]} />
    </FormDialog>}
    {releasing && <FormDialog title="提前解除自动封禁" close={() => setReleasing(undefined)} ok="确认解封" submit={async () => {
      await request('/blacklist/auto/' + ident(releasing.id) + '/release', 'POST')
      Message.success('已提交解封，请查看机器撤销回执。')
      setReleasing(undefined)
      records.reload()
    }}>
      <p>解除 {releasing.domain} 对 {releasing.cidr} 的封禁。其他草稿保持不变，离线机器将在上线后撤销。</p>
    </FormDialog>}
    {deleting && <FormDialog title={`移除 ${deleting.length} 条黑名单规则`} close={() => setDeleting(undefined)} ok="移除并下发" danger
      secondaryOK="仅从草稿移除" secondarySubmit={async () => {
        await request('/blacklist/batch-delete', 'POST', { ids: deleting.map((rule) => rule.id) })
        Message.success('规则已从草稿移除，下发整份名单后撤销。')
        records.reload()
        setSelected([])
        setDeleting(undefined)
      }}
      submit={async () => {
        setRemovalReceipts(await request<Publication>('/blacklist/batch-delete', 'POST', { ids: deleting.map((rule) => rule.id), publish: true }))
        records.reload()
        setSelected([])
        setDeleting(undefined)
      }}>
      <p>{deleting.map((rule) => rule.cidr).join('、')}</p>
      <p>立即下发会更新相关机器的完整名单，撤销这些规则。离线机器上线后生效。</p>
    </FormDialog>}
    {restoring && <FormDialog title={`恢复 ${restoring.length} 条待撤销规则`} close={() => setRestoring(undefined)} ok="恢复到草稿" submit={async () => {
      await request('/blacklist/batch-restore', 'POST', { ids: restoring.map((rule) => rule.id) })
      Message.success('规则已恢复到草稿。')
      records.reload()
      setSelected([])
      setRestoring(undefined)
    }}>
      <p>{restoring.map((rule) => rule.cidr).join('、')}</p>
    </FormDialog>}
    {extending && <FormDialog title={`延长 ${extending.length} 条规则的有效期`} close={() => setExtending(undefined)} ok="延长 24 小时并下发" submit={async () => {
      setRemovalReceipts(await request<Publication>('/blacklist/batch-extend', 'POST', { ids: extending.map((rule) => rule.id), hours: 24, publish: true }))
      records.reload()
      setSelected([])
      setExtending(undefined)
    }}>
      <p>正在生效的规则自原到期时间顺延。已过期的规则从现在起再封禁 24 小时。</p>
      <p>{extending.map((rule) => rule.cidr).join('、')}</p>
    </FormDialog>}
    {changing && <BatchScope rules={changing} nodes={targets.nodes} sites={targets.sites}
      protectedHosts={records.data?.protectedHosts || []} close={() => setChanging(undefined)} success={(result) => {
        if (result) setRemovalReceipts(result)
        else Message.success('作用范围已保存到草稿。')
        records.reload()
        setSelected([])
        setChanging(undefined)
      }} />}
    {removalReceipts && <PublicationReceipts result={removalReceipts} nodes={targets.nodes} close={() => setRemovalReceipts(undefined)} />}
  </>
}
