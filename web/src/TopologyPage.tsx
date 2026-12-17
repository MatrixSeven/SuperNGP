import { useEffect, useRef, useState } from 'react'
import { Button, Message } from '@arco-design/web-react'
import { IconFullscreen, IconFullscreenExit } from '@arco-design/web-react/icon'
import { message, request, useResource } from './api'
import type { Cert, HostReport, NodeRow, Report, Site, Upstream } from './models'
import Topology from './Topology'
import TopologyTree from './TopologyTree'
import { ErrorBox, Heading, Refresh, Segments } from './ui'
import { useHashRoute } from './router'
import './topology.css'

export default function TopologyPage() {
  const { navigate, params, setParams } = useHashRoute()
  const tree = !params.has('mode') && !params.has('root')
  const page = useRef<HTMLDivElement>(null)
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
  const reports = useResource(async (signal) => tree
    ? { services: await request<(Report & { nodeId: string })[]>('/reports?range=1h&group=topology', 'GET', undefined, signal) }
    : { hosts: await request<HostReport[]>('/reports?range=1h&group=host', 'GET', undefined, signal) }, [tree], 30000)
  const machines = nodes.data?.filter((item) => item.status !== 'retired') || []
  const reload = () => { inventory.reload(); nodes.reload(); reports.reload() }
  useEffect(() => {
    const onChange = () => setFullscreen(document.fullscreenElement === page.current)
    document.addEventListener('fullscreenchange', onChange)
    return () => document.removeEventListener('fullscreenchange', onChange)
  }, [])
  async function toggleFullscreen() {
    try {
      if (document.fullscreenElement) await document.exitFullscreen()
      else await page.current?.requestFullscreen()
    } catch (error) { Message.warning(message(error)) }
  }
  return <div ref={page} className={'topology-page' + (tree ? ' tree-page' : '')}>
    <Heading title="流量拓扑">
      <a className="link-button" href="#overview">返回运行总览</a>
      <Segments value={tree ? 'tree' : 'domains'} items={[['tree', '链路视图'], ['domains', '域名视图']]}
        onChange={(next) => setParams({ mode: next === 'tree' ? undefined : 'focus', root: undefined, q: undefined })} />
      <Refresh click={reload} loading={inventory.loading || nodes.loading} />
      <Button icon={fullscreen ? <IconFullscreenExit /> : <IconFullscreen />} onClick={() => void toggleFullscreen()}>
        {fullscreen ? '退出全屏' : '全屏'}
      </Button>
    </Heading>
    <ErrorBox error={inventory.error || nodes.error || reports.error} />
    {tree ? inventory.data && nodes.data ? <TopologyTree {...inventory.data} nodes={machines}
      reports={reports.data?.services || []} updatedAt={reports.data?.services && reports.updatedAt} />
      : inventory.error || nodes.error ? null : <p className="hint">正在读取链路…</p>
      : <Topology sites={inventory.data?.sites || []} upstreams={inventory.data?.upstreams || []}
      certs={inventory.data?.certs || []} nodes={machines}
      reports={reports.data?.hosts || []} ready={!!inventory.data && !!nodes.data}
      inspectNode={(id) => navigate('nodes/detail', { id, from: location.hash })}
      inspectService={(id) => navigate('services/detail', { id, from: location.hash })} />}
  </div>
}
