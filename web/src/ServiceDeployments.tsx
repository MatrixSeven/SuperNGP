import { useState } from 'react'
import { Button, Message } from '@arco-design/web-react'
import { ident, request, useResource } from './api'
import type { Site } from './models'
import { Chip, Details, DiffView, ErrorBox, FormDialog, Grid, LinkButton, Panel, Refresh, Sheet } from './ui'
import { routeURL } from './router'
import { rev, stateNames } from './node-ui'
import { deploymentState } from './service-health'
import { publicationAction, type PublicationPlan } from './Publishing'

export interface Deployment {
  nodeId: string
  nodeName: string
  nodeStatus: string
  assigned: boolean
  status: string
  desiredRevision: number
  appliedRevision: number
  attemptedRevision: number
  applyError?: string
  desiredPresent: boolean
  appliedPresent: boolean
  unconfirmed: boolean
  draftMatchesDesired: boolean
  draftMatchesApplied: boolean
  draftError?: string
  desiredSite?: Site
  appliedSite?: Site
}
type DomainState = Pick<Site, 'domains' | 'disabledDomains' | 'enabled'>
export type DeploymentSummary = Omit<Deployment, 'desiredSite' | 'appliedSite'> & {
  desiredSite?: DomainState
  appliedSite?: DomainState
}
interface ServiceState {
  serviceId: string
  enabled: boolean
  canDelete: boolean
  blockers?: string[]
  deployments: Deployment[]
}
export const serviceDeploymentNames: Record<string, string> = {
  draft: '草稿待发布',
  queued: '等待生效',
  applied: '已生效',
  removal_pending: '等待下线回报',
  'not-active': '未部署',
}
export function useServiceDeployments(id: string, interval = 5000, full = false) {
  const resource = useResource(
    (signal) => id
      ? request<ServiceState>('/services/' + ident(id) + '/deployments' + (full ? '' : '?view=summary'), 'GET', undefined, signal)
      : Promise.resolve(undefined),
    [id, full],
    id ? interval : 0,
  )
  return { ...resource, data: resource.data?.serviceId === id ? resource.data : undefined }
}
export function useDeploymentSummaries(ids: string[]) {
  const scope = [...new Set(ids)].sort().join(',')
  return useResource(async (signal) => {
    const rows = scope ? await request<{ serviceId: string; deployments: DeploymentSummary[] }[]>(
      '/services/deployments?' + new URLSearchParams({ ids: scope }), 'GET', undefined, signal,
    ) : []
    return new Map(rows.map((row) => [row.serviceId, row.deployments]))
  }, [scope], scope ? 30000 : 0)
}
export function relevantDeployments(rows?: Deployment[]) {
  return (rows || []).filter((r) => r.assigned || r.desiredPresent || r.appliedPresent || r.unconfirmed)
}
function revisionText(version: number, present: boolean) {
  if (!version) return '无版本'
  return rev(version) + (present ? ' · 含此服务' : ' · 无此服务')
}
function Config({ title, site }: { title: string; site?: Site }) {
  return (
    <section className="form-block">
      <h3>{title}</h3>
      {site ? (
        <Details
          items={[
            ['域名', site.domains.join('、')],
            [
              '监听',
              [
                site.httpPort ? 'HTTP ' + site.httpPort : '',
                site.httpsPort ? 'HTTPS ' + site.httpsPort : '',
              ]
                .filter(Boolean)
                .join(' · ') || '—',
            ],
            [
              '路由',
              site.routes
                ?.map(
                  (r) =>
                    r.path +
                    ' → ' +
                    (r.type === 'static'
                      ? r.staticPath || '静态目录'
                      : r.target || '上游 ' + r.upstreamId),
                )
                .join('、'),
            ],
            ['证书 ID', site.certificateId || '—'],
          ]}
        />
      ) : (
        <p className="hint">该版本未包含此服务</p>
      )}
    </section>
  )
}
function ServiceConfigDiff({ site, deployment, revision }: { site: string; deployment: Deployment; revision?: string }) {
  const preview = useResource((signal) => request<{ config: string; desiredConfig?: string; appliedConfig?: string }>(
    '/services/' + ident(site) + '/preview?node=' + ident(deployment.nodeId), 'GET', undefined, signal),
  [site, deployment.nodeId, deployment.desiredRevision, deployment.appliedRevision, revision])
  const revisions = useResource((signal) => request<{ revision: number; createdAt: string; status: string }[]>(
    '/nodes/' + ident(deployment.nodeId) + '/revisions', 'GET', undefined, signal),
  [deployment.nodeId, deployment.desiredRevision, deployment.appliedRevision])
  return <>
    <ErrorBox error={preview.error || revisions.error} />
    {preview.loading && <p className="hint">正在读取服务配置预览…</p>}
    {preview.data && (preview.data.desiredConfig !== undefined
      ? <DiffView before={preview.data.desiredConfig} after={preview.data.config} />
      : <pre>{preview.data.config}</pre>)}
    <section className="form-block">
      <h3>机器配置历史</h3>
      <Grid rows={revisions.data} rowKey={(row) => String(row.revision)} loading={revisions.loading} columns={[
        { title: '版本', cell: (row) => rev(row.revision) },
        { title: '时间', cell: (row) => new Date(row.createdAt).toLocaleString() },
        { title: '状态', cell: (row) => <Chip tone={row.status === 'failed' ? 'bad' : row.status === 'applied' ? 'good' : 'neutral'}>
          {({ failed: '失败', applied: '已生效', pending: '待生效', historical: '历史版本' } as Record<string, string>)[row.status] || row.status}
        </Chip> },
      ]} />
      <a className="link-button" href={routeURL('nodes/detail', { id: deployment.nodeId, tab: 'history', from: location.hash })}>打开机器历史和回退</a>
    </section>
  </>
}

