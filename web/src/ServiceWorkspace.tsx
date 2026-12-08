import { useState } from 'react'
import { Button } from '@arco-design/web-react'
import { IconCodeBlock, IconEdit, IconLink, IconSafe } from '@arco-design/web-react/icon'
import { time } from './api'
import type { Cert, NodeRow, Site, Upstream } from './models'
import { serviceLogsLink } from './log-follow'
import { routeURL } from './router'
import { Chip, ErrorBox, LinkButton, Panel } from './ui'
import { NodeStatus, rev } from './node-ui'
import { relevantDeployments } from './ServiceDeployments'
import type { useServiceDeployments } from './ServiceDeployments'
import { certificateDeploymentNames, useCertificateDeployments } from './CertificateDeployments'
import { deploymentState } from './service-health'
import { publicationAction, type PublicationPlan } from './Publishing'

export function siteListeners(site: Site) {
  return [
    site.httpPort ? 'HTTP ' + site.httpPort : '',
    site.httpsPort ? 'HTTPS ' + site.httpsPort : '',
    site.http2 && site.httpsPort ? 'HTTP/2' : '',
    site.ipv6 ? 'IPv4 + IPv6' : '',
  ].filter(Boolean).join(' · ')
}

function LiveCertificate({ cert, nodeId, inspect }: { cert: Cert; nodeId: string; inspect: () => void }) {
  const { data, error, loading } = useCertificateDeployments(cert.id, 15000)
  const row = data?.find((item) => item.nodeId === nodeId)
  const matches = !!row?.appliedFingerprint && row.appliedFingerprint === row.targetFingerprint
  const label = row?.state === 'applied' && row.nodeStatus !== 'online'
    ? '最近回报 · 指纹匹配'
    : row ? certificateDeploymentNames[row.state] || row.state : loading ? '正在读取回报' : '暂无回报'
  return (
    <div className="service-certificate">
      <div className="service-certificate-title">
        <LinkButton onClick={inspect}>{cert.name}</LinkButton>
        <Chip tone={row?.state === 'failed' ? 'bad' : matches && row?.nodeStatus === 'online' ? 'good' : 'neutral'}>
          {label}
        </Chip>
      </div>
      <div className="service-facts">
        {matches && <span>签发 {time(cert.issuedAt)}</span>}
        <span>生效证书到期 {time(row?.appliedExpiresAt)}</span>
        {row?.lastCheckAt && <span>最近 TLS 探测 {row.lastCheckOk ? '通过' : '失败'} · {time(row.lastCheckAt)}</span>}
      </div>
      <ErrorBox error={error || row?.error} />
    </div>
  )
}

