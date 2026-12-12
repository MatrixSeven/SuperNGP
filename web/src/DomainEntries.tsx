import { useState } from 'react'
import { Button, Message, Switch } from '@arco-design/web-react'
import { ident, request } from './api'
import BlockIP from './BlockIP'
import type { Cert, HostReport, Site, Upstream } from './models'
import { domainEnabled, domainURL, type domainEntries } from './domains'
import { DomainActions, ErrorBox, Field, FormDialog, Grid, RowMenu, Segments } from './ui'
import { routeURL } from './router'
import { useDeploymentSummaries, type DeploymentSummary } from './ServiceDeployments'
import type { ReportRange } from './report-windows'
import { EntryCertificate, EntryMachines, EntryProtocol, EntryRoute, EntryTraffic, entryLogURL, entryServiceName } from './EntryListCells'
import { TagChips, type RowTags } from './Tags'

const pageSize = 20

type DomainEntry = ReturnType<typeof domainEntries>[number]

export default function DomainEntries({ range, entries, upstreams, reports, certs, edit, switchCert, inspect, inspectNode, saved, open, loading, worker, tags }: {
  entries: DomainEntry[]
  upstreams: Upstream[]
  reports: Map<string, HostReport>
  certs: Map<string, Cert>
  edit: (site: Site) => void
  switchCert: (site: Site) => void
  inspectNode: (id: string) => void
  open: (site: Site, host: string) => void
  loading: boolean
  inspect: (id: string) => void
  saved: () => void
  range: ReportRange
  worker: string
  tags: RowTags
}) {
  const [page, setPage] = useState(0)
  const [blocking, setBlocking] = useState<DomainEntry>()
  const lastPage = Math.max(0, Math.ceil(entries.length / pageSize) - 1)
  const active = Math.min(page, lastPage)
  const rows = entries.slice(active * pageSize, (active + 1) * pageSize)
  const { data, reload, error } = useDeploymentSummaries(rows.map((row) => row.site.id))
  const applied = (site: Site, domain: string) => (data?.get(site.id) || [])
    .filter((row) => row.appliedPresent && row.appliedSite?.domains.includes(domain) && domainEnabled(row.appliedSite, domain))
    .sort((a, b) => Number(b.nodeId === worker) - Number(a.nodeId === worker) || Number(b.nodeStatus === 'online') - Number(a.nodeStatus === 'online'))

  return <>
    <ErrorBox error={error} />
    <Grid className="domain-inventory" loading={loading} paginate={false} rows={rows} rowKey={(row) => row.id} empty="暂无匹配的域名入口" columns={[
      { title: '域名 / 所属服务', width: '26%', cell: ({ site, domain }) => {
        const serviceName = entryServiceName(site)
        const same = serviceName.toLowerCase() === domain.toLowerCase()
        return <div className="entry-list-stack">
          <div className="entry-list-primary mono" title={domain}>
            <DomainActions domain={domain} href={domainURL(site, domain)}
              detailHref={routeURL('domains/detail', { site: site.id, host: domain, range, from: location.hash })} />
          </div>
          {same && site.domains.length === 1 ? <span className="entry-list-secondary">独立服务</span>
            : <a className="entry-list-secondary" title={site.name}
              href={routeURL('services/detail', { id: site.id, range, from: location.hash })}>
              {same ? site.domains.length + ' 个域名' : serviceName}
            </a>}
          <TagChips rows={tags} target={site} />
        </div>
      } },
      { title: '入口', width: 64, cell: ({ site, domain }) => <DomainToggle site={site} domain={domain}
        deployments={data?.get(site.id)} saved={() => { saved(); reload() }} /> },
      { title: '协议', width: '13%', cell: ({ site }) => <EntryProtocol site={site} compact /> },
      { title: '证书', width: '10%', cell: ({ site }) => <EntryCertificate site={site} cert={certs.get(site.certificateId || '')} inspect={inspect} /> },
      { title: '生效机器 / 草稿目标', width: '17%', cell: ({ site, domain }) => {
        const machines = applied(site, domain)
        return <div className="entry-list-stack">
          <EntryMachines machines={machines.map((row) => ({ id: row.nodeId, name: row.nodeName, status: row.nodeStatus }))}
            inspect={inspectNode} fallback={!domainEnabled(site, domain) ? '已关闭' : data?.get(site.id) ? '待生效' : '暂无回报'} />
          <div className="entry-list-inline"><small className="entry-list-mini">草稿目标</small>
            <EntryRoute site={site} groups={upstreams} node={worker} compact />
          </div>
          {machines.length ? <a className="link-button"
            href={routeURL('domains/detail', { site: site.id, host: domain, range, from: location.hash })}>
            {machines.some((row) => !row.draftMatchesApplied) ? '有差异 · ' : ''}逐机查看生效目标
          </a> : <small className="hint">未获取生效目标</small>}
        </div>
      } },
      { title: '流量 / 错误', width: '13%', cell: ({ id, site, domain }) => <EntryTraffic report={reports.get(id)}
        errorsURL={entryLogURL(range, site, domain, worker, true)} /> },
      { title: '操作', width: 110, cell: (row) => <div className="row-actions entry-list-actions">
        <a className="link-button" href={entryLogURL(range, row.site, row.domain, worker)}>日志</a>
        <RowMenu items={[
          { label: '设置服务标签', run: () => tags.catalog.setTarget(row.site) },
          { label: '编辑所属服务', run: () => edit(row.site) },
          { label: '域名详情', run: () => open(row.site, row.domain) },
          ...(row.site.httpsPort ? [{ label: '切换证书', run: () => switchCert(row.site) }] : []),
          { label: '封禁相关 IP', danger: true, run: () => setBlocking(row) },
        ]} />
      </div> },
    ]} />
    {lastPage > 0 && <div className="panel-toolbar">
      <span>{entries.length} 个入口 · 第 {active + 1} / {lastPage + 1} 页</span>
      <Button disabled={!active} onClick={() => setPage(active - 1)}>上一页</Button>
      <Button disabled={active === lastPage} onClick={() => setPage(active + 1)}>下一页</Button>
    </div>}
    {blocking && <BlockIP siteId={blocking.site.id} host={blocking.domain} initialScope="domain" close={() => setBlocking(undefined)} />}
  </>
}

