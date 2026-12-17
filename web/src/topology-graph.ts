import type { Cert, NodeRow, Route, Site, Upstream } from './models'
import { backendsFor, algorithms, usable } from './upstream-editor'
import { certificateHealth, routeFlags } from './service-health'

export type Flow = 'idle' | 'good' | 'warn' | 'bad'
export const flowRank: Record<Flow, number> = { idle: 0, good: 1, warn: 2, bad: 3 }
export type Ingress = { site: Site; worker: NodeRow; flow: Flow; traffic: number }
export type Target = { id: string; kind: 'group' | 'direct' | 'static'; name: string; description: string }
export type Egress = { worker: NodeRow; target: Target; owners: Map<string, { flow: Flow; traffic: number }> }

function targetFor(route: Route, worker: string, groups: Map<string, Upstream>): Target | undefined {
  if (route.type === 'static') {
    const directory = route.staticPaths?.[worker] || route.staticPath
    return {
      id: 'static:' + (directory || 'route:' + route.path),
      kind: 'static', name: '本地静态目录', description: directory || route.path,
    }
  }
  if (route.upstreamId) {
    const group = groups.get(route.upstreamId)
    return {
      id: 'group:' + route.upstreamId, kind: 'group',
      name: group?.name || '上游组不可用',
      description: group ? (algorithms[group.algorithm] || group.algorithm) + ' · ' + backendsFor(group, worker).length + ' 后端' : route.upstreamId,
    }
  }
  if (route.target) return {
    id: 'direct:' + route.target, kind: 'direct', name: route.target,
    description: routeFlags(route).join(' · ') || '直连',
  }
}

export function topologyBranches(
  sites: Site[], nodes: NodeRow[], upstreams: Upstream[], certificates: Map<string, Cert>,
) {
  const workers = new Map(nodes.map((node) => [node.id, node]))
  const groups = new Map(upstreams.map((group) => [group.id, group]))
  const branches = []
  for (const site of sites) {
    const cert = certificateHealth(site, certificates.get(site.certificateId || ''))
    const bound = (site.nodeIds || []).flatMap((id) => {
      const node = workers.get(id)
      return node ? [node] : []
    })
    for (const worker of bound.length ? bound : [undefined]) {
      const flow: Flow = !site.enabled || !worker ? 'idle'
        : worker.applyError || worker.status === 'offline' || cert.tone === 'bad' ? 'bad'
        : worker.status !== 'online' || worker.desiredRevision !== worker.appliedRevision || !worker.appliedRevision || cert.tone === 'warn' ? 'warn'
        : 'good'
      const destinations = new Map<string, { target: Target; paths: string[]; flow: Flow; group?: Upstream }>()
      for (const route of site.routes) {
        const target = targetFor(route, worker?.id || '', groups)
        if (!target) continue
        const group = groups.get(route.upstreamId || '')
        const unavailable = worker && flow !== 'idle' && route.upstreamId && (!group || !usable(group, [worker.id]))
        const destination = destinations.get(target.id) || { target, group, paths: [], flow: unavailable ? 'bad' as const : flow }
        destination.paths.push(route.path)
        destinations.set(target.id, destination)
      }
      branches.push({ site, worker, flow, destinations: [...destinations.values()] })
    }
  }
  return branches
}

export function topologyGraph(
  sites: Site[], nodes: NodeRow[], upstreams: Upstream[], certificates: Map<string, Cert>, requests: Map<string, number>,
) {
  const ingresses: Ingress[] = []
  const egresses = new Map<string, Egress>()
  const targets = new Map<string, Target>()
  const targetVariants = new Map<string, Set<string>>()
  const unassignedTargets = new Map<string, Set<string>>()

  for (const { site, worker, flow, destinations } of topologyBranches(sites, nodes, upstreams, certificates)) {
    const traffic = requests.get(site.id) || 0
    if (worker) ingresses.push({ site, worker, flow, traffic })
    for (const { target, flow: targetFlow } of destinations) {
      targets.set(target.id, target)
      const variants = targetVariants.get(target.id) || new Set()
      variants.add(target.description)
      targetVariants.set(target.id, variants)
      if (!worker) {
        const ids = unassignedTargets.get(site.id) || new Set()
        ids.add(target.id)
        unassignedTargets.set(site.id, ids)
        continue
      }
      const key = JSON.stringify([worker.id, target.id])
      const edge = egresses.get(key) || { worker, target, owners: new Map() }
      edge.owners.set(site.id, { flow: targetFlow, traffic })
      egresses.set(key, edge)
    }
  }

  for (const [id, variants] of targetVariants) {
    const target = targets.get(id)!
    if (variants.size > 1) target.description = [...variants].join(' / ')
  }
  return { ingresses, egresses: [...egresses.values()], targets: [...targets.values()], unassignedTargets }
}
