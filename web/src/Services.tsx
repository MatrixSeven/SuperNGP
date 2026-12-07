import { useEffect, useState } from 'react'
import { Button, Message } from '@arco-design/web-react'
import { IconPlus } from '@arco-design/web-react/icon'
import { ident, request, time, useResource } from './api'
import { Chip, ErrorBox, Field, FormDialog, Grid, Heading, LinkButton, Panel, Refresh, Segments } from './ui'
import { blankSite } from './models'
import type { Cert, NodeRow, Site, Upstream } from './models'
import { NodeChecks, NodeSheet, PublishDialog, Revisions } from './node-ui'
import { usable } from './upstream-editor'
import { RouteEditor } from './route-editor'
import { canReissue, certificateBusy, ReissueCertificate, ServiceCertificate } from './acme-form'
import { CertSheet } from './Certificates'
import ServiceDeployments from './ServiceDeployments'
import { ServiceIPAccess } from './service-ip-access'
import Upstreams from './Upstreams'

type ServiceTab = 'sites' | 'upstreams' | 'access' | 'publish'
type SiteFilter = 'all' | 'enabled' | 'disabled' | 'unassigned'

function resolveServiceTab(): ServiceTab {
  const [route, qs] = location.hash.slice(1).split('?')
  if (route === 'upstreams') return 'upstreams'
  const t = new URLSearchParams(qs).get('tab')
  if (t === 'upstreams' || t === 'access' || t === 'publish') return t
  return 'sites'
}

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
    [domains, setDomains] = useState(initial.domains.join('\n')),
    [publishNow, setPublishNow] = useState(false)
  function field<K extends keyof Site>(key: K, v: Site[K]) {
    setSite((p) => ({ ...p, [key]: v }))
  }
  const targets = site.nodeIds || []
  const needs = [
    ...(site.http2 ? ['http2'] : []),
    ...(site.ipv6 ? ['ipv6'] : []),
    ...(site.hsts ||
    site.maxBodyMiB === -1 ||
    (site.redirectHttps && site.redirectHttpsStatus === 301) ||
    site.routes.some((r) => r.cacheStatic)
      ? ['site-http-policy']
      : []),
    ...((site.maxBodyMiB ?? 1) > 1 ? ['site-body-size'] : []),
    ...(site.routes.some((r) => r.type === 'static') ? ['static'] : []),
    ...(site.routes.some((r) => r.sse) ? ['sse'] : []),
  ]
  const missing = nodes.filter(
    (n) => targets.includes(n.id) && needs.some((key) => !n.capabilities?.includes(key)),
  )
  const hasAdvanced = !!(
    site.ipv6 ||
    site.hsts ||
    site.http2 ||
    site.redirectHttps ||
    (site.maxBodyMiB && site.maxBodyMiB !== 1)
  )
  return (
    <FormDialog
      drawer
      title={site.id ? '编辑服务' : '新建服务'}
      close={close}
      ok={publishNow && targets.length ? '保存并立即发布' : '保存草稿'}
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
        await request('/services' + (site.id ? '/' + ident(site.id) : ''), site.id ? 'PUT' : 'POST', payload)
        if (publishNow && targets.length) {
          await request('/publish', 'POST', { nodeIds: targets })
          Message.success('服务已保存并下发发布版本，请查看节点生效状态')
        } else {
          Message.success('服务草稿已保存（需发布后在 Worker 生效）')
        }
        saved()
        close()
      }}
    >
      <section className="form-section">
        <div className="form-section-head">
          <h3>1. 基础信息与域名</h3>
          <label className="check">
            <input
              type="checkbox"
              checked={site.enabled}
              onChange={(e) => field('enabled', e.target.checked)}
            />
            启用服务
          </label>
        </div>
        <div className="form-grid">
          <Field label="服务名称">
            <input
              required
              placeholder="例如 官网主站"
              value={site.name}
              onChange={(e) => field('name', e.target.value)}
            />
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
      </section>

      <section className="form-section">
        <div className="form-section-head">
          <h3>2. 目标 Worker（可多选）</h3>
          <small className="hint">已选 {targets.length} 台</small>
        </div>
        <NodeChecks nodes={nodes} value={targets} change={(v) => field('nodeIds', v)} />
      </section>

      <section className="form-section">
        <div className="form-section-head">
          <h3>3. 路由规则</h3>
          <Button
            size="small"
            icon={<IconPlus />}
            onClick={() =>
              field('routes', [...site.routes, { path: '/', target: '', webSocket: false, timeoutSeconds: 60 }])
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
                  n.name + '（缺少 ' + needs.filter((key) => !n.capabilities?.includes(key)).join('、') + '）',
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
      </section>

      <section className="form-section">
        <div className="form-section-head">
          <h3>4. 监听端口与 TLS 证书</h3>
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
          <Field label="HTTPS 监听端口" hint="0 表示仅使用 HTTP">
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
                  hsts: Number(e.target.value) > 0 && site.hsts,
                })
              }
            />
          </Field>
        </div>
        <Field
          label="TLS 证书"
          hint="如需自动申请 Let's Encrypt 证书，可先以 HTTP 80 保存服务，再在列表点击「申请证书」一键签发并启用 HTTPS。"
        >
          <select
            value={site.certificateId || ''}
            required={site.httpsPort > 0}
            onChange={(e) =>
              setSite({
                ...site,
                certificateId: e.target.value,
                http2: !!e.target.value && site.http2,
                hsts: !!e.target.value && site.hsts,
              })
            }
          >
            <option value="">不绑定证书</option>
            {certs.map((c) => (
              <option key={c.id} value={c.id}>
                {c.name}
              </option>
            ))}
          </select>
        </Field>
      </section>

      <details className="form-section-collapse" open={hasAdvanced || undefined}>
        <summary>5. 高级 HTTP 与安全策略（请求体上限、IPv6、跳转、HSTS、HTTP/2）</summary>
        <div className="stack">
          <div className="form-grid">
            <div className="stack">
              <Field label="请求体上限（MiB）" hint="默认 1 MiB，超限返回 HTTP 413。">
                <input
                  required
                  type="number"
                  min={1}
                  max={1024}
                  value={site.maxBodyMiB === -1 ? '' : site.maxBodyMiB || ''}
                  disabled={site.maxBodyMiB === -1}
                  placeholder={site.maxBodyMiB === -1 ? '不限大小' : undefined}
                  onChange={(e) => field('maxBodyMiB', Number(e.target.value))}
                />
              </Field>
              <label className="check">
                <input
                  type="checkbox"
                  checked={site.maxBodyMiB === -1}
                  onChange={(e) => field('maxBodyMiB', e.target.checked ? -1 : 1)}
                />
                不限请求体大小
              </label>
            </div>
            <Field label="入口地址族">
              <select
                value={site.ipv6 ? 'dual' : 'v4'}
                onChange={(e) => field('ipv6', e.target.value === 'dual')}
              >
                <option value="v4">仅 IPv4</option>
                <option value="dual">IPv4 + IPv6 双栈</option>
              </select>
            </Field>
          </div>
          <div className="checks">
            <label className="check">
              <input
                type="checkbox"
                checked={site.redirectHttps}
                onChange={(e) => field('redirectHttps', e.target.checked)}
              />
              HTTP 跳转 HTTPS
            </label>
            <label className="check">
              <input
                type="checkbox"
                checked={!!site.hsts}
                disabled={!site.httpsPort || !site.certificateId}
                onChange={(e) => field('hsts', e.target.checked)}
              />
              启用 HSTS（含子域名与 preload）
            </label>
            <label className="check">
              <input
                type="checkbox"
                disabled={!site.httpsPort || !site.certificateId}
                checked={!!site.http2}
                onChange={(e) => field('http2', e.target.checked)}
              />
              启用入站 HTTP/2
            </label>
          </div>
          {site.redirectHttps && (
            <Field label="HTTPS 跳转状态码">
              <select
                value={site.redirectHttpsStatus || 308}
                onChange={(e) => field('redirectHttpsStatus', Number(e.target.value))}
              >
                <option value={308}>308 · 永久重定向，保留请求方法</option>
                <option value={301}>301 · 永久重定向</option>
              </select>
            </Field>
          )}
        </div>
      </details>

      {targets.length > 0 && (
        <section className="form-section">
          <label className="check">
            <input
              type="checkbox"
              checked={publishNow}
              disabled={missing.length > 0}
              onChange={(e) => setPublishNow(e.target.checked)}
            />
            <strong>保存后立即发布到已选的 {targets.length} 台 Worker</strong>
          </label>
          <small className="hint">
            不勾选则仅保存为草稿，稍后可在顶部「批量发布」或「配置发布」页统一校验与下发。
          </small>
        </section>
      )}
    </FormDialog>
  )
}

