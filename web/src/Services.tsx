import { useEffect, useState } from 'react'
import { Button, Message } from '@arco-design/web-react'
import { IconPlus } from '@arco-design/web-react/icon'
import { ident, request, useResource } from './api'
import { Chip, ErrorBox, Field, FormDialog, Grid, Heading, LinkButton, Panel, Refresh, Segments } from './ui'
import { blankSite } from './models'
import type { Cert, NodeRow, Site, Upstream } from './models'
import { NodeChecks, NodeSheet, PublishDialog, Revisions } from './node-ui'
import { usable } from './upstream-editor'
import { RouteEditor } from './route-editor'
import { canReissue, certificateBusy, ReissueCertificate, ServiceCertificate } from './acme-form'
import { CertSheet } from './Certificates'
import ServiceDeployments, { useServiceDeployments } from './ServiceDeployments'
import ServiceWorkspace from './ServiceWorkspace'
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
    [selection, setSelection] = useState(() => new URLSearchParams(location.hash.split('?')[1]).get('site') || ''),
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
      setUpstreamFilter(qs.get('upstream') || '')
      setSearch(qs.get('q') || '')
      setSelection(qs.get('site') || '')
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
  const current = visibleServices.find((s) => s.id === selection) || visibleServices[0]
  const attached = certById.get(current?.certificateId || '')
  const plan = plans.get(current?.id || '')
  const deployment = useServiceDeployments(selectedService?.id || (tab === 'sites' ? current?.id : undefined) || '', 8000)
  const refresh = () => {
    reload()
    deployment.reload()
  }

  function selectService(id: string) {
    setSelection(id)
    const query = new URLSearchParams(location.hash.split('?')[1])
    query.delete('tab')
    query.set('site', id)
    history.replaceState(null, '', '#services?' + query)
  }

  function openCertificateAction() {
    if (!current) return
    if (attached && certificateBusy(attached)) setCertFocus(attached.id)
    else if (attached && canReissue(attached)) setRenewId(attached.id)
    else setIssue(current)
  }

  return (
    <>
      <Heading title="服务与路由">
        {tab !== 'upstreams' && <Refresh click={refresh} loading={loading} />}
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
        <div className="service-workbench">
          <aside className="panel service-list" aria-label="服务清单">
            <header className="service-list-header">
              <h2>服务清单 <span>{visibleServices.length} / {services.length}</span></h2>
              <input
                type="search"
                aria-label="搜索服务"
                placeholder="搜索服务名或域名"
                value={search}
                onChange={(e) => setSearch(e.target.value)}
              />
              <div className="service-list-filters">
                <select aria-label="服务状态筛选" value={siteFilter} onChange={(e) => setSiteFilter(e.target.value as SiteFilter)}>
                  <option value="all">全部状态 ({counts.all})</option>
                  <option value="enabled">已启用 ({counts.enabled})</option>
                  <option value="disabled">已停用 ({counts.disabled})</option>
                  <option value="unassigned">未分配 ({counts.unassigned})</option>
                </select>
                <select aria-label="筛选 Worker" value={workerFilter} onChange={(e) => setWorkerFilter(e.target.value)}>
                  <option value="">全部 Worker</option>
                  {nodes.map((n) => <option key={n.id} value={n.id}>{n.name}</option>)}
                </select>
              </div>
              {upstreamFilter && (
                <LinkButton onClick={() => {
                  setUpstreamFilter('')
                  const query = new URLSearchParams(location.hash.split('?')[1])
                  query.delete('upstream')
                  history.replaceState(null, '', '#services' + (query.size ? '?' + query : ''))
                }}>
                  引用 {filteredGroup?.name || '上游组'} · 清除
                </LinkButton>
              )}
            </header>
            {visibleServices.length > 0 && (
              <>
                <div className="service-list-items">
                  {visibleServices.map((item) => (
                    <button key={item.id} type="button" aria-pressed={current?.id === item.id} onClick={() => selectService(item.id)}>
                      <span><strong>{item.name}</strong><small>{item.domains.join(' · ')}</small></span>
                      <span className={'service-marker ' + (!item.enabled ? 'inactive' : !item.nodeIds?.length ? 'unassigned' : 'enabled')} aria-label={!item.enabled ? '已停用' : !item.nodeIds?.length ? '未分配' : '已启用'} />
                    </button>
                  ))}
                </div>
                <select className="service-list-mobile" aria-label="选择服务" value={current?.id || ''} onChange={(e) => selectService(e.target.value)}>
                  {visibleServices.map((item) => <option key={item.id} value={item.id}>{item.name}</option>)}
                </select>
              </>
            )}
          </aside>
          {current ? (
            <ServiceWorkspace
              key={current.id}
              site={current}
              nodes={nodes}
              groups={upstreams}
              certificates={certById}
              plan={plan}
              edit={() => setSite(current)}
              manage={() => setDeployed(current.id)}
              access={() => setAccess(current)}
              issue={plan?.autoPublish === 'pending' ? undefined : openCertificateAction}
              issueLabel={attached && certificateBusy(attached) ? '查看签发进度' : attached ? '重新申请' : '申请证书'}
              inspectCert={setCertFocus}
              inspectNode={setFocus}
              resource={deployment}
            />
          ) : (
            <section className="panel workspace-empty service-empty">
              <h2>{!data && loading ? '正在读取服务…' : error && !data ? '服务清单暂不可用' : services.length ? '没有匹配的服务' : '暂无受管服务'}</h2>
              {data && !services.length && <Button type="primary" onClick={() => setSite(blankSite())}>新建服务</Button>}
            </section>
          )}
        </div>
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
          resource={deployment}
        />
      )}
      {access && (
        <ServiceIPAccess site={access} close={() => setAccess(undefined)} saved={(published) => {
          refresh()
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
          saved={refresh}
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
        <PublishDialog nodes={nodes} preselected={[]} close={() => setPublish(false)} saved={refresh} />
      )}
      {focused && <NodeSheet node={focused} sites={services} saved={reload} close={() => setFocus('')} />}
    </>
  )
}
