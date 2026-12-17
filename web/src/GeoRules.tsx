import { useState } from 'react'
import "./protection.css"
import { Button, Message, Select } from '@arco-design/web-react'
import { IconPlus } from '@arco-design/web-react/icon'
import { ident, request, useResource } from './api'
import { PublishDialog, usePublication } from './Publishing'
import { Chip, ErrorBox, Field, FormDialog, Grid, Heading, LinkButton, Panel, Refresh, Segments } from './ui'
import type { NodeRow, Site } from './models'

const scopes = { global: '全局', node: '指定机器', site: '指定服务' }
type Policy = { scope: keyof typeof scopes; target?: string; mode: 'allow' | 'deny'; blockUnknown: boolean; drop: boolean }
type Rule = { id: string; regions: string[]; policy: Policy; count: number; error?: string }
type Catalog = { rules: Rule[]; ready: boolean; protectedHosts: string[] | null }
const endpoint = '/geo-rules'
const countries = 'CN US HK MO TW JP SG KR GB DE FR CA AU RU AD AE AF AG AI AL AM AO AQ AR AS AT AW AX AZ BA BB BD BE BF BG BH BI BJ BL BM BN BO BQ BR BS BT BV BW BY BZ CC CD CF CG CH CI CK CL CM CO CR CU CV CW CX CY CZ DJ DK DM DO DZ EC EE EG EH ER ES ET FI FJ FK FM FO GA GD GE GF GG GH GI GL GM GN GP GQ GR GS GT GU GW GY HM HN HR HT HU ID IE IL IM IN IO IQ IR IS IT JE JM JO KE KG KH KI KM KN KP KW KY KZ LA LB LC LI LK LR LS LT LU LV LY MA MC MD ME MF MG MH MK ML MM MN MP MQ MR MS MT MU MV MW MX MY MZ NA NC NE NF NG NI NL NO NP NR NU NZ OM PA PE PF PG PH PK PL PM PN PR PS PT PW PY QA RE RO RS RW SA SB SC SD SE SH SI SJ SK SL SM SN SO SR SS ST SV SX SY SZ TC TD TF TG TH TJ TK TL TM TN TO TR TT TV TZ UA UG UM UY UZ VA VC VE VG VI VN VU WF WS YE YT ZA ZM ZW'.split(' ')
const names = new Intl.DisplayNames(['zh-CN'], { type: 'region' })
const provinces = {
  Beijing: '北京', Shanghai: '上海', Tianjin: '天津', Chongqing: '重庆', Hebei: '河北', Shanxi: '山西', Liaoning: '辽宁',
  Jilin: '吉林', Heilongjiang: '黑龙江', Jiangsu: '江苏', Zhejiang: '浙江', Anhui: '安徽', Fujian: '福建', Jiangxi: '江西',
  Shandong: '山东', Henan: '河南', Hubei: '湖北', Hunan: '湖南', Guangdong: '广东', Hainan: '海南', Sichuan: '四川',
  Guizhou: '贵州', Yunnan: '云南', Shaanxi: '陕西', Gansu: '甘肃', Qinghai: '青海', 'Inner Mongolia': '内蒙古',
  Guangxi: '广西', Tibet: '西藏', Ningxia: '宁夏', Xinjiang: '新疆',
}
const labels = new Map(countries.map(code => [code, code === 'CN' ? '中国大陆' : names.of(code) || code]))
for (const [key, label] of Object.entries(provinces)) labels.set('CN/' + key, label)
const options = Array.from(labels, ([value, label]) => ({ value, label: label + ' · ' + value }))
const regionName = (key: string) => labels.get(key) || key
const newRule: Rule = { id: '', count: 0, regions: [], policy: { scope: 'node', mode: 'deny', blockUnknown: false, drop: false } }

