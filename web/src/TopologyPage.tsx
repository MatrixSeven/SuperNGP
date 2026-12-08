import { useEffect, useState } from 'react'
import { Button, Message } from '@arco-design/web-react'
import { IconFullscreen, IconFullscreenExit } from '@arco-design/web-react/icon'
import { message, request, useResource } from './api'
import type { AccessPolicy, Cert, HostReport, NodeRow, Site, Upstream } from './models'
import { NodeSheet } from './NodeSheet'
import { PublishDialog, usePublication } from './Publishing'
import ServiceDetail from './ServiceDetail'
import Topology from './Topology'
import { ErrorBox, Heading, Refresh } from './ui'
import { useHashRoute } from './router'

export default function TopologyPage() {
  const { params, setParams } = useHashRoute()
  const [fullscreen, setFullscreen] = useState(false)
  const [publish, setPublish] = useState<{ title: string; nodeIds: string[]; siteId: string }>()
  const inventory = useResource(async (signal) => {
    const [sites, upstreams, certs] = await Promise.all([
      request<Site[]>('/services?view=summary', 'GET', undefined, signal),
      request<Upstream[]>('/upstreams', 'GET', undefined, signal),
      request<Cert[]>('/certificates', 'GET', undefined, signal),
    ])
    return { sites, upstreams, certs }
  }, [])
  const nodes = useResource((signal) => request<NodeRow[]>('/nodes?view=summary', 'GET', undefined, signal), [], 20000)
  const reports = useResource((signal) => request<HostReport[]>('/reports?range=1h&group=host', 'GET', undefined, signal), [], 30000)
  const site = inventory.data?.sites.find((item) => item.id === params.get('site'))
  const publication = usePublication(!!site)
  const policies = useResource((signal) => site && params.get('serviceTab') === 'edit'
    ? request<AccessPolicy[]>('/access-policies', 'GET', undefined, signal) : Promise.resolve(undefined),
    [site?.id, params.get('serviceTab')])
  const node = nodes.data?.find((item) => item.id === params.get('focus'))
  const reload = () => { inventory.reload(); nodes.reload(); reports.reload(); publication.reload() }
  useEffect(() => {
    const onChange = () => setFullscreen(document.fullscreenElement === document.documentElement)
    document.addEventListener('fullscreenchange', onChange)
    return () => document.removeEventListener('fullscreenchange', onChange)
  }, [])
  async function toggleFullscreen() {
    try {
      if (document.fullscreenElement) await document.exitFullscreen()
      else await document.documentElement.requestFullscreen()
    } catch (error) { Message.warning(message(error)) }
  }
  return <div className="topology-page">
    <Heading title="流量拓扑">
      <a className="link-button" href="#overview">返回运行总览</a>
      <Refresh click={reload} loading={inventory.loading || nodes.loading} />
      <Button icon={fullscreen ? <IconFullscreenExit /> : <IconFullscreen />} onClick={() => void toggleFullscreen()}>
        {fullscreen ? '退出全屏' : '浏览器全屏'}
      </Button>
    </Heading>
    <ErrorBox error={inventory.error || nodes.error || reports.error || policies.error || publication.error} />
    <Topology sites={inventory.data?.sites || []} upstreams={inventory.data?.upstreams || []}
      certs={inventory.data?.certs || []} nodes={nodes.data?.filter((item) => item.status !== 'retired') || []}
      reports={reports.data || []} ready={!!inventory.data && !!nodes.data}
      inspectNode={(id) => setParams({ focus: id, nodeTab: undefined })}
      inspectService={(id) => setParams({ site: id, serviceTab: undefined })} />
    {site && inventory.data && <ServiceDetail key={site.id} site={site} sites={inventory.data.sites} nodes={nodes.data || []}
      groups={inventory.data.upstreams} certificates={inventory.data.certs} policies={policies.data || []} saved={reload}
      publication={publication.error ? [] : publication.data || []}
      publish={(site, nodeIds) => setPublish({ title: site.name + ' · 机器配置', nodeIds, siteId: site.id })}
      inspectNode={(id) => setParams({ focus: id, nodeTab: undefined })}
      close={() => setParams({ site: undefined, serviceTab: undefined })} />}
    {node && <NodeSheet key={node.id} node={node} sites={inventory.data?.sites || []} saved={reload}
      close={() => setParams({ focus: undefined, nodeTab: undefined })} />}
    {publish && <PublishDialog {...publish} close={() => setPublish(undefined)} saved={reload} />}
  </div>
}
