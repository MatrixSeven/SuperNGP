import { useState } from 'react'
import { Button, Message } from '@arco-design/web-react'
import { IconPlus } from '@arco-design/web-react/icon'
import { ident, request, useResource } from './api'
import {
  Chip,
  ErrorBox,
  Field,
  FormDialog,
  Grid,
  Heading,
  LinkButton,
  Panel,
  Refresh,
  Segments,
} from './ui'
import { blankSite, blankUpstream } from './models'
import type { Cert, NodeRow, Site, Upstream } from './models'
import { NodeChecks, NodeSheet, PublishDialog, Revisions } from './node-ui'

import UpstreamForm, { algorithms, nodeName, scopeLabel, usable } from './upstream-editor'
import { RouteEditor } from './route-editor'
import { ServiceCertificate } from './acme-form'
import ServiceDeployments from './ServiceDeployments'

function SiteForm({
  initial,
  nodes,
  upstreams,
  certs,
  close,
  saved,
}: {
  initial: Site
  nodes: NodeRow[]
  upstreams: Upstream[]
  certs: Cert[]
  close: () => void
  saved: () => void
}) {
  const [site, setSite] = useState(() => ({ ...initial, maxBodyMiB: initial.maxBodyMiB || 1 })),
    [domains, setDomains] = useState(initial.domains.join('\n'))
  function field<K extends keyof Site>(key: K, v: Site[K]) {
    setSite((p) => ({ ...p, [key]: v }))
  }
  const targets = site.nodeIds || []
  const needs = [
    ...(site.http2 ? ['http2'] : []),
    ...(site.ipv6 ? ['ipv6'] : []),
    ...((site.maxBodyMiB ?? 1) > 1 ? ['site-body-size'] : []),
    ...(site.routes.some((r) => r.type === 'static') ? ['static'] : []),
    ...(site.routes.some((r) => r.sse) ? ['sse'] : []),
  ]
  const missing = nodes.filter(
    (n) => targets.includes(n.id) && needs.some((key) => !n.capabilities?.includes(key)),
  )
  return (
    <FormDialog
      wide
      title={site.id ? '编辑服务' : '新建服务'}
      close={close}
      ok="保存配置"
      submit={async () => {
        const payload = {
          ...site,
          domains: domains
            .trim()
            .split(/[\s,，]+/)
            .filter(Boolean),
        }
        if (!payload.domains.length || !site.routes.length) throw Error('请至少添加一个域名和一条路由')
        for (const r of site.routes) {
          if (r.upstreamId && !upstreams.some((u) => u.id === r.upstreamId && usable(u, targets)))
            throw Error(r.path + ' 的上游组未覆盖所选 Worker')
          if (r.type === 'static' && !r.path.endsWith('/')) throw Error('静态目录路径前缀应以 / 结尾')
        }
        await request(
          '/services' + (site.id ? '/' + ident(site.id) : ''),
          site.id ? 'PUT' : 'POST',
          payload,
        )
        saved()
        close()
        Message.success('服务配置已保存')
      }}
    >
      <div className="form-grid">
        <Field label="服务名称">
          <input required value={site.name} onChange={(e) => field('name', e.target.value)} />
        </Field>
        <Field label="绑定域名" hint="多个域名用空格、逗号或换行分开">
          <textarea
            required
            rows={2}
            value={domains}
            onChange={(e) => setDomains(e.target.value)}
            placeholder="app.example.com"
          />
        </Field>
      </div>
      <div className="form-grid">
        <Field label="HTTP 监听端口">
          <input
            type="number"
            required
            min={0}
            max={65535}
            value={site.httpPort}
            onChange={(e) => field('httpPort', Number(e.target.value))}
          />
        </Field>
        <Field label="HTTPS 监听端口" hint="0 表示关闭该监听">
          <input
            type="number"
            min={0}
            max={65535}
            required
            value={site.httpsPort}
            onChange={(e) =>
              setSite({
                ...site,
                httpsPort: Number(e.target.value),
                http2: Number(e.target.value) > 0 && site.http2,
              })
            }
          />
        </Field>
      </div>
      <div className="form-grid">
        <Field label="请求体上限（MiB）" hint="默认 1 MiB，最大 1024 MiB，超限返回 HTTP 413。">
          <input
            required
            type="number"
            min={1}
            max={1024}
            value={site.maxBodyMiB || ''}
            onChange={(e) => field('maxBodyMiB', Number(e.target.value))}
          />
        </Field>
        <Field label="入口地址族">
          <select
            value={site.ipv6 ? 'dual' : 'v4'}
            onChange={(e) => field('ipv6', e.target.value === 'dual')}
          >
            <option value="v4">IPv4</option>
            <option value="dual">IPv4 + IPv6</option>
          </select>
        </Field>
      </div>
      <Field label="TLS 证书">
        <select
          value={site.certificateId || ''}
          required={site.httpsPort > 0}
          onChange={(e) =>
            setSite({ ...site, certificateId: e.target.value, http2: !!e.target.value && site.http2 })
          }
        >
          <option value="">选择证书</option>
          {certs.map((c) => (
            <option key={c.id} value={c.id}>
              {c.name}
            </option>
          ))}
        </select>
      </Field>
      <div className="checks">
        <label className="check">
          <input
            type="checkbox"
            checked={site.enabled}
            onChange={(e) => field('enabled', e.target.checked)}
          />
          启用服务
        </label>
        <label className="check">
          <input
            type="checkbox"
            checked={site.redirectHttps}
            onChange={(e) => field('redirectHttps', e.target.checked)}
          />
          HTTP 跳转 HTTPS
        </label>
      </div>
      <div className="stack">
        <label className="check">
          <input
            type="checkbox"
            disabled={!site.httpsPort || !site.certificateId}
            checked={!!site.http2}
            onChange={(e) => field('http2', e.target.checked)}
          />
          启用入站 HTTP/2
        </label>
        <small className="hint">配置 HTTPS 端口和证书后，可允许客户端通过 TLS ALPN 协商 HTTP/2。</small>
      </div>
      <h3>目标 Worker（可多选）</h3>
      <NodeChecks nodes={nodes} value={site.nodeIds || []} change={(v) => field('nodeIds', v)} />
      <div className="panel-head slim">
        <h3>路由</h3>
        <Button
          onClick={() =>
            field('routes', [
              ...site.routes,
              { path: '/', target: '', webSocket: false, timeoutSeconds: 60 },
            ])
          }
        >
          添加路由
        </Button>
      </div>
      {missing.length > 0 && (
        <p className="note">
          {missing
            .map(
              (n) =>
                n.name +
                '（缺少 ' +
                needs.filter((key) => !n.capabilities?.includes(key)).join('、') +
                '）',
            )
            .join('；')}
          。可先保存草稿，发布前请升级或接入支持这些功能的 Worker。
        </p>
      )}
      {site.routes.map((r, i) => (
        <RouteEditor
          key={i}
          route={r}
          targetIds={targets}
          nodes={nodes}
          upstreams={upstreams}
          change={(v) =>
            field(
              'routes',
              site.routes.map((old, j) => (j === i ? v : old)),
            )
          }
          remove={
            site.routes.length > 1
              ? () =>
                  field(
                    'routes',
                    site.routes.filter((_, j) => j !== i),
                  )
              : undefined
          }
        />
      ))}
    </FormDialog>
  )
}
export default function Services() {
  const [tab, setTab] = useState<'sites' | 'upstreams' | 'publish'>('sites'),
    [site, setSite] = useState<Site>(),
    [issue, setIssue] = useState<Site>(),
    [deployed, setDeployed] = useState(''),
    [workerFilter, setWorkerFilter] = useState(''),
    [group, setGroup] = useState<Upstream>(),
    [publish, setPublish] = useState(false),
    [search, setSearch] = useState(''),
    [focus, setFocus] = useState(''),
    [del, setDel] = useState<{ path: string; name: string }>()
  const { data, error, loading, reload } = useResource(
    async (s) => {
      const [sites, groups, nodes, certs] = await Promise.all([
        request<Site[]>('/services', 'GET', undefined, s),
        request<Upstream[]>('/upstreams', 'GET', undefined, s),
        request<NodeRow[]>('/nodes', 'GET', undefined, s),
        request<Cert[]>('/certificates', 'GET', undefined, s),
      ])
      return { sites, groups, nodes, certs }
    },
    [],
    12000,
  )
  const nodes = (data?.nodes || []).filter((n) => n.status !== 'retired'),
    services = data?.sites || [],
    upstreams = data?.groups || [],
    focused = nodes.find((n) => n.id === focus),
    selectedService = services.find((s) => s.id === deployed)
  return (
    <>
      <Heading title="服务与路由" description="管理 HTTP 代理、静态目录、证书和服务使用的上游组。">
        <Refresh click={reload} loading={loading} />
        <Button onClick={() => setPublish(true)}>批量发布</Button>
        {tab !== 'publish' && (
          <Button
            type="primary"
            icon={<IconPlus />}
            onClick={() => (tab === 'sites' ? setSite(blankSite()) : setGroup(blankUpstream()))}
          >
            {tab === 'sites' ? '新建服务' : '新建上游组'}
          </Button>
        )}
      </Heading>
      <ErrorBox error={error} />
      <div className="tabs-line">
        <Segments
          value={tab}
          onChange={setTab}
          items={[
            ['sites', '服务清单'],
            ['upstreams', '上游组'],
            ['publish', '配置发布'],
          ]}
        />
      </div>
      {tab !== 'publish' && (
        <div className="toolbar">
          <label>
            Worker{' '}
            <select
              aria-label="筛选 Worker"
              value={workerFilter}
              onChange={(e) => setWorkerFilter(e.target.value)}
            >
              <option value="">全部 Worker</option>
              {nodes.map((n) => (
                <option key={n.id} value={n.id}>
                  {n.name}
                </option>
              ))}
            </select>
          </label>
        </div>
      )}
      {tab === 'sites' ? (
        <Panel
          title="服务清单"
          tools={
            <input
              className="compact-select"
              aria-label="搜索服务"
              placeholder="搜索服务或域名"
              value={search}
              onChange={(e) => setSearch(e.target.value)}
            />
          }
          flush
        >
          <Grid
            rows={services.filter(
              (s) =>
                (!workerFilter || s.nodeIds?.includes(workerFilter)) &&
                [s.name, ...s.domains].join(' ').toLowerCase().includes(search.toLowerCase()),
            )}
            empty="暂无匹配的服务"
            rowKey={(s) => s.id}
            columns={[
              {
                title: '服务 / 域名',
                cell: (s) => (
                  <>
                    <LinkButton onClick={() => setSite(s)}>{s.name}</LinkButton>
                    <small className="subline">{s.domains.join('、')}</small>
                  </>
                ),
              },
              {
                title: '草稿状态',
                cell: (s) => (
                  <Chip tone={s.enabled ? 'good' : 'neutral'}>{s.enabled ? '启用' : '停用'}</Chip>
                ),
              },
              {
                title: '监听端口',
                cell: (s) =>
                  [
                    s.httpPort ? 'HTTP ' + s.httpPort : '',
                    s.ipv6 ? '双栈' : '',
                    s.httpsPort ? 'HTTPS ' + s.httpsPort + (s.http2 ? ' · HTTP/2' : '') : '',
                  ]
                    .filter(Boolean)
                    .join(' · '),
              },
              {
                title: '路由',
                cell: (s) =>
                  s.routes
                    .map(
                      (r) =>
                        r.path +
                        (r.type === 'static'
                          ? ' · 静态目录'
                          : r.sse
                            ? ' · SSE'
                            : r.webSocket
                              ? ' · WebSocket'
                              : ''),
                    )
                    .join('、'),
              },
              {
                title: '证书',
                cell: (s) => {
                  const attached = data?.certs.find((c) => c.id === s.certificateId),
                    plan = data?.certs.filter((c) => c.siteId === s.id).at(-1)
                  return (
                    <>
                      {attached?.name || '未绑定'}
                      {plan && (
                        <a className="subline link-button" href={'#certificates?id=' + ident(plan.id)}>
                          {plan.status === 'cancelled'
                            ? '自动申请已取消'
                            : plan.status === 'failed'
                              ? '签发失败 · 查看与重试'
                              : plan.autoPublish === 'failed'
                                ? '自动发布失败 · 查看'
                                : plan.autoPublish === 'published'
                                  ? '查看已签发证书'
                                  : '查看自动申请进度'}
                        </a>
                      )}
                    </>
                  )
                },
              },
              {
                title: '目标 Worker',
                cell: (s) =>
                  nodes
                    .filter((n) => s.nodeIds?.includes(n.id))
                    .map((n) => n.name)
                    .join('、') || '未分配',
              },
              {
                title: '操作',
                cell: (s) => (
                  <div className="actions">
                    <LinkButton onClick={() => setSite(s)}>编辑</LinkButton>
                    <LinkButton onClick={() => setIssue(s)}>自动申请证书</LinkButton>
                    <LinkButton onClick={() => setDeployed(s.id)}>部署与下线</LinkButton>
                  </div>
                ),
              },
            ]}
          />
        </Panel>
      ) : tab === 'upstreams' ? (
        <Panel title="负载均衡上游" flush>
          <Grid
            rows={upstreams.filter((u) => !workerFilter || usable(u, [workerFilter]))}
            rowKey={(u) => u.id}
            empty="暂无上游组"
            columns={[
              {
                title: '上游组',
                cell: (u) => <LinkButton onClick={() => setGroup(u)}>{u.name}</LinkButton>,
              },
              { title: '适用 Worker', cell: (u) => scopeLabel(u, nodes) },
              { title: '算法', cell: (u) => algorithms[u.algorithm] || u.algorithm },
              { title: '协议', cell: (u) => u.scheme || 'http' },
              {
                title: '后端地址',
                cell: (u) => (
                  <>
                    {(u.servers || []).map((s) => s.address).join('、') || '按节点配置'}
                    {Object.entries(u.nodeServers || {}).map(([id, rows]) => (
                      <small key={id} className="subline">
                        {nodeName(nodes, id)} · {rows.map((s) => s.address).join('、')}
                      </small>
                    ))}
                  </>
                ),
              },
              {
                title: '操作',
                cell: (u) => (
                  <div className="actions">
                    <LinkButton onClick={() => setGroup(u)}>编辑</LinkButton>
                    <LinkButton
                      onClick={() => setDel({ path: '/upstreams/' + ident(u.id), name: u.name })}
                    >
                      删除
                    </LinkButton>
                  </div>
                ),
              },
            ]}
          />
        </Panel>
      ) : (
        <Panel title="逐节点发布状态" flush>
          <Grid
            rows={nodes}
            rowKey={(n) => n.id}
            columns={[
              { title: '目标 Worker', cell: (n) => n.name },
              { title: '目标 / 已生效版本', cell: (n) => <Revisions node={n} /> },
              {
                title: '操作',
                cell: (n) => <LinkButton onClick={() => setFocus(n.id)}>预览、发布与回退</LinkButton>,
              },
            ]}
          />
        </Panel>
      )}
      {selectedService && (
        <ServiceDeployments
          site={selectedService}
          nodes={nodes}
          close={() => setDeployed('')}
          saved={reload}
        />
      )}
      {site && (
        <SiteForm
          initial={site}
          nodes={nodes}
          upstreams={upstreams}
          certs={data?.certs || []}
          close={() => setSite(undefined)}
          saved={reload}
        />
      )}
      {group && (
        <UpstreamForm initial={group} nodes={nodes} close={() => setGroup(undefined)} saved={reload} />
      )}
      {issue && (
        <ServiceCertificate
          site={issue}
          nodes={nodes}
          close={() => setIssue(undefined)}
          saved={reload}
        />
      )}
      {publish && (
        <PublishDialog nodes={nodes} preselected={[]} close={() => setPublish(false)} saved={reload} />
      )}
      {focused && (
        <NodeSheet node={focused} sites={services} saved={reload} close={() => setFocus('')} />
      )}
      {del && (
        <FormDialog
          title="删除配置"
          close={() => setDel(undefined)}
          ok="删除"
          submit={async () => {
            await request(del.path, 'DELETE')
            setDel(undefined)
            reload()
          }}
        >
          <p>确认删除「{del.name}」？</p>
        </FormDialog>
      )}
    </>
  )
}