export default function ServiceDeployments({
  site,
  close,
  saved,
  resource,
  embedded,
  publication,
  publish,
}: {
  site: Site
  close: () => void
  saved: () => void
  resource: ReturnType<typeof useServiceDeployments>
  embedded?: boolean
  publication: PublicationPlan[]
  publish: (ids?: string[]) => void
}) {
  const path = '/services/' + ident(site.id)
  const { data, error, loading, reload } = resource
  const [action, setAction] = useState<'unpublish' | 'delete'>(),
    [expanded, setExpanded] = useState('')
  const rows = relevantDeployments(data?.deployments)
  const selected = rows.find((r) => r.nodeId === expanded)
  const unpublishAvailable =
    !!data &&
    (data.enabled ||
      rows.some(
        (r) =>
          r.desiredPresent ||
          ((r.appliedPresent || r.unconfirmed) &&
            r.applyError &&
            r.attemptedRevision === r.desiredRevision),
      ))
  const refresh = () => {
    saved()
    reload()
  }
  const content = (
    <>
      <Panel title="已保存的草稿">
        <Details
          items={[
            ['配置状态', data ? (data.enabled ? '已启用' : '已停用') : '—'],
            [
              '分配的机器',
              data
                ? rows
                    .filter((r) => r.assigned)
                    .map((r) => r.nodeName)
                    .join('、') || '未分配'
                : '—',
            ],
            ['域名', site.domains.join('、')],
          ]}
        />
      </Panel>
      <Panel
        title="逐机器部署"
        tools={
          <>
            <Refresh click={refresh} loading={loading} />
            {publication.length > 0 && <Button type="primary" onClick={() => publish()}>查看待发布项</Button>}
          </>
        }
        flush
      >
        <ErrorBox error={error} />
        <Grid
          rows={rows}
          loading={loading}
          rowKey={(r) => r.nodeId}
          empty={loading ? '正在读取部署状态' : '暂无分配或运行此服务的节点'}
          columns={[
            {
              title: '机器',
              cell: (r) => (
                <>
                  <a className="link-button" href={routeURL('nodes/detail', { id: r.nodeId, from: location.hash })}>{r.nodeName}</a>
                  <small className="subline">
                    {stateNames[r.nodeStatus] || r.nodeStatus} · {r.assigned ? '已分配' : '未分配'}
                  </small>
                </>
              ),
            },
            {
              title: '发布目标',
              cell: (r) => (
                <>
                  {revisionText(r.desiredRevision, r.desiredPresent)}
                  {!r.draftMatchesDesired && (
                    <small className="subline">与当前草稿有差异</small>
                  )}
                </>
              ),
            },
            {
              title: '最近生效回报',
              cell: (r) => (
                <>
                  {revisionText(r.appliedRevision, r.appliedPresent)}
                  {r.unconfirmed && <small className="subline">实际状态待确认</small>}
                </>
              ),
            },
            {
              title: '部署状态',
              cell: (r) => {
                const state = deploymentState(r)
                return <><Chip tone={state.tone}>{state.label}</Chip>
                  {state.failure && <small className="subline danger-text">{state.failure}</small>}
                </>
              },
            },
            {
              title: '操作',
              cell: (r) => {
                const machine = publication.find((plan) => plan.nodeId === r.nodeId)
                return <div className="row-actions">
                  <LinkButton onClick={() => setExpanded(r.nodeId)}>对比配置</LinkButton>
                  {machine && <Button size="mini" onClick={() => publish([r.nodeId])}>{publicationAction(machine)}</Button>}
                </div>
              },
            },
          ]}
        />
      </Panel>
      {selected && (
        <Panel
          title={selected.nodeName + ' · 配置内容'}
          tools={<LinkButton onClick={() => setExpanded('')}>收起</LinkButton>}
        >
          <div className="stack">
            <ServiceConfigDiff site={site.id} deployment={selected} revision={publication.find((row) => row.nodeId === selected.nodeId)?.token} />
            <Config title="当前草稿" site={selected.assigned && site.enabled ? site : undefined} />
            <Config title={'发布目标 ' + rev(selected.desiredRevision)} site={selected.desiredSite} />
            <Config
              title={'最近生效回报 ' + rev(selected.appliedRevision)}
              site={selected.appliedSite}
            />
          </div>
        </Panel>
      )}
      <Panel title="下线与删除">
        <div className="stack">
          <p className="hint">
            下线会停用服务并向已发布机器下发移除配置。Master 收到移除回报后，可删除草稿。
          </p>
          {!!data?.blockers?.length && (
            <div className="note">
              <strong>删除前还需处理</strong>
              <ul>
                {data.blockers.map((b) => (
                  <li key={b}>{b}</li>
                ))}
              </ul>
            </div>
          )}
          <div className="actions">
            <Button status="danger" disabled={!unpublishAvailable || !!error} onClick={() => setAction('unpublish')}>
              {data?.enabled ? '下线服务' : '下发移除配置'}
            </Button>
            <Button
              status="danger"
              disabled={!data?.canDelete || !!error}
              onClick={() => setAction('delete')}
            >
              删除服务
            </Button>
          </div>
        </div>
      </Panel>
      {action === 'unpublish' && (
        <FormDialog
          title={'下线 ' + site.name}
          ok="停用并下发移除"
          danger
          close={() => setAction(undefined)}
          submit={async () => {
            const result = await request<{ revisions: Record<string, number> }>(
              path + '/unpublish',
              'POST',
              {},
            )
            setAction(undefined)
            refresh()
            Message.success(
              Object.keys(result.revisions || {}).length
                ? '已创建移除版本，请核对各机器的生效状态'
                : '服务草稿已停用',
            )
          }}
        >
          <p>从所有包含此服务的目标配置中移除「{site.name}」。机器应用新版本后将停止承接此服务。</p>
        </FormDialog>
      )}
      {action === 'delete' && (
        <FormDialog
          title="删除服务草稿"
          ok="确认删除"
          danger
          close={() => setAction(undefined)}
          submit={async () => {
            await request(path, 'DELETE')
            saved()
            close()
          }}
        >
          <p>确认删除「{site.name}」？Master 会再次核对节点目标配置、实际回报和其他引用。</p>
        </FormDialog>
      )}
    </>
  )
  return embedded ? content : <Sheet title={site.name + ' · 部署与下线'} close={close}>{content}</Sheet>
}
