import { useState } from 'react'
import { Button, Input, Message, Select } from '@arco-design/web-react'
import { ident, request, useResource } from './api'
import type { NodeRow, Site } from './models'
import { Chip, ErrorBox, Field, FormDialog, Grid, Heading, LinkButton, Panel, Refresh } from './ui'

type Receipt = { state: 'draft' | 'queued' | 'applied' | 'failed' | 'outdated' | 'revoke' | 'removing'; error?: string }
type Rule = {
  id: string
  cidr: string
  note?: string
  siteId?: string
  domain?: string
  nodeIds?: string[]
  nodes?: Record<string, Receipt>
  deleted?: boolean
}
type Machine = {
  state: 'draft' | 'queued' | 'applied' | 'failed' | 'unchanged' | 'blocked'
  desiredRevision: number
  appliedRevision: number
  draftCount: number
  appliedCount: number
  error?: string
  blockedReason?: string
}
type BlacklistData = { rules: Rule[]; protectedHosts: string[]; machines: Record<string, Machine> }
type Publication = { revisions: Record<string, number>; machines: Record<string, Machine> }
type LogSource = { client?: string; host?: string; siteId?: string }

const statusLabels: Record<Receipt['state'], string> = {
  draft: '待下发', queued: '等待回执', applied: '已生效', failed: '下发失败', outdated: '待更新', revoke: '待撤销', removing: '等待撤销回执',
}

const blacklistCapability = 'ip-blacklist'
const supported = (node?: NodeRow) => node?.capabilities?.includes(blacklistCapability) === true
const active = (node: NodeRow) => !node.retiredAt && !node.detachPending && node.status !== 'pending'
const needsPublication = (machine?: Machine) => machine?.state === 'draft' || machine?.state === 'failed'
const revisionLabel = (revision: number) => revision ? `#${revision}` : '—'
const normalizeHost = (host?: string) => (host || '').trim().toLowerCase().replace(/\.$/, '')
const covers = (site: Site, host: string) => site.domains.some((name) =>
  name === host || !host.startsWith('*.') && name.startsWith('*.') && host.endsWith(name.slice(1)))

function nodeOptions(nodes: NodeRow[]) {
  return nodes.map((node) => ({ value: node.id, label: node.name + (node.status === 'offline' ? '（离线）' : '') }))
}

function useTargets() {
  const nodes = useResource((signal) => request<NodeRow[]>('/nodes?view=summary', 'GET', undefined, signal), [], 15000)
  const sites = useResource((signal) => request<Site[]>('/services?view=summary', 'GET', undefined, signal), [])
  return { nodes: nodes.data?.filter(active) || [], sites: sites.data || [], error: nodes.error || sites.error,
    loading: (nodes.loading || sites.loading) && (!nodes.data || !sites.data), refresh: () => { nodes.reload(); sites.reload() } }
}

