import { useState } from 'react'
import { Button, Message, Select } from '@arco-design/web-react'
import { request, time, useResource } from './api'
import type { NodeRow, Site } from './models'
import { Chip, ErrorBox, Field, FormDialog, Grid, LinkButton, Panel, Refresh } from './ui'

type Scope = 'nodes' | 'domain' | 'global'
type Rule = {
  id: string
  scope?: Scope
  nodeIds?: string[]
  siteId: string
  domain: string
  source: string
  path: string
  codes: number[]
  window: number
  threshold: number
  minutes: number
}
type Policy = { mode: 'off' | 'observe' | 'block'; exempt: string[]; rules: Rule[] }
type Hit = { at: number; client: string; ruleId: string; nodeId: string; state: string }
const modes = { off: '已关闭', observe: '仅观察', block: '自动封禁' }
const states: Record<string, string> = { observed: '仅观察', pending: '等待合批', created: '已生成规则', skipped: '已跳过', limited: '已达封禁上限' }
const endpoint = '/blacklist/auto'

function Settings({ policy, sites, nodes, protectedHosts, close, reload }: {
  policy: Policy; sites: Site[]; nodes: NodeRow[]; protectedHosts: string[]; close: () => void; reload: () => void
}) {
  const [mode, setMode] = useState(policy.mode)
  const [exempt, setExempt] = useState((policy.exempt || []).join('\n'))
  const [rules, setRules] = useState(() => (policy.rules || []).map((r) => ({ ...r, scope: r.scope || 'domain', codes: r.codes.join(', ') })))
  const patch = (i: number, updates: Partial<typeof rules[number]>) =>
    setRules((items) => items.map((row, j) => j === i ? { ...row, ...updates } : row))
  const available = (site: Site) => site.domains.filter((name) => !protectedHosts.includes(name) && !site.disabledDomains?.includes(name))
  const incomplete = !rules.length || rules.some((r) => r.scope === 'nodes' && !r.nodeIds?.length)
  return <FormDialog wide title="自动封禁设置" close={close} ok={mode === 'block' ? '保存并启用封禁' : '保存设置'}
    danger={mode === 'block'} disabled={mode !== 'off' && incomplete} submit={async () => {
      await request(endpoint, 'PUT', {
        mode, exempt: exempt.split(/[\s,，]+/).filter(Boolean),
        rules: rules.map((rule) => ({ ...rule, codes: rule.codes.split(/[\s,，]+/).filter(Boolean).map(Number) })),
      })
      Message.success('自动封禁设置已保存，机器下次同步时更新。')
      reload()
      close()
    }}>
    <Field label="运行模式" hint="所有规则共用此模式。修改设置会清空计数和最近触发记录，已生成的封禁仍保留到期时间。">
      <select value={mode} onChange={(e) => setMode(e.target.value as Policy['mode'])}>
        <option value="off">关闭</option><option value="observe">仅观察 · 记录达标 IP</option><option value="block">自动封禁 · 达标后生成临时规则</option>
      </select>
    </Field>
    {mode === 'off' ? <p className="hint">关闭后保留原有设置。已有临时封禁仍会按时撤回，也可在规则清单提前解封。</p> : <>
    <Field label="豁免 IP 或 CIDR" hint="最多 64 个，换行或逗号隔开。请加入监控、办公出口等共享地址。">
      <textarea rows={2} placeholder="203.0.113.10, 198.51.100.0/24" value={exempt} onChange={(e) => setExempt(e.target.value)} />
    </Field>
    {rules.map((rule, i) => {
      const byDomain = rule.scope === 'domain'
      const site = sites.find((item) => item.id === rule.siteId)
      const domains = site ? available(site) : []
      return <Panel key={i} title={'触发规则 ' + (i + 1)} tools={<LinkButton danger onClick={() => setRules(rules.filter((_, j) => j !== i))}>删除</LinkButton>}>
        <div className="form-grid">
          <Field label="作用范围" hint={byDomain ? '封禁覆盖承载该域名的所有机器和该域名的全部路径。' :
            '跨域名累计，封禁仅影响触发机器的受管 HTTP 服务。'}>
            <select value={rule.scope} onChange={(e) => {
              const scope = e.target.value as Scope
              const path = rule.path === '/' ? '' : rule.path
              patch(i, { scope, siteId: '', domain: '', source: '', nodeIds: undefined, path: scope === 'domain' ? path : path || '/' })
            }}>
              <option value="nodes">指定机器</option>
              <option value="domain">仅指定域名</option>
              <option value="global">全局（所有机器）</option>
            </select>
          </Field>
          {rule.scope === 'nodes' && <Field label="作用机器" hint="可多选。各台机器独立计数，新增服务自动纳入。">
            <Select className="autoban-machines" mode="multiple" showSearch allowClear placeholder="选择机器" aria-label="作用机器" value={rule.nodeIds || []}
              options={nodes.map((n) => ({ value: n.id, label: n.name + (n.status === 'offline' ? '（离线）' : '') }))}
              onChange={(nodeIds) => patch(i, { nodeIds })} />
          </Field>}
          {byDomain && <>
            <Field label="服务">
              <select value={rule.siteId} required onChange={(e) => {
                const target = sites.find((item) => item.id === e.target.value)
                const domain = target && available(target).find((name) => !name.startsWith('*.'))
                patch(i, { siteId: e.target.value, domain: domain || '', source: target?.ipAccess?.sourceHeader ? 'proxy' : '' })
              }}>
                <option value="">选择服务</option>
                {sites.filter((item) => available(item).length).map((item) => <option key={item.id} value={item.id}>{item.name}</option>)}
              </select>
            </Field>
            <Field label="域名" hint={domains.some((name) => name.startsWith('*.')) ? '泛域名请填写要保护的具体子域名。' : undefined}>
              {domains.some((name) => name.startsWith('*.')) ?
                <input required value={rule.domain} placeholder="app.example.com" onChange={(e) => patch(i, { domain: e.target.value })} /> :
                <select required value={rule.domain} onChange={(e) => patch(i, { domain: e.target.value })}>
                  <option value="">选择域名</option>
                  {domains.map((name) => <option value={name} key={name}>{name}</option>)}
                </select>}
            </Field>
            <Field label="客户端来源" hint="CDN 或代理入口须先在服务中配置可信代理与真实 IP 请求头。">
              <select required value={rule.source} onChange={(e) => patch(i, { source: e.target.value })}>
                <option value="">请确认入口类型</option>
                <option value="direct" disabled={!!site?.ipAccess?.sourceHeader}>客户端直接连接</option>
                <option value="proxy">经可信代理 · 仅统计已还原的 IP</option>
              </select>
            </Field>
          </>}
          <Field label="路径前缀" hint={byDomain ? '填写具体路径前缀，不能使用根路径 /。' : '/ 匹配全部路径，也可填写 /api/login 等前缀。'}>
            <input required placeholder="/api/login" maxLength={160} value={rule.path} onChange={(e) => patch(i, { path: e.target.value })} />
          </Field>
          <Field label="失败状态码" hint="输入 1–10 个 4xx 状态码，逗号隔开。">
            <input required value={rule.codes} onChange={(e) => patch(i, { codes: e.target.value })} />
          </Field>
          {([['window', '统计窗口（秒）', 30, 3600], ['threshold', '触发次数', 3, 100000], ['minutes', '封禁时长（分钟）', 1, 10080]] as const).map(([key, label, min, max]) =>
            <Field key={key} label={label} hint={min + '–' + max}>
              <input type="number" required min={min} max={max} value={rule[key] || ''} onChange={(e) => patch(i, { [key]: Number(e.target.value) })} />
            </Field>)}
        </div>
        {!byDomain && <p className="hint">每台机器按各服务的来源设置识别客户端 IP。控制台和证书验证不受影响。</p>}
      </Panel>
    })}
    </>}
    {(mode !== 'off' || !rules.length) && <div className="actions"><Button disabled={rules.length >= 32} onClick={() => {
      if (mode === 'off') setMode('observe')
      setRules([...rules, { id: '', scope: 'nodes', nodeIds: [], siteId: '', domain: '', source: '', path: '/', codes: '401', threshold: 10, window: 300, minutes: 15 }])
    }}>添加触发规则</Button></div>}
  </FormDialog>
}

