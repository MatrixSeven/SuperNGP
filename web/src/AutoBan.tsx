import { useState } from 'react'
import { Button, Message, Select } from '@arco-design/web-react'
import { request, time, useResource } from './api'
import type { NodeRow, Site } from './models'
import { Chip, ErrorBox, Field, FormDialog, Grid, LinkButton, Panel, Refresh } from './ui'

type Scope = 'nodes' | 'domain' | 'global'
type Scan = 'sensitive' | 'scan404'
type Rule = {
  scan?: Scan
  id: string
  scope?: Scope
  nodeIds?: string[]
  siteId: string
  domain: string
  source: string
  path: string
  codes: number[] | null
  window: number
  threshold: number
  minutes: number
}
type Policy = { mode: 'off' | 'observe' | 'block'; exempt: string[]; rules: Rule[] }
type Hit = { sensitive2xx?: boolean; at: number; client: string; ruleId: string; nodeId: string; state: string }
export const modes = { off: '已关闭', observe: '仅观察', block: '自动封禁' }
const states: Record<string, string> = { observed: '仅观察', pending: '等待合批', created: '已生成规则', skipped: '已跳过', limited: '已达封禁上限' }
const endpoint = '/blacklist/auto'

export type BanData = { policy: Policy; events: Hit[] }
const scanBanHours = 8
const presets = {
  sensitive: { title: '敏感文件探测', hint: '识别 .env、.git/config、id_rsa 等敏感路径，含返回 2xx 的请求。', window: 300, threshold: 3 },
  scan404: { title: '批量 404 扫描', hint: '忽略重复路径、查询参数与常见图片、脚本、字体和模型文件。', window: 60, threshold: 20 },
}
const ruleName = (r: Rule) => r.scan ? presets[r.scan].title : (r.path === '/' ? '全部路径' : r.path)
const condition = (r: Rule) => r.window + ' 秒内 ' + r.threshold + (r.scan ? ' 个不同路径' : ' 次')
function preset(scan?: Scan): Rule {
  return { id: '', scope: 'nodes', nodeIds: [], siteId: '', domain: '', source: '', path: '/', scan,
    codes: scan ? [] : [401], threshold: scan ? presets[scan].threshold : 10, window: scan ? presets[scan].window : 300, minutes: scan ? scanBanHours * 60 : 15 }
}
const scanTypes = Object.keys(presets) as Scan[]

function unsupported(rules: Omit<Rule, 'codes'>[], nodes: NodeRow[], sites: Site[]) {
  return nodes.filter(node => rules.some(r => {
    const domain = !r.scope || r.scope === 'domain'
    const targeted = domain ? sites.find(s => s.id === r.siteId)?.nodeIds?.includes(node.id)
      : r.scope === 'global' || r.nodeIds?.includes(node.id)
    return targeted && !node.capabilities?.includes(r.scan ? 'auto-ban-scan' : domain ? 'auto-ban' : 'auto-ban-scope')
  }))
}