export default function ServiceWorkspace({
  section, openRoutes, site, nodes, groups, certificates, plan, edit, manage, access, issue, issueLabel, switchCertificate, inspectCert, inspectNode, resource, publication, publish,
}: {
  section: 'overview' | 'routes'
  openRoutes: () => void
  site: Site
  nodes: NodeRow[]
  groups: Upstream[]
  certificates: Map<string, Cert>
  plan?: Cert
  edit: () => void
  manage: () => void
  access: () => void
  issue?: () => void
  issueLabel: string
  switchCertificate: () => void
  inspectCert: (id: string) => void
  inspectNode: (id: string) => void
  resource: ReturnType<typeof useServiceDeployments>
  publication: PublicationPlan[]
  publish: (ids?: string[]) => void
}) {
  const { data, error, loading } = resource
  const [view, setView] = useState('')
  const deployments = relevantDeployments(data?.deployments)
  const applied = deployments.filter((r) => r.appliedSite)
  const defaultNode = applied.find((row) => row.nodeStatus === 'online') || applied[0]
  const selected = view === 'draft' ? undefined : applied.find((row) => row.nodeId === view) || defaultNode
  const shown = selected?.appliedSite || site
  const cert = certificates.get(shown.certificateId || '')
  const onlineTarget = deployments.find((row) => row.appliedPresent && row.nodeStatus === 'online')
  const logNode = (selected?.nodeStatus === 'online' ? selected.nodeId : onlineTarget?.nodeId)
    || nodes.find((node) => node.status === 'online' && site.nodeIds?.includes(node.id))?.id

  return (
    <div id="service-workspace-detail" className="service-detail">
      {section === 'overview' && <>
      <section className="panel service-identity">
        <div className="service-identity-title">
          <div>
            <div className="service-title-line">
              <h2>{site.name}</h2>
              <Chip tone={site.enabled ? 'good' : 'neutral'}>{site.enabled ? '草稿已启用' : '草稿已停用'}</Chip>
            </div>
            <p className="service-domains">{site.domains.join(' · ')}</p>
          </div>
          <div className="actions">
            {logNode && <a className="link-button" href={serviceLogsLink(site.id, logNode)}><IconCodeBlock /> 访问日志</a>}
            <Button icon={<IconEdit />} type="primary" onClick={edit}>编辑服务</Button>
          </div>
        </div>
        <div className="service-identity-bar">
          <span><IconLink /> {siteListeners(site) || '未设置监听'}</span>
          <Button type="text" onClick={access}>IP 访问控制</Button>
        </div>
      </section>

      <Panel title="机器生效回报" tools={<>
        {publication.length > 0 && <Button type="primary" onClick={() => publish()}>查看待发布项</Button>}
        <Button onClick={manage}>部署与下线</Button>
      </>} flush>
        <ErrorBox error={error} />
        {deployments.length ? (
          <ul className="service-worker-list">
            {deployments.map((row) => {
              const node = nodes.find((n) => n.id === row.nodeId)
              const state = deploymentState(row)
              const machine = publication.find((plan) => plan.nodeId === row.nodeId)
              return (
                <li key={row.nodeId}>
                  <div>
                    <div className="service-worker-name">
                      <LinkButton onClick={() => inspectNode(row.nodeId)}>{row.nodeName}</LinkButton>
                      {node && <NodeStatus node={node} />}
                    </div>
                    <small>
                      {row.desiredPresent ? '目标 ' + rev(row.desiredRevision) : '目标未包含此服务'}
                      {' · '}
                      {row.appliedPresent ? '最近生效 ' + rev(row.appliedRevision) : row.unconfirmed ? '实际状态待确认' : '暂无生效回报'}
                    </small>
                    {state.failure && <small className="danger-text">{state.failure}</small>}
                  </div>
                  <div className="service-worker-actions">
                    <Chip tone={state.tone}>{state.label}</Chip>
                    {machine && <LinkButton onClick={() => publish([row.nodeId])}>{publicationAction(machine)}</LinkButton>}
                    {row.appliedPresent && (
                      <button type="button" className="link-button" aria-pressed={selected?.nodeId === row.nodeId} onClick={() => { setView(row.nodeId); openRoutes() }}>查看生效配置</button>
                    )}
                  </div>
                </li>
              )
            })}
          </ul>
        ) : <p className="workspace-empty">{loading ? '正在读取部署回报…' : error ? '部署回报暂不可用' : '尚无分配或运行此服务的机器'}</p>}
      </Panel>
      </>}

      {section === 'routes' && <Panel title="路由与证书" tools={
        <select className="compact-select" aria-label="配置版本视图" value={selected?.nodeId || 'draft'} onChange={(e) => setView(e.target.value)}>
          <option value="draft">当前草稿</option>
          {applied.map((row) => <option key={row.nodeId} value={row.nodeId}>{row.nodeName} · 生效 {rev(row.appliedRevision)}</option>)}
        </select>
      }>
        <div className="service-routes">
          <header><h3>路由</h3><span>{siteListeners(shown) || '未设置监听'}</span></header>
          {shown.routes.length ? (
            <ul>
              {shown.routes.map((route, index) => {
                const upstream = groups.find((item) => item.id === route.upstreamId)
                const backend = route.type === 'static'
                  ? (selected && route.staticPaths?.[selected.nodeId]) || route.staticPath || '由机器指定目录'
                  : route.upstreamId
                    ? upstream?.name || route.upstreamId
                    : route.target || '尚未配置上游'
                return (
                  <li key={route.path + ':' + index}>
                    <div><code>{route.path}</code><span>{route.match === 'exact' ? '精确' : '前缀'}</span></div>
                    <div><span>{route.type === 'static' ? '静态目录' : route.upstreamId ? '上游组' : '反向代理'}</span> <b>{upstream ? <a href={routeURL('services', { tab: 'upstreams', q: upstream.name })}>{backend}</a> : backend}</b></div>
                    <div className="service-route-flags">
                      {route.sse && <Chip tone="blue">SSE</Chip>}
                      {route.webSocket && <Chip tone="blue">WebSocket</Chip>}
                    </div>
                  </li>
                )
              })}
            </ul>
          ) : <p className="workspace-empty">此配置没有路由</p>}
        </div>
        <div className="service-tls">
          <header>
            <h3><IconSafe /> {selected ? '生效证书' : '草稿关联证书'}</h3>
            <div className="actions">
              {site.httpsPort > 0 && <Button onClick={switchCertificate}>切换证书</Button>}
              {issue && <Button type="outline" onClick={issue}>{issueLabel}</Button>}
            </div>
          </header>
          {cert && selected ? (
            <LiveCertificate key={cert.id + ':' + selected.nodeId} cert={cert} nodeId={selected.nodeId} inspect={() => inspectCert(cert.id)} />
          ) : cert ? (
            <div className="service-certificate">
              <LinkButton onClick={() => inspectCert(cert.id)}>{cert.name}</LinkButton>
              <div className="service-facts"><span>签发 {time(cert.issuedAt)}</span><span>到期 {time(cert.expiresAt)}</span></div>
            </div>
          ) : <p className="workspace-empty">{shown.httpsPort ? '无可显示的关联证书' : '此配置未启用 HTTPS'}</p>}
          {plan && (plan.autoPublish === 'pending' || plan.autoPublish === 'failed') && (
            <LinkButton onClick={() => inspectCert(plan.id)}>
              {plan.status === 'failed' ? '签发失败 · 查看与重试' : plan.autoPublish === 'failed' ? '自动发布失败 · 查看' : '查看签发与自动发布进度'}
            </LinkButton>
          )}
        </div>
      </Panel>}
    </div>
  )
}