export function DomainToggle({ site, domain, deployments, saved }: {
  site: Site
  domain: string
  deployments?: DeploymentSummary[]
  saved: () => void
}) {
  const [confirm, setConfirm] = useState<boolean>()
  return <>
    <Switch size="small" aria-label={domain + ' 入口'} checked={domainEnabled(site, domain)}
      disabled={!site.enabled || !deployments} onChange={setConfirm} />
    {confirm !== undefined && <DomainStateDialog site={site} domain={domain} enabled={confirm}
      machines={deployments?.filter((row) => row.desiredSite?.domains.includes(domain)).map((row) => row.nodeName)}
      close={() => setConfirm(undefined)} saved={saved} />}
  </>
}

export function AddDomain({ sites, close, create, saved }: {
  sites: Site[]
  close: () => void
  create: (domain: string) => void
  saved: (site: Site, domain: string) => void
}) {
  const [domain, setDomain] = useState('')
  const [mode, setMode] = useState<'append' | 'new'>(sites.length ? 'append' : 'new')
  const [site, setSite] = useState(sites[0]?.id || '')
  return <FormDialog title="快速添加域名" close={close} ok={mode === 'new' ? '继续新建服务' : '追加到服务草稿'}
    submit={async () => {
      const name = domain.toLowerCase().trim()
      if (!/^(?:\*\.)?(?:[a-z0-9](?:[a-z0-9-]*[a-z0-9])?\.)+[a-z0-9](?:[a-z0-9-]*[a-z0-9])?$/.test(name))
        throw Error('请输入一个域名，例如 app.example.com')
      if (mode === 'new') { create(name); close(); return }
      const latest = await request<Site>('/services/' + ident(site))
      if (latest.domains.includes(name)) throw Error('此域名已在所选服务中')
      const updated = await request<Site>('/services/' + ident(site), 'PUT', { ...latest, domains: [...latest.domains, name] })
      Message.success('域名已追加到服务草稿')
      saved(updated, name)
      close()
    }}>
    <Field label="域名"><input required value={domain} onChange={(e) => setDomain(e.target.value)} placeholder="app.example.com" /></Field>
    <Segments value={mode} onChange={setMode} items={sites.length
      ? [['append', '追加到已有服务'], ['new', '新建独立服务']]
      : [['new', '新建独立服务']]} />
    {mode === 'append' && <Field label="所属服务"><select value={site} onChange={(e) => setSite(e.target.value)}>
      {sites.map((row) => <option key={row.id} value={row.id}>{row.name}</option>)}
    </select></Field>}
  </FormDialog>
}

export function DomainStateDialog({ site, domain, enabled, machines, close, saved }: {
  site: Site
  domain: string
  enabled: boolean
  machines?: string[]
  close: () => void
  saved: (revisions: Record<string, number>) => void
}) {
  const action = enabled ? '开启' : '关闭'
  return <FormDialog title={action + '域名入口'} ok="确认并下发" danger={!enabled} close={close} submit={async () => {
    const endpoint = '/services/' + ident(site.id)
    const result = await request<{ revisions: Record<string, number> }>(endpoint + '/domain-state', 'PUT', { domain, enabled })
    const entries = Object.entries(result.revisions)
    saved(result.revisions)
    close()
    Message.success(entries.length ? '入口状态已下发，正在等待机器生效' : '入口状态已保存')
  }}>
    <p>{action} {domain}。{machines ? (machines.length ? `将下发到 ${machines.length} 台机器（${machines.join('、')}）。` : '当前没有已发布此域名的机器。')
      : '有已发布此域名的机器时将同步更新。'}{!enabled && '关闭期间此域名的访问会中断，可重新开启。'}</p>
  </FormDialog>
}
