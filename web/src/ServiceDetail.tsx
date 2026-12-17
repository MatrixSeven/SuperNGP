import { useEffect, useState } from 'react'
import { Button, Message, Spin, Switch } from '@arco-design/web-react'
import { IconEdit } from '@arco-design/web-react/icon'
import { ident, request, useResource } from './api'
import { canReissue, certificateBusy, ReissueCertificate, ServiceCertificate } from './acme-form'
import CertificateSwitch from './CertificateSwitch'
import type { BlacklistData } from './BlockIP'
import { DetailLayout } from './DetailLayout'
import { DomainStateDialog } from './DomainEntries'
import { domainEnabled, domainURL } from './domains'
import Logs from './Logs'
import { canPublish, sitePublication, type PublicationPlan } from './Publishing'
import type { AccessPolicy, Cert, NodeRow, Site, Upstream } from './models'
import ServiceDeployments, { useServiceDeployments } from './ServiceDeployments'
import { ServiceIPAccess } from './service-ip-access'
import { ServiceOverview } from './ServiceOverview'
import ServiceWorkspace from './ServiceWorkspace'
import SiteForm from './SiteForm'
import { Chip, DomainActions, ErrorBox, Field, FormDialog, Grid, Panel, RowMenu, PageTabs, TaskProgress } from './ui'
import { routeURL, useHashRoute } from './router'
import './service-traffic.css'

export type ServiceDetailTab = 'overview' | 'routes' | 'edit' | 'deploy'
type WorkspaceTab = 'overview' | 'routing' | 'security' | 'logs' | 'deploy'