function RuleEditor({ initial, nodes, sites, protectedHosts, source, close, reload, error, loading }: {
  initial: Rule
  nodes: NodeRow[]
  sites: Site[]
  protectedHosts: string[]
  source?: LogSource
  close: () => void
  reload?: () => void
  error?: string
  loading?: boolean
}) {
  const [rule, setRule] = useState(initial)
  const [scope, setScope] = useState<'global' | 'domain'>(initial.domain ? 'domain' : 'global')
  const loggedHost = normalizeHost(source?.host)
  const domainRows = sites.flatMap((site) => {
    const names = [...site.domains]
    if (site.id === source?.siteId && loggedHost && covers(site, loggedHost) && !names.includes(loggedHost)) names.push(loggedHost)
    if (site.id === initial.siteId && initial.domain && covers(site, initial.domain) && !names.includes(initial.domain)) names.push(initial.domain)
    return names.filter((name) => !protectedHosts.includes(name)).map((name) => ({
      site, name, value: site.id + '/' + name, label: name + ' · ' + site.name,
    }))
  })
  const selectedDomain = domainRows.find((entry) => entry.site.id === rule.siteId && entry.name === rule.domain)
  const cidrs = [...new Set(rule.cidr.trim().split(/[\s,，]+/).filter(Boolean))]
  const multiple = !initial.id && !source
  const incomplete = cidrs.length === 0 || scope === 'domain' && !selectedDomain

  return <FormDialog wide={multiple} title={initial.id ? '编辑黑名单' : '加入黑名单'} close={close}
    disabled={incomplete || loading} ok="保存草稿" submit={async () => {
      const { id, cidr, note } = rule
      await request('/blacklist' + (id ? '/' + ident(id) : ''), id ? 'PUT' : 'POST', {
        ...(multiple ? { cidrs } : { cidr }), note, siteId: scope === 'domain' ? selectedDomain?.site.id : undefined,
        domain: scope === 'domain' ? selectedDomain?.name : undefined,
        nodeIds: scope === 'global' ? rule.nodeIds : undefined,
      })
      Message.success(`已保存 ${cidrs.length} 条草稿。可以在黑名单管理中下发整份名单。`)
      reload?.()
      close()
    }}>
    <ErrorBox error={error} />
    <Field label="IP / CIDR" hint={multiple ? '可以粘贴多条地址，每行一条。' : undefined}>
      {multiple
        ? <textarea required autoFocus rows={6} placeholder={'192.0.2.15\n2001:db8::/64'} value={rule.cidr} onChange={(event) => setRule({ ...rule, cidr: event.target.value })} />
        : <input required placeholder="192.0.2.15 或 2001:db8::/64" value={rule.cidr} onChange={(event) => setRule({ ...rule, cidr: event.target.value })} />}
    </Field>
    <div className="form-grid">
      <Field label="作用范围">
        <select value={scope} onChange={(event) => setScope(event.target.value as typeof scope)}>
          <option value="global">全局</option><option value="domain">域名级别</option>
        </select>
      </Field>
    </div>
    {scope === 'global' ? <Field label="作用机器" hint="留空表示规则可下发至所有机器。">
      <Select mode="multiple" allowClear placeholder="全部机器" value={rule.nodeIds || []}
        onChange={(nodeIds) => setRule({ ...rule, nodeIds })} options={nodeOptions(nodes)} />
    </Field> : <Field label="域名" hint="同一服务的其他域名独立生效。">
      <Select showSearch value={selectedDomain?.value} placeholder="选择域名" onChange={(value) => {
        const entry = domainRows.find((candidate) => candidate.value === value)
        if (entry) setRule({ ...rule, siteId: entry.site.id, domain: entry.name })
      }} options={domainRows.map(({ value, label }) => ({ value, label }))} />
    </Field>}
    <Field label="备注">
      <textarea rows={2} value={rule.note || ''} onChange={(event) => setRule({ ...rule, note: event.target.value })} />
    </Field>
    {source && <>
      <p className="hint">来源地址取自访问日志的客户端 IP。经过代理时，请核对它是不是要拦截的地址。</p>
      <a href="#blocklist" className="link-button">打开黑名单管理</a>
    </>}
    {protectedHosts.length > 0 && <p className="hint">控制台域名 {protectedHosts.join('、')} 保持可访问。</p>}
  </FormDialog>
}

export default function BlockIP({ close, ...source }: LogSource & { close: () => void }) {
  const targets = useTargets()
  const host = normalizeHost(source.host)
  const protectedHosts = [normalizeHost(window.location.hostname)]
  if (targets.loading) return <FormDialog title="加入黑名单" close={close} submit={async () => {}} disabled>
    <p>正在获取作用范围和机器</p>
  </FormDialog>
  const domain = !protectedHosts.includes(host) && targets.sites.find((site) => site.id === source.siteId && covers(site, host))
  return <RuleEditor initial={{ id: '', cidr: source.client || '', ...(domain ? { domain: host, siteId: domain.id } : {}) }}
    nodes={targets.nodes} sites={targets.sites} protectedHosts={protectedHosts} source={source} close={close} error={targets.error} />
}

