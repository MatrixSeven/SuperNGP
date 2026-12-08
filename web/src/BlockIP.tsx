import { useState } from 'react'
import { Button, Checkbox, Input, Message, Select } from '@arco-design/web-react'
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
type BlacklistData = { rules: Rule[]; protectedHosts: string[] }
type Publication = { revisions: Record<string, number> }
type LogSource = { client?: string; host?: string; siteId?: string; nodeId?: string }

const statusLabels: Record<Receipt['state'], string> = {
  draft: '待下发', queued: '等待回执', applied: '已生效', failed: '下发失败', outdated: '待更新', revoke: '待撤销', removing: '等待撤销回执',
}

const blacklistCapability = 'ip-blacklist'
const supported = (node: NodeRow) => node.capabilities?.includes(blacklistCapability) === true
const active = (node: NodeRow) => !node.retiredAt && !node.detachPending && node.status !== 'pending'
const normalizeHost = (host?: string) => (host || '').trim().toLowerCase().replace(/\.$/, '')
const covers = (site: Site, host: string) => site.domains.some((name) =>
  name === host || !host.startsWith('*.') && name.startsWith('*.') && host.endsWith(name.slice(1)))

function nodeOptions(nodes: NodeRow[], publication: boolean) {
  return nodes.map((node) => ({
    value: node.id,
    label: node.name + (publication && !supported(node) ? '（需升级 Worker）' : node.status === 'offline' ? '（离线）' : ''),
    disabled: publication && !supported(node),
  }))
}