function RuleEditor({ initial, catalog, nodes, sites, close, saved }: {
  initial: Rule; catalog: Catalog; nodes: NodeRow[]; sites: Site[]
  close: () => void; saved: (review: boolean) => void
}) {
  const [p, setPolicy] = useState(initial.policy)
  const [regions, setRegions] = useState(initial.regions)
  const patch = (change: Partial<Policy>) => setPolicy({ ...p, ...change })
  const allow = p.mode === 'allow'
  const duplicate = catalog.rules.some(r => r.id !== initial.id && r.policy.scope === p.scope && r.policy.target === p.target)
  const available = sites.filter(s => !catalog.protectedHosts?.some(h => s.domains.some(d => d === h || d.startsWith('*.') && h.endsWith(d.slice(1)))))
  const targets = p.scope === 'node' ? nodes.map(n => ({ label: n.name + (n.address ? ' · ' + n.address : ''), value: n.id }))
    : available.map(s => ({ label: s.name + ' · ' + s.domains.join('、'), value: s.id }))
  const affected = nodes.filter(n => p.scope === 'global' || (p.scope === 'node' ? p.target === n.id
    : sites.find(s => s.id === p.target)?.nodeIds?.includes(n.id)))
  const upgrade = affected.filter(n => !n.capabilities?.includes('geo-drop'))
  const invalid = !regions.length || duplicate || (p.scope !== 'global' && !targets.some(t => t.value === p.target)) || (p.drop && !!upgrade.length)
  async function save(review: boolean) {
    await request(endpoint + (initial.id ? '/' + ident(initial.id) : ''), initial.id ? 'PUT' : 'POST', { policy: p, regions })
    Message.success('地区规则已保存，发布后生效')
    saved(review)
  }
  return <FormDialog title={initial.id ? '编辑地区规则' : '新建地区规则'} close={close} disabled={invalid}
    changed={p !== initial.policy || regions !== initial.regions} ok="保存并查看发布" submit={() => save(true)}
    secondaryOK="保存草稿" secondarySubmit={() => save(false)}>
    <div className="geo-rule-form">
    <Field label="作用范围" hint={p.scope === 'global' ? '所有机器的受管 HTTP / HTTPS 服务，包含后续新增服务。' : undefined}>
      <Segments value={p.scope} items={[['global', '全局'], ['node', '指定机器'], ['site', '指定服务']]}
        onChange={scope => patch({ scope, target: undefined })} />
    </Field>
    {p.scope !== 'global' && <Field label={p.scope === 'node' ? '机器' : '服务'}>
      <Select aria-label={scopes[p.scope]} showSearch placeholder={p.scope === 'node' ? '搜索机器名称或 IP' : '搜索服务名称或域名'}
        value={p.target} options={targets} onChange={target => patch({ target })} />
    </Field>}
    {duplicate && <ErrorBox error="该范围已有规则，请编辑现有规则。" />}
    <Field label="访问模式">
      <Segments value={p.mode} items={[['deny', '黑名单 · 禁止访问'], ['allow', '白名单 · 仅允许']]}
        onChange={mode => patch({ mode, blockUnknown: mode === 'allow' })} />
    </Field>
    <Field label={'国家或地区 · 已选 ' + regions.length} hint={allow ? '只允许所选地区，其他已识别地区将被拦截。' : '拦截所选地区，其他已识别地区放行。'}>
      <Select aria-label="国家或地区" mode="multiple" showSearch allowClear placeholder="搜索中国大陆、美国或 US"
        options={options} value={regions} onChange={setRegions} />
    </Field>
    <div className="form-grid">
      <Field label="未识别 IP">
        <select value={p.blockUnknown ? 'block' : 'pass'} onChange={e => patch({ blockUnknown: e.target.value === 'block' })}>
          <option value="pass">放行</option><option value="block">拒绝</option>
        </select>
      </Field>
      <Field label="拦截响应">
        <select value={p.drop ? '444' : '403'} onChange={e => patch({ drop: e.target.value === '444' })}>
          <option value="403">403 · 拒绝访问</option><option value="444">444 · 断开连接</option>
        </select>
      </Field>
    </div>
    {p.drop && upgrade.length > 0 && <ErrorBox error={'使用 444 前请升级接入程序，或改用 403。需升级机器：' + upgrade.map(n => n.name).join('、')} />}
    <div className="note">按 Nginx 收到的来源 IP 判定。使用 CDN 或代理时请先校准真实 IP。{p.blockUnknown && '未收录的内网地址也会被拒绝。'}</div>
    </div>
  </FormDialog>
}