export function AutoBan({ sites, nodes, protectedHosts }: { sites: Site[]; nodes: NodeRow[]; protectedHosts: string[] }) {
  const data = useResource((signal) => request<{ policy: Policy; events: Hit[] }>(endpoint, 'GET', undefined, signal), [], 10000)
  const [editing, setEditing] = useState<Policy>()
  const policy = data.data?.policy
  const rules = policy?.rules || []
  const nodeName = (id: string) => nodes.find((node) => node.id === id)?.name || id
  const legacy = nodes.filter((node) => rules.some((r) => {
    if (r.scope === 'nodes' || r.scope === 'global') {
      return (r.scope === 'global' || r.nodeIds?.includes(node.id)) && !node.capabilities?.includes('auto-ban-scope')
    }
    return sites.find((site) => site.id === r.siteId)?.nodeIds?.includes(node.id) && !node.capabilities?.includes('auto-ban')
  }))
  const scopeLabel = (r: Rule) => r.scope === 'global' ? '全局' : r.scope === 'nodes' ? '指定机器' : '仅指定域名'
  const pathLabel = (r: Rule) => r.path === '/' ? '全部路径' : r.path
  return <>
    <Panel title="自动临时封禁" tools={<>
      {policy && <Chip tone={policy.mode === 'block' ? 'warn' : policy.mode === 'observe' ? 'blue' : 'neutral'}>{modes[policy.mode]}</Chip>}
      <Button type="primary" disabled={!policy} onClick={() => setEditing(policy)}>自动封禁设置</Button>
    </>}>
      <ErrorBox error={data.error} />
      <p className="hint">开启访问日志后，每台机器按规则和 IP 独立计数。仅观察时不会封禁。执行模式每分钟最多新增 32 条，最多同时保留 512 条自动封禁。日志积压时可能漏计，机器离线会延迟下发和解封。</p>
      {legacy.length > 0 && <p className="hint">以下机器需升级接入程序才能支持所选范围的计数：{legacy.map((n) => n.name).join('、')}</p>}
      {policy && !!policy.exempt?.length && <p className="hint">豁免地址 · {policy.exempt.join('、')}</p>}
      <Grid rows={rules} rowKey={(r) => r.id} loading={data.loading && !policy} empty="暂无触发规则" columns={[
        { title: '作用范围', cell: (r) => <>{scopeLabel(r)}<small className="subline">
          {r.scope === 'nodes' ? r.nodeIds?.map(nodeName).join('、') : r.scope === 'global' ? '所有机器' : r.domain}
        </small></> },
        { title: '路径前缀', cell: pathLabel },
        { title: '来源', cell: (r) => r.source === 'proxy' ? '可信代理' : r.source === 'direct' ? '直连' : '按服务设置' },
        { title: '失败状态码', cell: (r) => r.codes.join('、') },
        { title: '触发条件', cell: (r) => r.window + ' 秒内 ' + r.threshold + ' 次' },
        { title: '封禁时长', cell: (r) => r.minutes + ' 分钟' },
      ]} />
    </Panel>
    <Panel title="最近触发记录" flush tools={<Refresh loading={data.loading} click={data.reload} />}>
      <Grid rows={[...(data.data?.events || [])].reverse()} rowKey={(r) => [r.nodeId, r.at, r.ruleId, r.client].join('/')} empty="暂无触发记录" columns={[
        { title: '触发时间', cell: (r) => time(r.at * 1000) },
        { title: '触发机器', cell: (r) => nodeName(r.nodeId) },
        { title: '客户端 IP', cell: (r) => <span className="mono">{r.client}</span> },
        { title: '触发规则', cell: (r) => {
          const rule = rules.find((item) => item.id === r.ruleId)
          return rule ? (rule.domain || scopeLabel(rule)) + ' · ' + pathLabel(rule) + ' · ' + rule.codes.join('、') : '—'
        } },
        { title: '处理结果', cell: (r) => states[r.state] || '—' },
      ]} />
    </Panel>
    {editing && <Settings policy={editing} sites={sites} nodes={nodes} protectedHosts={protectedHosts} close={() => setEditing(undefined)} reload={data.reload} />}
  </>
}
