import { useState } from 'react'
import { Input } from '@arco-design/web-react'
import { IconRight } from '@arco-design/web-react/icon'
import { request, useResource } from './api'
import { modes, type BanData } from './AutoBan'
import type { BlacklistData } from './BlockIP'
import type { Site } from './models'
import { routeURL } from './router'
import { ErrorBox, FilterPills, Grid, Heading, Panel, Refresh } from './ui'
import './protection.css'

export default function SecurityOverview() {
  const [q, setQuery] = useState('')
  const [filter, setFilter] = useState('all')
  const { data, error, loading, reload } = useResource(async signal => {
    const [sites, bans, blacklist, geo] = await Promise.all([
      request<Site[]>('/services?view=summary', 'GET', undefined, signal),
      request<BanData>('/blacklist/auto', 'GET', undefined, signal),
      request<BlacklistData>('/blacklist', 'GET', undefined, signal),
      request<{ rules: unknown[]; ready: boolean }>('/geo-rules', 'GET', undefined, signal),
    ])
    return { sites, bans, blacklist, geo }
  }, [])
  const { bans, blacklist, geo, sites = [] } = data || {}
  const active = blacklist?.rules.filter(r => !r.expired && !r.deleted) || []
  const cards = [
    ['auto', '自动封禁', bans && modes[bans.policy.mode], '敏感文件探测 · 批量 404 扫描'],
    ['blacklist', 'IP 黑名单', blacklist && active.length + ' 条', '其中自动封禁 ' + active.filter(r => r.automatic).length + ' 条'],
    ['geo', '地区访问控制', geo && geo.rules.length + ' 条', geo?.ready ? '地理库已启用' : '地理库未就绪'],
    ['events', '安全事件', bans && bans.events.length + ' 条记录', '最近触发 · 查看操作记录'],
  ]
  const query = q.trim().toLowerCase()
  const filtered = sites.filter(s => {
    const p = s.protection
    if (filter === 'rate' && !p?.rate || filter === 'blocks' && !p?.blocks?.length ||
        filter === 'lists' && !p?.lists?.length || filter === 'maintenance' && !p?.maintenance) return false
    return !query || [s.name, ...s.domains].some(value => value.toLowerCase().includes(query))
  })
  return <>
    <Heading title="安全概览"><Refresh click={reload} loading={loading} /></Heading>
    <ErrorBox error={error} />
    <div className="guard-summary">
      {cards.map(([tab, label, value, hint]) => <a className="panel" key={tab} href={'#security?tab=' + tab}>
        <span className="guard-title">{label}<IconRight /></span>
        <strong>{value || '—'}</strong><small className="hint">{value ? hint : '—'}</small>
      </a>)}
    </div>
    <Panel title="服务防护 · 当前草稿" tools={<Input aria-label="搜索服务或域名" placeholder="搜索服务或域名" allowClear value={q} onChange={setQuery} />} flush>
      <div className="panel-toolbar">
        <FilterPills label="按服务防护筛选" value={filter} onChange={setFilter}
          items={[['all','全部服务'],['blocks','请求拦截'],['rate','访问限流'],['lists','IP 数据集'],['maintenance','维护页']]} />
      </div>
      <Grid rows={filtered} rowKey={s => s.id} loading={loading} empty="没有符合条件的服务" columns={[
        { title: '服务 / 域名', width: '30%', cell: s => <><strong>{s.name}</strong><small className="subline">{s.domains[0]}{s.domains.length > 1 && ' +' + (s.domains.length - 1)}</small></> },
        { title: '请求拦截', cell: s => s.protection?.blocks?.length ? s.protection.blocks.length + ' 条' : '—' },
        { title: '访问限流', cell: s => s.protection?.rate ? s.protection.rate.rps + ' 次/秒' + (s.protection.rate.observe ? ' · 观察' : '') : '—' },
        { title: 'IP 数据集', cell: s => s.protection?.lists?.length || '—' },
        { title: '维护页', cell: s => s.protection?.maintenance ? '已开启' : '—' },
        { title: '操作', cell: s => <a className="link-button" href={routeURL('services/detail', { id: s.id, tab: 'routing', edit: 1, focus: 'protection', from: location.hash })}>配置防护</a> },
      ]} />
    </Panel>
  </>
}