function Settings({ policy, sites, nodes, protectedHosts, close, reload }: {
  policy: Policy; sites: Site[]; nodes: NodeRow[]; protectedHosts: string[]; close: () => void; reload: () => void
}) {
  const [mode, setMode] = useState(policy.mode)
  const [exempt, setExempt] = useState((policy.exempt || []).join('\n'))
  const [rules, setRules] = useState(() => (policy.rules || []).map((r) => ({ ...r, scope: r.scope || 'domain', codes: (r.codes || []).join(', ') })))
  const patch = (i: number, updates: Partial<typeof rules[number]>) =>
    setRules((items) => items.map((row, j) => j === i ? { ...row, ...updates } : row))
  const available = (site: Site) => site.domains.filter((name) => !protectedHosts.includes(name) && !site.disabledDomains?.includes(name))
  function add(scan?: Scan) {
    if (mode === 'off') setMode('observe')
    const r = preset(scan)
    setRules([...rules, { ...r, scope: 'nodes', codes: (r.codes || []).join(', ') }])
  }
  const legacy = unsupported(rules, nodes, sites)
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
    </>}
    <div className="actions guard-add">
      {scanTypes.map(key => <Button key={key} disabled={rules.length >= 32} onClick={() => add(key)}>＋ {presets[key].title}</Button>)}
      <Button disabled={rules.length >= 32} onClick={() => add()}>添加触发规则</Button>
    </div>
    {mode !== 'off' && legacy.length > 0 && <p role="status" className="hint">
      以下机器需升级接入程序才能执行所选规则：{legacy.map(n => n.name).join('、')}。 <a className="link-button" target="_blank" rel="noreferrer" href="#nodes?tab=releases">版本与升级 ↗</a>
    </p>}
    {mode !== 'off' && rules.map((rule, i) => {
      const byDomain = rule.scope === 'domain'
      const site = sites.find((item) => item.id === rule.siteId)
      const domains = site ? available(site) : []
      return <Panel key={i} title={(i + 1) + ' · ' + (rule.scan ? presets[rule.scan].title : '自定义路径与状态码')} tools={<LinkButton danger onClick={() => setRules(rules.filter((_, j) => j !== i))}>删除</LinkButton>}>
        {rule.scan && <p className="hint">{presets[rule.scan].hint} 同一 IP 按不同路径计数。{rule.scan === 'sensitive' && ' 普通 /login 和 /product 不计入。'}</p>}
        <div className="form-grid">
          <Field label="作用范围" hint={byDomain ? '封禁覆盖承载该域名的所有机器和该域名的全部路径。' :
            '跨域名累计，封禁仅影响触发机器的受管 HTTP 服务。'}>
            <select value={rule.scope} onChange={(e) => {
              const scope = e.target.value as Scope
              const path = rule.path === '/' ? '' : rule.path
              patch(i, { scope, siteId: '', domain: '', source: '', nodeIds: undefined, path: !rule.scan && scope === 'domain' ? path : path || '/' })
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
          {!rule.scan && <>
          <Field label="路径前缀" hint={byDomain ? '填写具体路径前缀，不能使用根路径 /。' : '/ 匹配全部路径，也可填写 /api/login 等前缀。'}>
            <input required placeholder="/api/login" maxLength={160} value={rule.path} onChange={(e) => patch(i, { path: e.target.value })} />
          </Field>
          <Field label="失败状态码" hint="输入 1–10 个 4xx 状态码，逗号隔开。">
            <input required value={rule.codes} onChange={(e) => patch(i, { codes: e.target.value })} />
          </Field>
          </>}
          {([['window', '统计窗口（秒）', 30, 3600], ['threshold', rule.scan ? '不同路径数' : '触发次数', 3, rule.scan ? 32 : 100000], ['minutes', '封禁时长（分钟）', 1, 10080]] as const).map(([key, label, min, max]) =>
            <Field key={key} label={label} hint={min + '–' + max}>
              <input type="number" required min={min} max={max} value={rule[key] || ''} onChange={(e) => patch(i, { [key]: Number(e.target.value) })} />
            </Field>)}
        </div>
        {!byDomain && <p className="hint">每台机器按各服务的来源设置识别客户端 IP。控制台和证书验证不受影响。</p>}
      </Panel>
    })}
  </FormDialog>
}

export function AutoBan({ sites, nodes, protectedHosts, eventsOnly }: { eventsOnly?: boolean; sites: Site[]; nodes: NodeRow[]; protectedHosts: string[] }) {
  const data = useResource((signal) => request<BanData>(endpoint, 'GET', undefined, signal), [], 10000)
  const [editing, setEditing] = useState<Policy>()
  const policy = data.data?.policy
  const rules = policy?.rules || []
  const nodeName = (id: string) => nodes.find((node) => node.id === id)?.name || id
  const legacy = unsupported(rules, nodes, sites)
  const scopeLabel = (r: Rule) => r.scope === 'global' ? '全局' : r.scope === 'nodes' ? '指定机器' : '仅指定域名'
  const events = (
    <Panel title="最近触发记录" flush tools={<Refresh loading={data.loading} click={data.reload} />}>
      <Grid rows={[...(data.data?.events || [])].reverse()} rowKey={(r) => [r.nodeId, r.at, r.ruleId, r.client].join('/')} empty="暂无触发记录" columns={[
        { title: '触发时间', cell: (r) => time(r.at * 1000) },
        { title: '触发机器', cell: (r) => nodeName(r.nodeId) },
        { title: '客户端 IP', cell: (r) => <span className="mono">{r.client}</span> },
        { title: '触发规则', cell: (r) => {
          const rule = rules.find((item) => item.id === r.ruleId)
          return rule ? <>{rule.domain || scopeLabel(rule)} · {ruleName(rule)} · {condition(rule)}
            {r.sensitive2xx && <small className="subline">含 2xx 响应，请核对访问日志</small>}</> : '—'
        } },
        { title: '处理结果', cell: (r) => states[r.state] || '—' },
      ]} />
    </Panel>
  )
  if (eventsOnly) return <><ErrorBox error={data.error} />{events}</>
  return <>
    <div className="guard-presets">
      {scanTypes.map(key => <section className="panel" key={key}>
        <div className="guard-title"><strong>{presets[key].title}</strong><Chip tone="blue">{condition(preset(key))} · 封禁 {scanBanHours} 小时</Chip></div>
        <p className="hint">{presets[key].hint}</p>
        <Button aria-label={'使用预设 · ' + presets[key].title} disabled={!policy || rules.length >= 32} onClick={() => policy && setEditing({ ...policy,
          mode: policy.mode === 'off' ? 'observe' : policy.mode, rules: [...rules, preset(key)] })}>使用预设</Button>
      </section>)}
    </div>
    <Panel title="自动临时封禁" tools={<>
      {policy && <Chip tone={policy.mode === 'block' ? 'warn' : policy.mode === 'observe' ? 'blue' : 'neutral'}>{modes[policy.mode]}</Chip>}
      <Button type="primary" disabled={!policy} onClick={() => setEditing(policy)}>自动封禁设置</Button>
    </>}>
      <ErrorBox error={data.error} />
      <p className="hint">依赖访问日志，每台机器按 IP 独立计数。仅观察时不会封禁。每分钟最多新增 32 条，同时保留 512 条。OpenResty 支持动态封禁，原生 Nginx 按批热加载。日志积压可能漏计，离线会延迟下发。</p>
      {legacy.length > 0 && <p className="hint">以下机器需升级接入程序才能支持所选范围的计数：{legacy.map((n) => n.name).join('、')}</p>}
      {policy && !!policy.exempt?.length && <p className="hint">豁免地址 · {policy.exempt.join('、')}</p>}
      <Grid rows={rules} rowKey={(r) => r.id} loading={data.loading && !policy} empty="暂无触发规则" columns={[
        { title: '作用范围', cell: (r) => <>{scopeLabel(r)}<small className="subline">
          {r.scope === 'nodes' ? r.nodeIds?.map(nodeName).join('、') : r.scope === 'global' ? '所有机器' : r.domain}
        </small></> },
        { title: '规则 / 路径', cell: ruleName },
        { title: '来源', cell: (r) => r.source === 'proxy' ? '可信代理' : r.source === 'direct' ? '直连' : '按服务设置' },
        { title: '状态码', cell: (r) => r.scan === 'sensitive' ? '不限' : r.scan ? '404' : r.codes?.join('、') },
        { title: '触发条件', cell: condition },
        { title: '封禁时长', cell: (r) => r.minutes % 60 === 0 ? r.minutes / 60 + ' 小时' : r.minutes + ' 分钟' },
      ]} />
    </Panel>
    {events}
    {editing && <Settings policy={editing} sites={sites} nodes={nodes} protectedHosts={protectedHosts} close={() => setEditing(undefined)} reload={data.reload} />}
  </>
}