export default function ServiceDetail({ site, nodes, allNodes = nodes, groups, certificates, policies, inspectNode, saved, close, publication, publish, revisions }: {
  site: Site; nodes: NodeRow[]; allNodes?: NodeRow[]; groups: Upstream[]; certificates: Cert[]; policies: AccessPolicy[]
  inspectNode: (id: string) => void; saved: () => void; close: () => void
  publication: PublicationPlan[]; publish: (site: Site, nodeIds: string[]) => void
  revisions?: Record<string, number>
}) {
  const { params, setParams, navigate } = useHashRoute()
  const key = params.get('tab')
  const tab: WorkspaceTab = key === 'routing' || key === 'security' || key === 'logs' || key === 'deploy' ? key : 'overview'
  const open = (tab: WorkspaceTab) => setParams({ tab, edit: undefined })
  const edit = params.get('edit') === '1'
  const [issue, setIssue] = useState(params.get('certificateAction') === 'issue')
  const [access, setAccess] = useState(params.get('serviceAction') === 'access')
  const [switchCert, setSwitchCert] = useState(params.get('certificateAction') === 'switch')
  const [renewId, setRenewId] = useState('')
  const [draftSaved, setDraftSaved] = useState(false)
  const [clone, setClone] = useState(false)
  const [enabled, setEnabled] = useState<boolean>()
  const [domain, setDomain] = useState<{ host: string; enabled: boolean }>()
  const [note, setNote] = useState<{ host: string; text: string }>()
  const [adding, setAdding] = useState(false)
  const [newDomain, setNewDomain] = useState('')
  const [checking, setChecking] = useState(false)
  const deployment = useServiceDeployments(site.id, checking ? 2500 : 8000, tab === 'routing' || tab === 'security' || tab === 'deploy')
  const results = Object.entries(revisions || {}).map(([id, revision]) => {
    const row = deployment.data?.deployments.find((item) => item.nodeId === id)
    const state = row && row.appliedRevision >= revision ? 'applied' : row?.attemptedRevision === revision && row.applyError ? 'failed' : 'pending'
    return { id, name: row?.nodeName || id, state, error: row?.applyError }
  })
  const waiting = results.some((item) => item.state === 'pending')
  useEffect(() => {
    if (!waiting || !revisions) { setChecking(false); return }
    setChecking(true)
  }, [revisions, waiting])
  useEffect(() => {
    if (!checking) return
    const timer = window.setTimeout(() => setChecking(false), 60000)
    return () => window.clearTimeout(timer)
  }, [checking])

  const observed = deployment.data?.deployments.filter((row) => row.assigned || row.desiredPresent || row.appliedPresent || row.unconfirmed)
  const pending = sitePublication(publication, site, observed?.map((row) => row.nodeId))
  const sending = waiting || pending.some((plan) => plan.action === 'sync')
  const publishable = sending ? [] : pending.filter(canPublish)
  const publishNodes = (nodeIds = publishable.map((plan) => plan.nodeId)) => publish(site, nodeIds)
  const editor = useResource((signal) => edit || clone ? request<Site>('/services/' + ident(site.id), 'GET', undefined, signal)
    : Promise.resolve(undefined), [site.id, edit, clone])
  const notesPath = '/services/' + ident(site.id) + '/domain-notes'
  const loadNotes = tab === 'routing' && site.domains.length > 0
  const notes = useResource((signal) => loadNotes
    ? request<Record<string, string>>(notesPath, 'GET', undefined, signal) : Promise.resolve(undefined), [notesPath, loadNotes])
  const blacklist = useResource((signal) => tab === 'security'
    ? request<BlacklistData>('/blacklist', 'GET', undefined, signal) : Promise.resolve(undefined), [tab])
  const matchingRules = blacklist.data?.rules.filter((rule) => !rule.deleted && !rule.expired &&
    (rule.siteId ? rule.siteId === site.id : !rule.nodeIds?.length || rule.nodeIds.some((id) => site.nodeIds?.includes(id))))
  const certs = new Map(certificates.map((c) => [c.id, c]))
  const attached = certs.get(site.certificateId || '')
  const plan = certificates.find((c) => c.siteId === site.id)
  const renew = certs.get(renewId)
  const refresh = () => { saved(); deployment.reload(); editor.reload() }
  const inspectCert = (id: string) => navigate('certificates', { id, from: location.hash })
  function openEditor() {
    setParams({ edit: '1' })
    history.replaceState({ ...history.state, serviceEditor: site.id }, '')
  }
  function closeEditor() {
    if (history.state?.serviceEditor === site.id) {
      history.back()
    } else {
      setParams({ edit: undefined }, { replace: true })
    }
  }
  useEffect(() => {
    if (params.get('certificateAction') || params.get('serviceAction')) {
      setParams({ certificateAction: undefined, serviceAction: undefined }, { replace: true })
    }
  }, [params])
  function certificateAction() {
    if (plan?.autoPublish === 'pending') inspectCert(plan.id)
    else if (attached && certificateBusy(attached)) inspectCert(attached.id)
    else if (attached && canReissue(attached)) setRenewId(attached.id)
    else setIssue(true)
  }
  const editorForm = editor.data?.id === site.id && <SiteForm focusProtection={edit && params.get('focus') === 'protection'} key={clone ? 'clone' : site.id} embedded={edit && !clone} initial={clone
    ? { ...editor.data, id: '', name: editor.data.name + ' 副本', domains: [], nodeIds: [], enabled: false, defaultHttp: false, defaultHttps: false }
    : editor.data} nodes={allNodes} upstreams={groups} certs={certificates} policies={policies}
    close={clone ? () => setClone(false) : closeEditor} saved={(record, mode) => {
      refresh()
      if (clone) { setClone(false); navigate('services/detail', { id: record.id, from: location.hash }); return }
      closeEditor()
      setDraftSaved(mode !== 'details')
      if (mode === 'review') {
        publish(record, [...new Set([...(site.nodeIds || []), ...(record.nodeIds || []), ...(observed || []).map((row) => row.nodeId)])])
      }
    }} />
  const content = <>
    {tab === 'overview' && <ServiceOverview site={site} nodes={nodes} />}
    {tab === 'routing' && <>
      <Panel title="绑定域名" tools={<Button onClick={() => { setNewDomain(''); setAdding(true) }}>快速添加域名</Button>} flush>
        {notes.error && <div className="panel-toolbar">
          <ErrorBox error={notes.error} />
          <Button onClick={notes.reload} loading={notes.refreshing}>重试读取备注</Button>
        </div>}
        <Grid rows={site.domains.map((host) => ({ host }))} rowKey={({ host }) => host} loading={false} empty="尚未绑定域名" columns={[
          { title: '域名', width: '38%', cell: ({ host }) => <DomainActions domain={host} href={domainURL(site, host)} detailHref={routeURL('domains/detail', { site: site.id, host, from: location.hash })} /> },
          { title: '备注', cell: ({ host }) => {
            const text = notes.data?.[host] || ''
            return <div className="bound-domain-note">
              {text && <span title={text}>{text}</span>}
              <Button type="text" size="mini" icon={<IconEdit />} aria-label={(text ? '编辑 ' : '添加 ') + host + ' 的备注'}
                disabled={!notes.data} onClick={() => setNote({ host, text })}>{text ? undefined : '添加备注'}</Button>
            </div>
          } },
          { title: '启用', width: 96, cell: ({ host }) => <Switch aria-label={host + ' 入口'} checked={domainEnabled(site, host)} disabled={!site.enabled} onChange={(enabled) => setDomain({ host, enabled })} /> },
        ]} />
      </Panel>
    </>}
    {(tab === 'overview' || tab === 'routing' || tab === 'security') && <ServiceWorkspace
      section={tab === 'routing' ? 'routes' : tab} openRoutes={() => open('routing')}
      site={site} nodes={nodes} groups={groups} certificates={certs} plan={plan} resource={deployment}
      manage={() => open('deploy')} issue={certificateAction}
      issueLabel={attached && certificateBusy(attached) ? '查看签发进度' : attached && canReissue(attached) ? '重新签发' : '申请证书'}
      switchCertificate={() => setSwitchCert(true)} inspectCert={inspectCert} inspectNode={inspectNode}
      publication={publishable} publish={publishNodes} />}
    {tab === 'security' && <><Panel title="访问策略" tools={<Button onClick={() => setAccess(true)}>配置服务 IP 规则</Button>}>
      <p className="hint">执行顺序：全局或域名黑名单 → 路径访问策略组 → 服务级访问设置</p>
      {[...new Set([site.accessPolicyId, ...site.routes.map((row) => row.accessPolicyId)].filter(Boolean))].map((id) => <div key={id}>
        <a className="link-button" href={routeURL('security', { tab: 'policies', policy: id })}>{policies.find((policy) => policy.id === id)?.name || id}</a>
      </div>)}
    </Panel>
    <Panel title="适用的 IP 黑名单" tools={<a className="link-button" href={routeURL('security', { tab: 'blacklist' })}>管理黑名单</a>} flush>
      <ErrorBox error={blacklist.error} />
      <Grid rows={matchingRules} loading={blacklist.loading} rowKey={(rule) => rule.id} empty="暂无适用规则" columns={[
        { title: 'IP / CIDR', cell: (rule) => <code>{rule.cidr}</code> },
        { title: '作用范围', cell: (rule) => rule.domain || (rule.nodeIds?.length ? '指定机器' : '全局') },
        { title: '备注', cell: (rule) => rule.note || '—' },
      ]} />
    </Panel></>}
    {tab === 'logs' && <Logs scope={{ kind: 'service', id: site.id }} />}
    {tab === 'deploy' && <ServiceDeployments embedded site={site} resource={deployment} saved={refresh} close={close}
      publication={publishable} publish={publishNodes} />}
  </>
  return <>
    <DetailLayout title={site.name} section="代理服务" description={site.domains.length > 1
      ? site.domains[0] + ' · 另有 ' + (site.domains.length - 1) + ' 个域名' : site.domains[0]}
      from={params.get('from')} fallback="#services" tabs={<PageTabs<WorkspaceTab | 'edit'> label="服务详情" value={edit ? 'edit' : tab}
        onChange={(next) => { if (next !== 'edit') open(next) }} items={[
        ['overview', '概览与流量'], ['routing', '域名与路由'], ['security', '证书与安全'], ['logs', '访问日志'], ['deploy', '发布与历史'],
        ...(edit ? [['edit', '编辑配置']] as const : []),
      ]} />} actions={<>
        <Switch aria-label="启用服务" checked={site.enabled} disabled={edit} onChange={setEnabled} />
        <Chip tone={site.enabled ? 'good' : 'neutral'}>{site.enabled ? '已启用' : '已停用'}</Chip>
        {!edit && <Button onClick={openEditor}>编辑配置</Button>}
        {sending ? <span className="actions" role="status"><Spin size={14} /> 发布中</span>
          : !edit && !!publishable.length && <Button type="primary" onClick={() => publishNodes()}>发布配置 · {publishable.length} 台</Button>}
        <RowMenu items={[
          { label: '克隆服务（已保存版本）', disabled: edit, run: () => setClone(true) },
          { label: '下线或删除…', disabled: edit, danger: true, run: () => open('deploy') },
        ]} />
      </>}>
      {(draftSaved && !revisions || !!pending.length) && <div className="health-banner warn" role="status">
        <span>{pending.some((row) => row.applyError) ? '机器发布失败'
          : pending.some((row) => row.action === 'publish') ? '配置有变更，发布后生效'
          : pending.length ? '已下发，等待机器校验、重载及回报'
          : site.nodeIds?.length ? '草稿已保存' : '草稿已保存，请先绑定机器'}</span>
        <Button type="text" onClick={() => open('deploy')}>查看发布记录</Button>
      </div>}
      {results.length > 0 && <div className="stack" aria-label="发布进度">
        {results.map((item) => <Panel key={item.id} title={item.name + ' · 发布进度'}
          tools={<a className="link-button" href={routeURL('nodes/detail', { id: item.id, tab: 'tasks', from: location.hash })}>查看机器任务</a>}>
          <TaskProgress steps={['已下发', '校验与重载', '已生效']} current={item.state === 'applied' ? 3 : 1}
            error={item.state === 'failed' ? item.error : undefined}
            waiting={item.state === 'pending' ? checking ? '等待机器校验、重载并回报结果' : '仍在等待回报，可返回这里检查' : undefined}
            retry={item.state === 'pending' && !checking ? () => { deployment.reload(); setChecking(true) } : undefined} />
        </Panel>)}
      </div>}
      {edit && !clone ? <><ErrorBox error={editor.error} retry={editor.reload} />
        {editorForm || (editor.loading && <p className="hint">正在读取服务配置…</p>)}
      </> : content}
    </DetailLayout>
    {clone && <><ErrorBox error={editor.error} />{editorForm}</>}
    {enabled !== undefined && <FormDialog danger={!enabled} title={(enabled ? '启用 ' : '停用 ') + site.name} ok="确认并下发" close={() => setEnabled(undefined)}
      submit={async () => {
        if (enabled) {
          const current = await request<Site>('/services/' + ident(site.id))
          const record = await request<Site>('/services/' + ident(site.id), 'PUT', { ...current, enabled: true })
          publish(record, record.nodeIds || [])
        } else {
          await request('/services/' + ident(site.id) + '/unpublish', 'POST', {})
          open('deploy')
        }
        setEnabled(undefined)
        refresh()
      }}>
      <p>{enabled ? '保存启用状态后，在发布窗口确认将变更下发至承载机器。'
        : '下发成功后，承载机器将停止接收此服务的流量。可重新启用并发布。'}</p>
    </FormDialog>}
    {adding && <FormDialog title="快速添加域名" ok="保存草稿" close={() => setAdding(false)} submit={async () => {
      const host = newDomain.toLowerCase().trim()
      if (!/^(?:\*\.)?(?:[a-z0-9](?:[a-z0-9-]*[a-z0-9])?\.)+[a-z0-9](?:[a-z0-9-]*[a-z0-9])?$/.test(host)) throw Error('请输入一个有效域名')
      const latest = await request<Site>('/services/' + ident(site.id))
      if (latest.domains.includes(host)) throw Error('此域名已在服务中')
      await request('/services/' + ident(site.id), 'PUT', { ...latest, domains: [...latest.domains, host] })
      refresh()
      setAdding(false)
      navigate('domains/detail', { site: site.id, host, added: '1', from: location.hash })
    }}>
      <label>域名<input required autoFocus aria-label="域名" value={newDomain} onChange={(event) => setNewDomain(event.target.value)} /></label>
    </FormDialog>}
    {domain && <DomainStateDialog site={site} domain={domain.host} enabled={domain.enabled} close={() => setDomain(undefined)} saved={refresh} />}
    {note && <FormDialog title="域名备注" close={() => setNote(undefined)} submit={async () => {
      await request(notesPath, 'PUT', { domain: note.host, note: note.text })
      notes.reload()
      setNote(undefined)
      Message.success('备注已保存')
    }}>
      <p className="hint">{note.host}</p>
      <Field label="备注" hint="留空可清除备注。"><textarea rows={3} maxLength={240} autoFocus value={note.text}
        onChange={(event) => setNote({ ...note, text: event.target.value })} /></Field>
    </FormDialog>}
    {access && <ServiceIPAccess site={site} close={() => setAccess(false)} saved={() => refresh()} />}
    {issue && <ServiceCertificate site={site} nodes={nodes} previous={attached} close={() => setIssue(false)}
      issued={(id) => { setIssue(false); refresh(); inspectCert(id) }} />}
    {renew && <ReissueCertificate cert={renew} close={() => setRenewId('')}
      submitted={() => { setRenewId(''); refresh(); inspectCert(renew.id) }} />}
    {switchCert && <CertificateSwitch sites={[site]} close={() => setSwitchCert(false)} saved={() => {
      setSwitchCert(false); refresh()
    }} />}
  </>
}