function requestMessage(result: Publication, fallback: string) {
  const count = Object.keys(result.revisions).length
  Message.success(count ? `已提交 ${count} 台机器，生效状态以 Worker 回执为准` : fallback)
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
  const [publish, setPublish] = useState(!!source?.nodeId && nodes.some((node) => node.id === source.nodeId && supported(node)))
  const [publishNodeIds, setPublishNodeIds] = useState(source?.nodeId ? [source.nodeId] : [])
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
  const publishTargets = nodes.filter((node) => scope === 'domain' ? selectedDomain?.site.nodeIds?.includes(node.id) :
    !rule.nodeIds?.length || rule.nodeIds.includes(node.id))
  const selectedNodes = publishNodeIds.filter((id) => publishTargets.some((node) => node.id === id && supported(node)))
  const incomplete = !rule.cidr.trim() || scope === 'domain' && !selectedDomain || publish && selectedNodes.length === 0

  return <FormDialog drawer={!source} title={initial.id ? '编辑黑名单' : '加入黑名单'} close={close}
    disabled={incomplete || loading} ok={publish ? '保存并下发' : '保存草稿'} submit={async () => {
      const { id, cidr, note } = rule
      const result = await request<Publication>('/blacklist' + (id ? '/' + ident(id) : ''), id ? 'PUT' : 'POST', {
        cidr, note, siteId: scope === 'domain' ? selectedDomain?.site.id : undefined,
        domain: scope === 'domain' ? selectedDomain?.name : undefined,
        nodeIds: scope === 'global' ? rule.nodeIds : undefined,
        publishNodeIds: publish ? selectedNodes : undefined,
      })
      requestMessage(result, '黑名单草稿已保存')
      reload?.()
      close()
    }}>
    <ErrorBox error={error} />
    <div className="form-grid">
      <Field label="IP / CIDR">
        <input required autoFocus={!source} placeholder="192.0.2.15 或 2001:db8::/64" value={rule.cidr} onChange={(event) => setRule({ ...rule, cidr: event.target.value })} />
      </Field>
      <Field label="作用范围">
        <select value={scope} onChange={(event) => setScope(event.target.value as typeof scope)}>
          <option value="global">全局</option><option value="domain">域名级别</option>
        </select>
      </Field>
    </div>
    {scope === 'global' ? <Field label="作用机器" hint="留空表示规则可下发至所有机器。">
      <Select mode="multiple" allowClear placeholder="全部机器" value={rule.nodeIds || []}
        onChange={(nodeIds) => setRule({ ...rule, nodeIds })} options={nodeOptions(nodes, false)} />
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
      <Checkbox checked={publish} onChange={setPublish}>同时下发</Checkbox>
      {publish && <Field label="下发机器">
        <Select mode="multiple" value={selectedNodes} placeholder="选择机器" onChange={setPublishNodeIds}
          options={nodeOptions(publishTargets, true)} />
      </Field>}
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

function PublishRules({ rules, nodes, close, reload }: {
  rules: Rule[]; nodes: NodeRow[]; close: () => void; reload: () => void
}) {
  const targets = nodes.filter((node) => rules.some((rule) => rule.nodes?.[node.id]))
  const [selected, setSelected] = useState(() => targets.filter((node) => supported(node) &&
    rules.some((rule) => rule.nodes?.[node.id] && rule.nodes[node.id].state !== 'applied')).map((node) => node.id))
  const nodeIds = selected.filter((id) => targets.some((node) => node.id === id && supported(node)))
  const options = nodeOptions(targets, true).map((option) => rules.some((rule) => rule.nodes?.[option.value]?.state === 'revoke')
    ? { ...option, label: option.label + ' · 有待撤销规则' } : option)
  return <FormDialog title="下发黑名单" close={close} ok="下发生效" disabled={!nodeIds.length} submit={async () => {
    const result = await request<Publication>('/blacklist/publish', 'POST', { ruleIds: rules.map((rule) => rule.id), nodeIds })
    requestMessage(result, '黑名单状态已更新')
    reload()
    close()
  }}>
    <Field label="下发机器" hint="每条规则按其作用范围下发。离线机器会在重新连接后接收。">
      <Select mode="multiple" value={nodeIds} onChange={setSelected} options={options} />
    </Field>
    <p className="hint">已选 {rules.length} 条规则。下发会更新这些规则对应的机器配置。</p>
  </FormDialog>
}

export function Blocklist() {
  const records = useResource((signal) => request<BlacklistData>('/blacklist', 'GET', undefined, signal), [], 5000)
  const targets = useTargets()
  const [query, setQuery] = useState('')
  const [selected, setSelected] = useState<string[]>([])
  const [editing, setEditing] = useState<Rule>()
  const [deleting, setDeleting] = useState<Rule>()
  const [publishing, setPublishing] = useState<string[]>()
  const [reviewing, setReviewing] = useState<string>()
  const nodeName = (id: string) => targets.nodes.find((node) => node.id === id)?.name || id
  const rules = records.data?.rules || []
  const matching = rules.filter((rule) => [rule.cidr, rule.domain, rule.note].some((value) =>
    value?.toLowerCase().includes(query.trim().toLowerCase())))
  const reviewed = rules.find((rule) => rule.id === reviewing)
  const refresh = () => { records.reload(); targets.refresh() }
  return <>
    <Heading title="黑名单管理">
      <Refresh click={refresh} loading={targets.loading || records.loading && !records.data} />
      <Button type="primary" onClick={() => setEditing({ id: '', cidr: '' })}>添加规则</Button>
    </Heading>
    <ErrorBox error={records.error || targets.error} />
    <Panel title="拦截规则" flush tools={<>
      <Input allowClear value={query} onChange={setQuery} aria-label="搜索黑名单" placeholder="搜索 IP、域名或备注" />
      <Button disabled={!matching.some((item) => selected.includes(item.id))}
        onClick={() => setPublishing(matching.filter((item) => selected.includes(item.id)).map((item) => item.id))}>一键下发</Button>
    </>}>
      <Grid rows={matching} rowKey={(item) => item.id} empty="暂无黑名单规则" loading={records.loading && !records.data}
        rowSelection={{ selectedRowKeys: selected, onChange: (keys) => setSelected(keys.map(String)) }} columns={[
          { title: 'IP / CIDR', cell: (item) => <strong className="mono">{item.cidr}</strong> },
          { title: '作用范围', cell: (item) => item.domain ? <><Chip tone="blue">域名</Chip> {item.domain}</> : <>
            <Chip>全局</Chip> {item.nodeIds?.length ? item.nodeIds.map(nodeName).join('、') : '所有机器'}
          </> },
          { title: '备注', cell: (item) => item.note || '—' },
          { title: '下发状态', cell: (item) => {
            const receipts = Object.values(item.nodes || {})
            if (!receipts.length) return <Chip>暂无下发目标</Chip>
            return <LinkButton onClick={() => setReviewing(item.id)}>{Object.entries(statusLabels).flatMap(([state, label]) => {
              const count = receipts.filter((receipt) => receipt.state === state).length
              return count ? [label + ' ' + count] : []
            }).join(' · ')}</LinkButton>
          } },
          { title: '操作', cell: (item) => <div className="actions">
            {!!Object.keys(item.nodes || {}).length && <LinkButton onClick={() => setPublishing([item.id])}>{item.deleted ? '重试撤销' : '下发'}</LinkButton>}
            {!item.deleted && <>
              <LinkButton onClick={() => setEditing(item)}>编辑</LinkButton>
              <LinkButton onClick={() => setDeleting(item)}>删除</LinkButton>
            </>}
          </div> },
        ]} />
    </Panel>
    {editing && <RuleEditor initial={editing} nodes={targets.nodes} sites={targets.sites}
      protectedHosts={records.data?.protectedHosts || []} close={() => setEditing(undefined)} reload={records.reload} loading={targets.loading} />}
    {publishing && <PublishRules rules={rules.filter((item) => publishing.includes(item.id))} nodes={targets.nodes}
      close={() => setPublishing(undefined)} reload={records.reload} />}
    {reviewing && <FormDialog title={reviewed?.cidr || '下发状态'} close={() => setReviewing(undefined)} ok="关闭" submit={async () => setReviewing(undefined)}>
      <Grid rows={Object.entries(reviewed?.nodes || {}).map(([id, receipt]) => ({ id, ...receipt }))} rowKey={(item) => item.id} columns={[
        { title: '机器', cell: (item) => nodeName(item.id) },
        { title: '状态', cell: (item) => <Chip tone={item.state === 'applied' ? 'good' : item.state === 'failed' ? 'bad' : 'neutral'}>{statusLabels[item.state]}</Chip> },
        { title: '失败原因', cell: (item) => item.error || '—' },
      ]} />
    </FormDialog>}
    {deleting && <FormDialog title={'删除黑名单 ' + deleting.cidr} close={() => setDeleting(undefined)} ok="删除并撤销" danger
      submit={async () => {
        const result = await request<Publication>('/blacklist/' + ident(deleting.id), 'DELETE')
        requestMessage(result, '黑名单规则已删除')
        records.reload()
        setDeleting(undefined)
      }}>
      <p>删除后，曾下发此规则的机器将收到撤销配置。</p>
    </FormDialog>}
  </>
}
