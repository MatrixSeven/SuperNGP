import { useEffect, useState } from 'react'
import { Button, Message } from '@arco-design/web-react'
import { IconFullscreen, IconFullscreenExit } from '@arco-design/web-react/icon'
import { message, request, useResource } from './api'
import type { Cert, HostReport, NodeRow, Site, Upstream } from './models'
import Topology from './Topology'
import { ErrorBox, Heading, Refresh } from './ui'
import { useHashRoute } from './router'

export default function TopologyPage() {
  const { navigate } = useHashRoute()
  const [fullscreen, setFullscreen] = useState(false)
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
  const reload = () => { inventory.reload(); nodes.reload(); reports.reload() }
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
    <ErrorBox error={inventory.error || nodes.error || reports.error} />
    <Topology sites={inventory.data?.sites || []} upstreams={inventory.data?.upstreams || []}
      certs={inventory.data?.certs || []} nodes={nodes.data?.filter((item) => item.status !== 'retired') || []}
      reports={reports.data || []} ready={!!inventory.data && !!nodes.data}
      inspectNode={(id) => navigate('nodes/detail', { id, from: location.hash })}
      inspectService={(id) => navigate('services/detail', { id, from: location.hash })} />
  </div>
}