function PublishRules({ machines, nodes, close, reload }: {
  machines: Record<string, Machine>; nodes: NodeRow[]; close: () => void; reload: () => void
}) {
  const targets = nodes.filter((node) => supported(node) && needsPublication(machines[node.id]))
  const [selected, setSelected] = useState(() => targets.filter((node) => node.status === 'online').map((node) => node.id))
  const nodeIds = selected.filter((id) => targets.some((node) => node.id === id))
  const options = nodeOptions(targets).map((option) => ({ ...option, label: `${option.label} · ${machines[option.value].draftCount} 条` }))
  return <FormDialog title="下发完整黑名单" close={close} ok="确认下发" disabled={!nodeIds.length} submit={async () => {
    const result = await request<Publication>('/blacklist/publish', 'POST', { nodeIds })
    const count = Object.keys(result.revisions).length
    const pending = nodeIds.filter((id) => result.machines[id]?.state === 'queued').length
    Message.success(count ? `已给 ${count} 台机器各生成一个配置版本，等待生效回报。`
      : pending ? `${pending} 台机器已有待生效版本。` : '选中的机器配置已一致。')
    reload()
    close()
  }}>
    <Field label="下发机器" hint="每台机器收到符合其作用范围的完整名单，也会移除已从草稿删掉的规则。">
      <Select mode="multiple" value={nodeIds} onChange={setSelected} options={options} />
    </Field>
    <p className="hint">离线机器连接后接收。每台机器检查配置通过后热重载一次。</p>
  </FormDialog>
}

function MachineStatus({ machine, node }: { machine: Machine; node: NodeRow }) {
  const state = {
    draft: { tone: 'warn', label: '草稿待下发' },
    queued: { tone: 'warn', label: node.status === 'online' ? '等待机器回报' : '等待机器上线' },
    failed: { tone: 'bad', label: '下发失败' },
    applied: { tone: 'good', label: '已生效' },
    unchanged: { tone: 'neutral', label: '配置一致' },
    blocked: { tone: 'neutral', label: supported(node) ? '暂不可下发' : '需升级接入程序' },
  } as const
  const { tone, label } = state[machine.state]
  return <>
    <Chip tone={tone}>{label}</Chip>
    {machine.error && <small className="subline danger-text">{machine.error}</small>}
    {machine.blockedReason && <small className="subline">{machine.blockedReason}</small>}
  </>
}