export default function GeoRules() {
  const [editing, setEditing] = useState<Rule>()
  const [deleting, setDeleting] = useState<Rule>()
  const [review, setReview] = useState(false)
  const lists = useResource(async signal => {
    const [catalog, nodes, sites] = await Promise.all([
      request<Catalog>(endpoint, 'GET', undefined, signal),
      request<NodeRow[]>('/nodes?view=summary', 'GET', undefined, signal),
      request<Site[]>('/services?view=summary', 'GET', undefined, signal),
    ])
    return { catalog, nodes: nodes.filter(n => !n.retiredAt && !n.detachPending && n.status !== 'retired'), sites }
  }, [])
  const { nodes = [], sites = [], catalog } = lists.data || {}
  const publication = usePublication()
  const pending = publication.data?.filter(plan => plan.changes?.some(c => c.details?.includes('地区访问控制'))) || []
  const name = ({ policy: p }: Rule) => p.scope === 'global' ? '所有机器'
    : (p.scope === 'site' ? sites : nodes).find(x => x.id === p.target)?.name || '目标已移除'
  function saved(open: boolean) {
    setEditing(undefined)
    setDeleting(undefined)
    lists.reload()
    publication.invalidate()
    setReview(open)
  }
  return <>
    <Heading title="地区访问控制" description="同一服务优先执行服务规则，其次是机器规则，最后是全局规则。">
      <Refresh loading={lists.refreshing} click={() => { lists.reload(); publication.reload() }} />
      {pending.length > 0 && <Button onClick={() => setReview(true)}>发布变更（{pending.length}）</Button>}
      <Button type="primary" icon={<IconPlus />} disabled={!catalog?.ready} onClick={() => setEditing(newRule)}>新建规则</Button>
    </Heading>
    <ErrorBox error={lists.error || publication.error} />
    {catalog && !catalog.ready && <p className="note">请先在 <a href="#geoip">IP 地理位置</a> 下载数据库。</p>}
    <Panel title="地区规则" flush tools={<><Chip tone={catalog?.ready ? 'good' : 'neutral'}>{catalog?.ready ? '地理库已启用' : '地理库未就绪'}</Chip>
      <a className="link-button" href="#geoip">更新地理库</a></>}>
      <Grid<Rule> loading={lists.loading} rows={catalog?.rules || []} rowKey={r => r.id} empty="暂无地区规则，新建规则后可按国家或地区限制访问" columns={[
        { title: '作用范围', cell: r => <><strong>{name(r)}</strong><small className="subline">{scopes[r.policy.scope]}</small></> },
        { title: '访问模式', cell: r => r.policy.mode === 'allow' ? <Chip tone="good">仅允许</Chip> : <Chip tone="bad">禁止访问</Chip> },
        { title: '国家或地区', cell: r => <><span title={r.regions.map(regionName).join('、')}>{r.regions.slice(0, 4).map(regionName).join('、')}{r.regions.length > 4 && ' +' + (r.regions.length - 4)}</span>
          <small className="subline">{r.count.toLocaleString()} 个网段</small><ErrorBox error={r.error} /></> },
        { title: '未识别 IP', cell: r => r.policy.blockUnknown ? '拒绝' : '放行' },
        { title: '拦截响应', cell: r => r.policy.drop ? '444 · 断开连接' : '403 · 拒绝访问' },
        { title: '操作', cell: r => <div className="actions"><LinkButton onClick={() => setEditing(r)}>编辑</LinkButton>
          <LinkButton danger onClick={() => setDeleting(r)}>删除</LinkButton></div> },
      ]} />
    </Panel>
    <p className="hint">仅作用于受管 HTTP / HTTPS 服务。控制台所在服务{catalog?.protectedHosts?.length ? '（' + catalog.protectedHosts.join('、') + '）' : ''}自动豁免。规则保存后需发布，<a href="#nodes?tab=publish&publishCenter=1">查看机器发布状态</a>。</p>
    {editing && catalog && <RuleEditor initial={editing} nodes={nodes} sites={sites} catalog={catalog} close={() => setEditing(undefined)} saved={saved} />}
    {deleting && <FormDialog danger title="删除地区规则" ok="删除并查看发布" close={() => setDeleting(undefined)}
      submit={async () => { await request(endpoint + '/' + ident(deleting.id), 'DELETE'); saved(true) }}>
      删除「{name(deleting)}」的地区规则后，发布时将继承范围更大的规则。没有其他规则时不再限制地区。
    </FormDialog>}
    {review && publication.loading && <p className="note">正在核对机器配置…</p>}
    {review && !publication.loading && <PublishDialog title="发布地区访问控制" nodeIds={publication.data?.filter(p => pending.includes(p) || p.action === 'blocked').map(p => p.nodeId) || []} publication={publication}
      close={() => setReview(false)} saved={() => publication.reload()} />}
  </>
}
