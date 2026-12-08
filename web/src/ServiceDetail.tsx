import { useState } from 'react'
import { Button } from '@arco-design/web-react'
import { ident, request, useResource } from './api'
import { canReissue, certificateBusy, ReissueCertificate, ServiceCertificate } from './acme-form'
import CertificateSwitch from './CertificateSwitch'
import { CertSheet } from './Certificates'
import { PublishDialog } from './node-dialogs'
import type { AccessPolicy, Cert, NodeRow, Site, Upstream } from './models'
import ServiceDeployments, { useServiceDeployments } from './ServiceDeployments'
import { ServiceIPAccess } from './service-ip-access'
import ServiceWorkspace from './ServiceWorkspace'
import SiteForm from './SiteForm'
import { ErrorBox, Segments, Sheet } from './ui'
import { useHashRoute } from './router'

export type ServiceDetailTab = 'overview' | 'routes' | 'edit' | 'deploy'

export default function ServiceDetail({ site, sites, nodes, allNodes = nodes, groups, certificates, policies, inspectNode, saved, close }: {
  site: Site; sites: Site[]; nodes: NodeRow[]; allNodes?: NodeRow[]; groups: Upstream[]; certificates: Cert[]; policies: AccessPolicy[]
  inspectNode: (id: string) => void; saved: () => void; close: () => void
}) {
  const { params, setParams } = useHashRoute()
  const key = params.get('serviceTab')
  const tab = key === 'edit' || key === 'deploy' || key === 'routes' ? key : 'overview'
  const open = (serviceTab: ServiceDetailTab) => setParams({ serviceTab })
  const [draft, setDraft] = useState<Site>()
  const [publish, setPublish] = useState(false)
  const [issue, setIssue] = useState(params.get('certificateAction') === 'issue')
  const [access, setAccess] = useState(params.get('serviceAction') === 'access')
  const [switchCert, setSwitchCert] = useState(params.get('certificateAction') === 'switch')
  const [certFocus, setCertFocus] = useState('')
  const [renewId, setRenewId] = useState('')
  const deployment = useServiceDeployments(site.id, 8000, tab === 'routes')
  const editor = useResource((signal) => tab === 'edit' ? request<Site>('/services/' + ident(site.id), 'GET', undefined, signal)
    : Promise.resolve(undefined), [site.id, tab])
  const certs = new Map(certificates.map((c) => [c.id, c]))
  const attached = certs.get(site.certificateId || '')
  const plan = certificates.find((c) => c.siteId === site.id)
  const renew = certs.get(renewId)
  const inspected = certs.get(certFocus)
  const refresh = () => { saved(); deployment.reload(); editor.reload() }
  function certificateAction() {
    if (plan?.autoPublish === 'pending') setCertFocus(plan.id)
    else if (attached && certificateBusy(attached)) setCertFocus(attached.id)
    else if (attached && canReissue(attached)) setRenewId(attached.id)
    else setIssue(true)
  }

  return <>
    <Sheet title={site.name + ' · 服务详情'} close={close}>
      <div className="tabs-line"><Segments value={tab} onChange={open} items={[
        ['overview', '概览与生效回报'], ['routes', '路由与证书'], ['edit', '编辑配置'], ['deploy', '部署与下线'],
      ]} /></div>
      {draft && <div role="status" className="health-banner warn">
        <span>服务草稿已保存</span>
        {!!draft.nodeIds?.length && <Button type="primary" onClick={() => setPublish(true)}>立即发布 →</Button>}
      </div>}
      {(tab === 'overview' || tab === 'routes') && <ServiceWorkspace section={tab} openRoutes={() => open('routes')}
        site={site} nodes={nodes} groups={groups} certificates={certs} plan={plan} resource={deployment}
        edit={() => open('edit')} manage={() => open('deploy')} access={() => setAccess(true)}
        issue={certificateAction} issueLabel={attached && certificateBusy(attached) ? '查看签发进度' : attached ? '重新申请' : '申请证书'}
        switchCertificate={() => setSwitchCert(true)} inspectCert={setCertFocus} inspectNode={inspectNode} />}
      {tab === 'edit' && <>
        <ErrorBox error={editor.error} />
        {editor.loading && !editor.data && <p className="hint">正在读取完整配置…</p>}
        {editor.data && <SiteForm initial={editor.data} nodes={allNodes} upstreams={groups} certs={certificates} policies={policies}
          embedded close={() => open('overview')} saved={(record, published) => {
            setDraft(published ? undefined : record)
            refresh()
            open(published ? 'deploy' : 'overview')
          }} />}
      </>}
      {tab === 'deploy' && <ServiceDeployments embedded site={site} nodes={nodes} resource={deployment} saved={refresh} close={close} />}
    </Sheet>
    {publish && draft && <PublishDialog nodes={nodes} preselected={draft.nodeIds || []} close={() => setPublish(false)}
      saved={() => { setDraft(undefined); refresh(); open('deploy') }} />}
    {access && <ServiceIPAccess site={site} close={() => setAccess(false)} saved={(published) => {
      refresh()
      if (published) open('deploy')
    }} />}
    {issue && <ServiceCertificate site={site} nodes={nodes} previous={attached} close={() => setIssue(false)}
      issued={(id) => { setIssue(false); setCertFocus(id); refresh() }} />}
    {renew && <ReissueCertificate cert={renew} close={() => setRenewId('')}
      submitted={() => { setRenewId(''); setCertFocus(renew.id); refresh() }} />}
    {switchCert && <CertificateSwitch sites={[site]} close={() => setSwitchCert(false)} saved={(published) => {
      setSwitchCert(false); refresh(); if (published) open('deploy')
    }} />}
    {inspected && <CertSheet key={inspected.id} cert={inspected} sites={sites} nodes={nodes} close={() => setCertFocus('')} saved={refresh} />}
  </>
}