export function Blocklist() {
  const records = useResource((signal) => request<BlacklistData>('/blacklist', 'GET', undefined, signal), [], 5000)
  const targets = useTargets()
  const [query, setQuery] = useState('')
  const [editing, setEditing] = useState<Rule>()
  const [deleting, setDeleting] = useState<Rule>()
  const [publishing, setPublishing] = useState(false)
  const [reviewing, setReviewing] = useState<string>()
  const nodeName = (id: string) => targets.nodes.find((node) => node.id === id)?.name || id
  const rules = records.data?.rules || []
  const machines = records.data?.machines || {}
  const publishable = targets.nodes.filter((node) => supported(node) && needsPublication(machines[node.id]))
  const summaries = targets.nodes.flatMap((node) => machines[node.id] ? [{ node, machine: machines[node.id] }] : [])
  const draftCount = rules.filter((rule) => !rule.deleted).length
  const matching = rules.filter((rule) => [rule.cidr, rule.domain, rule.note].some((value) =>
    value?.toLowerCase().includes(query.trim().toLowerCase())))
  const reviewed = rules.find((rule) => rule.id === reviewing)
  const refresh = () => { records.reload(); targets.refresh() }
  return <>
    <Heading title="黑名单管理" description="编辑完整名单草稿，按机器一次下发。">
      <Refresh click={refresh} loading={targets.loading || records.loading && !records.data} />
      <Button onClick={() => setEditing({ id: '', cidr: '' })}>添加规则</Button>
      {publishable.length > 0 && !records.error &&
        <Button type="primary" onClick={() => setPublishing(true)}>下发完整名单</Button>}
    </Heading>
    <ErrorBox error={records.error || targets.error} />
    <Panel title="黑名单草稿" flush tools={<>
      <span className="hint">{draftCount} 条</span>
      <Input allowClear value={query} onChange={setQuery} aria-label="搜索黑名单" placeholder="搜索 IP、域名或备注" />
    </>}>
      <Grid rows={matching} rowKey={(item) => item.id} empty="暂无黑名单规则" loading={records.loading && !records.data}
        columns={[
          { title: 'IP / CIDR', cell: (item) => <strong className="mono">{item.cidr}</strong> },
          { title: '作用范围', cell: (item) => item.domain ? <><Chip tone="blue">域名</Chip> {item.domain}</> : <>
            <Chip>全局</Chip> {item.nodeIds?.length ? item.nodeIds.map(nodeName).join('、') : '所有机器'}
          </> },
          { title: '备注', cell: (item) => item.note || '—' },
          { title: '下发状态', cell: (item) => {
            const receipts = Object.entries(item.nodes || {}).filter(([id]) => machines[id]?.state !== 'blocked').map(([, receipt]) => receipt)
            const summary = Object.entries(statusLabels).flatMap(([state, label]) => {
              const count = receipts.filter((receipt) => receipt.state === state).length
              return count ? [label + ' ' + count] : []
            }).join(' · ')
            if (!summary) return <Chip>{item.deleted ? '待撤销' : '暂无可下发目标'}</Chip>
            return <LinkButton onClick={() => setReviewing(item.id)}>{summary}</LinkButton>
          } },
          { title: '操作', cell: (item) => <div className="actions">
            {!item.deleted && <>
              <LinkButton onClick={() => setEditing(item)}>编辑</LinkButton>
              <LinkButton onClick={() => setDeleting(item)}>从草稿移除</LinkButton>
            </>}
          </div> },
        ]} />
    </Panel>
    <Panel title="机器生效状态" flush tools={summaries.some((row) => row.machine.state === 'blocked' && !supported(row.node))
      ? <a href="#nodes?tab=releases" className="link-button">版本与升级</a> : undefined}>
      <Grid rows={summaries} paginate={false} rowKey={(item) => item.node.id} empty="暂无机器" columns={[
        { title: '机器', cell: ({ node }) => node.name },
        { title: '草稿规则', cell: ({ machine }) => machine.draftCount },
        { title: '生效规则', cell: ({ machine }) => machine.appliedCount },
        { title: '目标 / 生效版本', cell: ({ machine }) => <span className="mono">{revisionLabel(machine.desiredRevision)} / {revisionLabel(machine.appliedRevision)}</span> },
        { title: '下发状态', cell: ({ machine, node }) => <MachineStatus machine={machine} node={node} /> },
      ]} />
    </Panel>
    {editing && <RuleEditor initial={editing} nodes={targets.nodes} sites={targets.sites}
      protectedHosts={records.data?.protectedHosts || []} close={() => setEditing(undefined)} reload={records.reload} loading={targets.loading} />}
    {publishing && <PublishRules machines={machines} nodes={targets.nodes}
      close={() => setPublishing(false)} reload={records.reload} />}
    {reviewing && <FormDialog title={reviewed?.cidr || '下发状态'} close={() => setReviewing(undefined)} ok="关闭" submit={async () => setReviewing(undefined)}>
      <Grid rows={Object.entries(reviewed?.nodes || {}).map(([id, receipt]) => ({ id, ...receipt }))} rowKey={(item) => item.id} columns={[
        { title: '机器', cell: (item) => nodeName(item.id) },
        { title: '状态', cell: (item) => machines[item.id]?.state === 'blocked'
          ? <Chip>{supported(targets.nodes.find((node) => node.id === item.id)) ? '暂不可下发' : '需升级接入程序'}</Chip>
          : <Chip tone={item.state === 'applied' ? 'good' : item.state === 'failed' ? 'bad' : 'neutral'}>{statusLabels[item.state]}</Chip> },
        { title: '失败原因', cell: (item) => item.error || '—' },
      ]} />
    </FormDialog>}
    {deleting && <FormDialog title={'从草稿移除 ' + deleting.cidr} close={() => setDeleting(undefined)} ok="移除草稿规则" danger
      submit={async () => {
        await request('/blacklist/' + ident(deleting.id), 'DELETE')
        Message.success('规则已从草稿移除，下发整份名单后撤销。')
        records.reload()
        setDeleting(undefined)
      }}>
      <p>下发完整名单后，选中机器会撤销这条拦截规则。</p>
    </FormDialog>}
  </>
}
