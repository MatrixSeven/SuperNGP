import { useState } from 'react'
import { Button, Message } from '@arco-design/web-react'
import { IconPlus } from '@arco-design/web-react/icon'
import { ident, request } from './api'
import { Field, FormDialog, LinkButton, Segments } from './ui'
import type { AccessPolicy, Cert, NodeRow, Site, Upstream } from './models'
import { bindingNodes, NodeChecks } from './node-ui'
import { usable } from './upstream-editor'
import { RouteEditor } from './route-editor'
import { ProtectionEditor } from './Protection'
import { PolicySelect } from './AccessPolicies'

function editorDefaults(site: Site) {
  return { ...site, maxBodyMiB: site.maxBodyMiB || (site.localIngress || site.managedIngress ? 0 : 1) }
}

export default function SiteForm({
  initial: loaded,
  nodes,
  upstreams,
  certs,
  policies,
  close,
  saved,
  embedded, focusProtection,
}: {
  initial: Site
  nodes: NodeRow[]
  upstreams: Upstream[]
  certs: Cert[]
  policies: AccessPolicy[]
  close: () => void
  saved: (site: Site, mode: 'details' | 'draft' | 'review') => void
  focusProtection?: boolean
  embedded?: boolean
}) {
  const [initial, setInitial] = useState(loaded)
  const original = editorDefaults(initial)
  const [site, setSite] = useState(original),
    [domains, setDomains] = useState(initial.domains.join('\n')),
    [domainPatterns, setDomainPatterns] = useState((initial.serverNamePatterns || []).join('\n')),
    [listener, setListener] = useState<'http' | 'https'>(initial.httpsPort ? 'https' : 'http')
  const requestedDomains = domains.trim().split(/[\s,，]+/).filter(Boolean).map((domain) => domain.toLowerCase().replace(/\.$/, ''))
  function certificateRestriction(cert: Cert) {
    const now = Date.now()
    if (!(Date.parse(cert.expiresAt || '') > now) || Date.parse(cert.issuedAt || '') > now) return '证书不在有效期内'
    if (requestedDomains.some((domain) => !cert.domains.some((pattern) => {
      const name = pattern.toLowerCase()
      return name === domain || !domain.startsWith('*.') && name.startsWith('*.') && domain.substring(domain.indexOf('.') + 1) === name.substring(2)
    }))) return '证书未覆盖全部域名'
    return ''
  }
  function field<K extends keyof Site>(key: K, v: Site[K]) {
    setSite((p) => ({ ...p, [key]: v }))
  }
  const targets = site.nodeIds || []
  const settingsChanged = domains !== initial.domains.join('\n') ||
    domainPatterns !== (initial.serverNamePatterns || []).join('\n') ||
    JSON.stringify({ ...site, name: '' }) !== JSON.stringify({ ...original, name: '' })
  const configChanged = !site.id || settingsChanged
  const changed = settingsChanged || site.name !== original.name
  const canReview = configChanged && !!(targets.length || initial.nodeIds?.length)
  const options = bindingNodes(nodes, [...targets, ...site.routes.flatMap((route) => Object.keys(route.staticPaths || {}))])
  const custom = !!(site.localIngress || site.managedIngress)
  const automaticHTTP = !!(site.managedIngress && site.redirectHttps)
  const hasCustomHTTP = !!site.managedIngress?.http?.trim()
  const needs = [
    ...(site.protection ? ['http-protection'] : []),
    ...(site.localIngress ? ['local-ingress-profile'] : []),
    ...(site.managedIngress ? ['managed-ingress'] : []),
    ...(domainPatterns.trim() || site.defaultHttps ? ['server-name-routing'] : []),
    ...(site.http2 ? ['http2'] : []),
    ...(site.disabledDomains?.length ? ['domain-state'] : []),
    ...(site.ipAccess && site.ipAccess.mode !== 'off' ? ['site-ip-access'] : []),
    ...(site.ipAccess?.sourceHeader ? ['site-ip-realip'] : []),
    ...(site.routes.some((route) => route.match === 'exact' || route.proxyHost) ? ['route-tuning'] : []),
    ...(site.routes.some((route) => route.originTls || upstreams.some((u) => u.id === route.upstreamId && u.originTls)) ? ['origin-tls'] : []),
    ...(site.routes.some((route) => upstreams.some((upstream) => upstream.id === route.upstreamId && !!upstream.keepalive)) ? ['upstream-keepalive'] : []),
    ...(site.accessPolicyId || site.routes.some((route) => route.accessPolicyId) ? ['access-control'] : []),
    ...(site.httpPort && (site.httpIpv6 ?? site.ipv6) || site.httpsPort && site.ipv6 ? ['ipv6'] : []),
    ...(site.httpPort && site.httpIpv6 !== undefined && site.httpIpv6 !== !!site.ipv6 ? ['http-listener-ipv6'] : []),
    ...(site.hsts ||
    site.maxBodyMiB === -1 ||
    (!custom && site.redirectHttps && site.redirectHttpsStatus === 301) ||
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
    site.hsts ||
    site.http2 ||
    (site.maxBodyMiB && site.maxBodyMiB !== 1)
  )
  async function save(reviewPublication: boolean) {
    const path = '/services' + (site.id ? '/' + ident(site.id) : '')
    const payload = configChanged ? configPayload() : { ...initial, name: site.name }
    const result = await request<Site>(path, site.id ? 'PUT' : 'POST', payload)
    setInitial(result)
    setSite(editorDefaults(result))
    setDomains(result.domains.join('\n'))
    setDomainPatterns((result.serverNamePatterns || []).join('\n'))
    Message.success(configChanged ? '配置已保存' : '服务资料已保存')
    saved(result, reviewPublication ? 'review' : configChanged ? 'draft' : 'details')
  }
  function configPayload() {
    const payload = {
      ...site,
      routes: site.routes.map((route) => route.staticPaths ? {
        ...route, staticPaths: Object.fromEntries(Object.entries(route.staticPaths).filter(([, path]) => path.trim())),
      } : route),
      domains: domains
        .trim()
        .split(/[\s,，]+/)
        .filter(Boolean),
      serverNamePatterns: custom ? domainPatterns.split('\n').map((pattern) => pattern.trim()).filter(Boolean) : [],
    }
    const maintenance = payload.protection?.maintenance
    if (maintenance?.except) payload.protection = { ...payload.protection, maintenance: {
      ...maintenance, except: maintenance.except.map(p => p.trim()).filter(Boolean),
    } }
    if (!payload.domains.length || !site.routes.length && !custom) throw Error('请至少添加一个域名和一条路由')
    if (site.managedIngress && (
      site.httpPort > 0 && !automaticHTTP && !hasCustomHTTP ||
      site.httpsPort > 0 && !site.managedIngress.https?.trim()
    )) throw Error('请填写已启用的监听对应的 Nginx 配置')
    for (const r of site.routes) {
      if (r.upstreamId && !upstreams.some((u) => u.id === r.upstreamId && usable(u, targets)))
        throw Error(r.path + ' 的上游组未覆盖所选机器')
      if (r.type === 'static' && !r.path.endsWith('/')) throw Error('静态目录路径前缀应以 / 结尾')
    }
    const certificate = certs.find((cert) => cert.id === payload.certificateId)
    if (payload.httpsPort && certificate) {
      const restriction = certificateRestriction(certificate)
      if (restriction) throw Error(restriction)
    }
    return payload
  }
  return (
    <FormDialog
      drawer
      embedded={embedded}
      title={site.id ? '编辑服务' : '新建服务'}
      close={close}
      ok={canReview ? '保存并立即发布' : configChanged ? '保存草稿' : '保存'}
      changed={changed}
      reset={() => {
        setSite(original)
        setDomains(initial.domains.join('\n'))
        setDomainPatterns((initial.serverNamePatterns || []).join('\n'))
        setListener(initial.httpsPort ? 'https' : 'http')
      }}
      submit={() => save(canReview)}
      secondarySubmit={canReview ? () => save(false) : undefined}
      secondaryOK="保存草稿"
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
          <h3>2. 目标机器（可多选）</h3>
          <small className="hint">已选 {targets.length} 台</small>
        </div>
        <NodeChecks nodes={options} needs={site.enabled ? needs : []} value={targets} change={(v) => field('nodeIds', v)} />
      </section>

      <section className="form-section">
        <div className="form-section-head">
          <h3>3. 路由规则</h3>
          {!custom && <div className="actions"><Button size="small" onClick={() => setSite({
            ...site, hsts: false, redirectHttps: false, maxBodyMiB: 0,
            managedIngress: {
              http: '', https: '',
            },
          })}>使用自定义配置</Button><Button
            size="small"
            icon={<IconPlus />}
            onClick={() =>
              field('routes', [...site.routes, { path: '/', target: '', webSocket: false, timeoutSeconds: 60 }])
            }
          >
            添加路由
          </Button></div>}
        </div>
        {!custom && (site.ipAccess && site.ipAccess.mode !== 'off' ? (
          <p className="hint">此站点启用了独立 IP 规则。关闭后可改用共享站点策略，单条路径仍可选择覆盖策略。</p>
        ) : <PolicySelect value={site.accessPolicyId} policies={policies} onChange={(id) => field('accessPolicyId', id || undefined)} />)}
        {site.enabled && missing.length > 0 && (
          <p className="note">
            {missing
              .map(
                (n) =>
                  n.name + '（缺少 ' + needs.filter((key) => !n.capabilities?.includes(key)).join('、') + '）',
              )
              .join('；')}
            。可先保存草稿，发布前请升级或接入支持这些功能的机器。
          </p>
        )}
        {site.localIngress && <p className="note">
          路由由目标机器上的 {site.localIngress} 配置管理。这里可更新域名、端口和证书。
        </p>}
        {site.managedIngress && <div className="form-block stack">
          <Field label="正则域名" hint="每行一个以 ~ 开头的 Nginx 域名表达式，按从上到下匹配。证书覆盖范围仍由绑定域名决定。">
            <textarea rows={2} spellCheck={false} value={domainPatterns} onChange={(e) => setDomainPatterns(e.target.value)} />
          </Field>
          <div className="actions">
            {!!site.httpPort && <label className="check"><input type="checkbox" checked={!!site.defaultHttp}
              onChange={(e) => field('defaultHttp', e.target.checked)} />HTTP 默认站</label>}
            {!!site.httpsPort && <label className="check"><input type="checkbox" checked={!!site.defaultHttps}
              onChange={(e) => field('defaultHttps', e.target.checked)} />HTTPS 默认站</label>}
          </div>
          <div className="actions">
            <Segments value={listener} onChange={setListener} items={[['http', 'HTTP 配置'], ['https', 'HTTPS 配置']]} />
            {!initial.managedIngress && <LinkButton onClick={() => {
              setDomainPatterns('')
              setSite({ ...site, managedIngress: undefined, hsts: initial.hsts, redirectHttps: initial.redirectHttps,
                defaultHttp: false, defaultHttps: false, maxBodyMiB: initial.maxBodyMiB || 1 })
            }}>返回常规路由</LinkButton>}
          </div>
          {automaticHTTP && listener === 'http' ? <p className="hint">HTTP 跳转由下方的监听设置生成。</p> : <Field
            label={listener === 'https' ? 'HTTPS 自定义 Nginx 配置' : 'HTTP 自定义 Nginx 配置'}
            hint="编辑 server 内部指令。location 配置路径，proxy_set_header 配置代理请求头，client_max_body_size 配置上传上限。">
            <textarea className="nginx-config-field" rows={18} spellCheck={false}
              value={site.managedIngress[listener] || ''}
              onChange={(e) => field('managedIngress', { ...site.managedIngress, [listener]: e.target.value })} />
          </Field>}
          <p className="hint">域名、监听和证书在服务表单中配置。发布后由机器检查配置，再热加载。</p>
        </div>}
        {!custom && site.routes.map((r, i) => (
          <RouteEditor
            key={i}
            route={r}
            savedSiteId={!configChanged ? site.id : undefined}
            routeIndex={i}
            targetIds={targets}
            nodes={options}
            upstreams={upstreams}
            policies={policies}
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
              onChange={(e) => {
                const httpPort = Number(e.target.value)
                setSite({ ...site, httpPort, redirectHttps: httpPort > 0 && site.redirectHttps, defaultHttp: httpPort > 0 && site.defaultHttp })
              }}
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
                  redirectHttps: Number(e.target.value) > 0 && site.redirectHttps,
                  http2: Number(e.target.value) > 0 && site.http2,
                  hsts: Number(e.target.value) > 0 && site.hsts,
                })
              }
            />
          </Field>
          <Field label="默认地址族">
            <select value={site.ipv6 ? 'dual' : 'v4'} onChange={(e) => field('ipv6', e.target.value === 'dual')}>
              <option value="v4">仅 IPv4</option>
              <option value="dual">IPv4 + IPv6 双栈</option>
            </select>
          </Field>
          {!!site.httpPort && <Field label="HTTP 地址族" hint="保留旧站 HTTP 和 HTTPS 各自的监听范围。">
            <select value={site.httpIpv6 === undefined ? 'inherit' : site.httpIpv6 ? 'dual' : 'v4'}
              onChange={(e) => field('httpIpv6', e.target.value === 'inherit' ? undefined : e.target.value === 'dual')}>
              <option value="inherit">跟随默认地址族</option>
              <option value="v4">仅 IPv4</option>
              <option value="dual">IPv4 + IPv6 双栈</option>
            </select>
          </Field>}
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
            {certs.map((cert) => {
              const restriction = certificateRestriction(cert)
              return <option key={cert.id} value={cert.id} disabled={!!restriction}>
                {cert.name}{restriction ? ' · ' + restriction : ''}
              </option>
            })}
          </select>
        </Field>
        {!site.localIngress && <div className="form-block stack">
          <label className="check">
            <input type="checkbox" checked={site.redirectHttps} disabled={!site.httpsPort || hasCustomHTTP}
              onChange={(e) => {
                const redirectHttps = e.target.checked
                const httpPort = redirectHttps ? site.httpPort || 80 : automaticHTTP ? 0 : site.httpPort
                setSite({ ...site, redirectHttps, httpPort, defaultHttp: httpPort > 0 && site.defaultHttp })
              }} />
            HTTP 自动跳转 HTTPS
          </label>
          <small className="hint">{hasCustomHTTP ? '已配置自定义 HTTP 指令。清空 HTTP 配置后可开启自动跳转。'
            : '开启后由同一服务接收 HTTP 请求并保留原路径和查询参数。未设置 HTTP 端口时使用 80。'}</small>
          {site.redirectHttps && <Field label="HTTPS 跳转状态码">
            <select value={site.redirectHttpsStatus || 308} onChange={(e) => field('redirectHttpsStatus', Number(e.target.value))}>
              <option value={308}>308 · 永久重定向，保留请求方法</option>
              <option value={301}>301 · 永久重定向</option>
            </select>
          </Field>}
        </div>}
      </section>

      <ProtectionEditor focus={focusProtection} value={site.protection} change={(p) => field('protection', p)} />
      {!custom && <details className="form-section-collapse" open={hasAdvanced || undefined}>
        <summary>高级 HTTP 与安全策略 <small className="hint">{[site.http2 && 'H2', site.hsts && 'HSTS', site.ipv6 && '双栈'].filter(Boolean).join(' · ')}</small></summary>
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
          </div>
          <div className="checks">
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
        </div>
      </details>}

    </FormDialog>
  )
}