export default function Services() {
  const [tab, setTab] = useState<ServiceTab>(resolveServiceTab),
    [site, setSite] = useState<Site>(),
    [issue, setIssue] = useState<Site>(),
    [access, setAccess] = useState<Site>(),
    [certFocus, setCertFocus] = useState(''),
    [renewId, setRenewId] = useState(''),
    [deployed, setDeployed] = useState(''),
    [workerFilter, setWorkerFilter] = useState(''),
    [siteFilter, setSiteFilter] = useState<SiteFilter>('all'),
    [upstreamFilter, setUpstreamFilter] = useState(
      () => new URLSearchParams(location.hash.split('?')[1]).get('upstream') || '',
    ),
    [publish, setPublish] = useState(false),
    [search, setSearch] = useState(() => new URLSearchParams(location.hash.split('?')[1]).get('q') || ''),
    [focus, setFocus] = useState('')

  useEffect(() => {
    const sync = () => {
      setTab(resolveServiceTab())
      const qs = new URLSearchParams(location.hash.split('?')[1])
      if (qs.has('upstream')) setUpstreamFilter(qs.get('upstream') || '')
      if (qs.has('q')) setSearch(qs.get('q') || '')
    }
    window.addEventListener('hashchange', sync)
    return () => window.removeEventListener('hashchange', sync)
  }, [])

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
    filteredGroup = upstreams.find((u) => u.id === upstreamFilter),
    focused = nodes.find((n) => n.id === focus),
    selectedService = services.find((s) => s.id === deployed)
  const certificates = data?.certs || []
  const certById = new Map(certificates.map((cert) => [cert.id, cert]))
  const plans = new Map(certificates.filter((cert) => cert.siteId).map((cert) => [cert.siteId, cert]))
  const focusedCert = certById.get(certFocus)
  const renew = certById.get(renewId)

  const failedNodes = nodes.filter((n) => n.applyError)
  const syncingNodes = nodes.filter((n) => !n.applyError && n.desiredRevision !== n.appliedRevision)

  const counts = {
    all: services.length,
    enabled: services.filter((s) => s.enabled).length,
    disabled: services.filter((s) => !s.enabled).length,
    unassigned: services.filter((s) => !s.nodeIds?.length).length,
  }

  const visibleServices = services.filter((s) => {
    if (siteFilter === 'enabled' && !s.enabled) return false
    if (siteFilter === 'disabled' && s.enabled) return false
    if (siteFilter === 'unassigned' && s.nodeIds?.length) return false
    if (workerFilter && !s.nodeIds?.includes(workerFilter)) return false
    if (upstreamFilter && !s.routes.some((r) => r.upstreamId === upstreamFilter)) return false
    if (search.trim()) {
      const q = search.trim().toLowerCase()
      if (![s.name, ...s.domains].join(' ').toLowerCase().includes(q)) return false
    }
    return true
  })

  return (
    <>
      <Heading
        title="服务与路由"
        description="管理反向代理站点、静态目录、上游服务组，并向目标 Worker 预览与发布配置。"
      >
        {tab !== 'upstreams' && <Refresh click={reload} loading={loading} />}
        <Button onClick={() => setPublish(true)}>批量发布</Button>
        {tab === 'sites' && (
          <Button type="primary" icon={<IconPlus />} onClick={() => setSite(blankSite())}>
            新建服务
          </Button>
        )}
      </Heading>
      <ErrorBox error={error} />

      {(failedNodes.length > 0 || syncingNodes.length > 0) && (
        <div className={'health-banner ' + (failedNodes.length ? 'bad' : 'warn')}>
          <span className="health-banner-title">
            <i className="pulse-dot" />
            {failedNodes.length
              ? `${failedNodes.length} 台 Worker 发布失败`
              : `${syncingNodes.length} 台 Worker 正在等待配置生效回报`}
          </span>
          <span>
            {(failedNodes.length ? failedNodes : syncingNodes).map((n) => n.name).join('、')}
          </span>
          <LinkButton onClick={() => setTab('publish')}>前往配置发布 →</LinkButton>
        </div>
      )}

      <div className="tabs-line">
        <Segments
          value={tab}
          onChange={setTab}
          items={[
            ['sites', `服务清单 (${services.length})`],
            ['upstreams', `上游服务 (${upstreams.length})`],
            ['access', 'IP 黑白名单'],
            ['publish', '配置发布'],
          ]}
        />
      </div>

      {tab === 'upstreams' ? (
        <Upstreams embedded />
      ) : tab === 'access' ? (
        <Panel title="Nginx IP 黑白名单" flush>
          <div className="panel-toolbar">
            <span className="hint">选择服务配置 IPv4、IPv6 或 CIDR，保存规则后可立即下发并查看 Worker 回报。</span>
          </div>
          <Grid rows={services} rowKey={(s) => s.id} empty="尚无服务" columns={[
            {
              title: '服务 / 域名',
              cell: (s) => <><b>{s.name}</b><small className="subline">{s.domains.join('、')}</small></>,
            },
            {
              title: '规则草稿',
              cell: (s) => s.ipAccess && s.ipAccess.mode !== 'off' ? (
                <Chip tone={s.ipAccess.mode === 'allow' ? 'good' : 'warn'}>
                  {s.ipAccess.mode === 'allow' ? '白名单' : '黑名单'} · {s.ipAccess.addresses.length} 条
                </Chip>
              ) : <Chip>关闭</Chip>,
            },
            {
              title: '客户端 IP 来源',
              cell: (s) => s.ipAccess?.sourceHeader || 'Nginx 直连 IP',
            },
            {
              title: '操作',
              cell: (s) => (
                <div className="actions">
                  <Button type="primary" size="mini" onClick={() => setAccess(s)}>配置黑白名单</Button>
                  <LinkButton onClick={() => setDeployed(s.id)}>查看发布回报</LinkButton>
                </div>
              ),
            },
          ]} />
        </Panel>
      ) : tab === 'sites' ? (
        <Panel title="服务清单" flush>
          <div className="panel-toolbar">
            <div className="filter-pills" role="group" aria-label="服务状态筛选">
              {(
                [
                  ['all', `全部 ${counts.all}`],
                  ['enabled', `已启用 ${counts.enabled}`],
                  ['disabled', `已停用 ${counts.disabled}`],
                  ['unassigned', `未分配节点 ${counts.unassigned}`],
                ] as const
              ).map(([k, label]) => (
                <button
                  key={k}
                  type="button"
                  className={'pill' + (siteFilter === k ? ' active' : '')}
                  onClick={() => setSiteFilter(k)}
                >
                  {label}
                </button>
              ))}
            </div>
            <div className="actions push-right">
              <select
                className="compact-select"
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
              <input
                type="search"
                className="compact-select"
                aria-label="搜索服务"
                placeholder="搜索服务名或域名"
                value={search}
                onChange={(e) => setSearch(e.target.value)}
              />
              {upstreamFilter && (
                <LinkButton
                  onClick={() => {
                    setUpstreamFilter('')
                    history.replaceState(null, '', '#services')
                  }}
                >
                  引用 {filteredGroup?.name || '上游组'} · 清除
                </LinkButton>
              )}
            </div>
          </div>
          <Grid
            rows={visibleServices}
            empty="暂无匹配的服务"
            rowKey={(s) => s.id}
            columns={[
              {
                title: '服务 / 域名',
                cell: (s) => (
                  <>
                    <LinkButton onClick={() => setSite(s)}>{s.name}</LinkButton>
                    <small className="subline mono">{s.domains.join('、')}</small>
                  </>
                ),
              },
              {
                title: '运行与同步态',
                cell: (s) => {
                  const boundNodes = nodes.filter((n) => s.nodeIds?.includes(n.id))
                  const hasErr = boundNodes.some((n) => n.applyError)
                  const pending = boundNodes.some((n) => !n.applyError && n.desiredRevision !== n.appliedRevision)
                  return (
                    <>
                      <Chip tone={s.enabled ? (hasErr ? 'bad' : pending ? 'warn' : 'good') : 'neutral'}>
                        {!s.enabled ? '已停用' : hasErr ? '节点发布异常' : pending ? '等待生效' : '已启用'}
                      </Chip>
                      {s.enabled && !boundNodes.length && <small className="subline">未分配 Worker</small>}
                    </>
                  )
                },
              },
              {
                title: '监听端口',
                cell: (s) => (
                  <span className="mono">
                    {[
                      s.httpPort ? 'HTTP ' + s.httpPort : '',
                      s.httpsPort ? 'HTTPS ' + s.httpsPort + (s.http2 ? ' · H2' : '') : '',
                      s.ipv6 ? '双栈' : '',
                    ]
                      .filter(Boolean)
                      .join(' · ') || '—'}
                  </span>
                ),
              },
              {
                title: '证书',
                cell: (s) => {
                  const attached = certById.get(s.certificateId || ''),
                    plan = plans.get(s.id)
                  return (
                    <>
                      {attached ? (
                        <>
                          <Chip tone="good">已关联</Chip>{' '}
                          <LinkButton onClick={() => setCertFocus(attached.id)}>{attached.name}</LinkButton>
                          <small className="subline">签发 {time(attached.issuedAt)}</small>
                          <small className="subline">到期 {time(attached.expiresAt)}</small>
                        </>
                      ) : (
                        <Chip tone="neutral">未关联</Chip>
                      )}
                      {plan && plan.id !== attached?.id &&
                        (plan.autoPublish === 'pending' || plan.autoPublish === 'failed') && (
                        <div className="subline">
                          <LinkButton onClick={() => setCertFocus(plan.id)}>
                            {plan.status === 'failed'
                              ? '签发失败 · 重试'
                              : plan.autoPublish === 'failed'
                                ? '自动发布失败 · 查看'
                                : '查看签发进度'}
                          </LinkButton>
                        </div>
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
                    .join('、') || <span className="hint">未分配</span>,
              },
              {
                title: '操作',
                cell: (s) => {
                  const attached = certById.get(s.certificateId || '')
                  const plan = plans.get(s.id)
                  return (
                    <div className="actions">
                      <LinkButton onClick={() => setSite(s)}>编辑</LinkButton>
                      {plan?.autoPublish !== 'pending' && (
                        attached && certificateBusy(attached) ? (
                          <LinkButton onClick={() => setCertFocus(attached.id)}>查看签发进度</LinkButton>
                        ) : (
                          <LinkButton onClick={() => attached && canReissue(attached) ? setRenewId(attached.id) : setIssue(s)}>
                            {attached ? '重新申请' : '申请证书'}
                          </LinkButton>
                        )
                      )}
                      <LinkButton onClick={() => setAccess(s)}>
                        {s.ipAccess?.mode === 'deny' ? 'IP 黑名单' : s.ipAccess?.mode === 'allow' ? 'IP 白名单' : 'IP 访问控制'}
                      </LinkButton>
                      <LinkButton onClick={() => setDeployed(s.id)}>部署与下线</LinkButton>
                    </div>
                  )
                },
              },
            ]}
          />
        </Panel>
      ) : (
        <Panel
          title="逐节点配置发布与同步状态"
          tools={
            <Button type="primary" size="small" onClick={() => setPublish(true)}>
              批量发布草稿
            </Button>
          }
          flush
        >
          <Grid
            rows={nodes}
            rowKey={(n) => n.id}
            empty="尚未接入 Worker 节点"
            columns={[
              {
                title: '目标 Worker',
                cell: (n) => (
                  <>
                    <LinkButton onClick={() => setFocus(n.id)}>{n.name}</LinkButton>
                    <small className="subline mono">{n.hostname || n.address || n.id}</small>
                  </>
                ),
              },
              {
                title: '承载服务数',
                cell: (n) => services.filter((s) => s.enabled && s.nodeIds?.includes(n.id)).length + ' 个',
              },
              { title: '目标 / 已生效版本', cell: (n) => <Revisions node={n} /> },
              {
                title: '操作',
                cell: (n) => <LinkButton onClick={() => setFocus(n.id)}>差异预览、发布与回退</LinkButton>,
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
      {access && (
        <ServiceIPAccess site={access} close={() => setAccess(undefined)} saved={(published) => {
          reload()
          if (published) setDeployed(access.id)
        }} />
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
      {issue && (
        <ServiceCertificate
          site={issue}
          nodes={nodes}
          previous={data?.certs.find((cert) => cert.id === issue.certificateId)}
          close={() => setIssue(undefined)}
          issued={(id) => {
            setIssue(undefined)
            setCertFocus(id)
            reload()
          }}
        />
      )}
      {focusedCert && (
        <CertSheet
          key={focusedCert.id}
          cert={focusedCert}
          sites={services}
          nodes={nodes}
          close={() => setCertFocus('')}
          saved={reload}
        />
      )}
      {renew && (
        <ReissueCertificate
          cert={renew}
          close={() => setRenewId('')}
          submitted={() => {
            setRenewId('')
            setCertFocus(renew.id)
            reload()
          }}
        />
      )}
      {publish && (
        <PublishDialog nodes={nodes} preselected={[]} close={() => setPublish(false)} saved={reload} />
      )}
      {focused && <NodeSheet node={focused} sites={services} saved={reload} close={() => setFocus('')} />}
    </>
  )
}
