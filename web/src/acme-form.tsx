import { useState } from 'react'
import { Message } from '@arco-design/web-react'
import { ident, request, useResource } from './api'
import { providers } from './Dns'
import type { Domain } from './Dns'
import type { Cert, NodeRow, Site } from './models'
import { ErrorBox, Field, FormDialog } from './ui'

interface AcmeOptions {
  email: string
  challenge: string
  domainId?: string
  staging: boolean
}

export const defaultAcme = (): AcmeOptions => ({
  email: '',
  challenge: 'http-01',
  staging: true,
})

export const defaultAcmeEmail = (domains: string[]) =>
  domains[0] ? 'admin@' + domains[0].replace(/^\*\./, '') : ''

export const certificateBusy = (cert: Cert) =>
  ['queued', 'pending', 'issuing', 'renewing'].includes(cert.status) ||
  (cert.status === 'issued' && cert.autoPublish === 'pending')

export const canReissue = (cert: Cert) =>
  ['http-01', 'dns-01'].includes(cert.challenge) && cert.status !== 'cancelled'

export function ReissueCertificate({
  cert,
  close,
  submitted,
}: {
  cert: Cert
  close: () => void
  submitted: () => void
}) {
  return (
    <FormDialog
      title="重新签发证书"
      close={close}
      ok="确认重新签发"
      disabled={certificateBusy(cert)}
      submit={async () => {
        await request('/certificates/' + ident(cert.id) + '/renew', 'POST', {})
        Message.success('已提交签发，签发成功后会同步至使用此证书的 Worker')
        submitted()
      }}
    >
      <div className="cert-request-site">
        <strong>{cert.name}</strong>
        <span>{cert.domains.join('、')}</span>
      </div>
      <p>
        沿用 {cert.challenge.toUpperCase()} · {cert.staging ? 'Staging' : 'Production'} · {cert.email}
      </p>
      <p className="hint">签发成功后，所有使用这张证书的 Worker 会校验配置并热重载 Nginx。离线节点重连后同步。</p>
    </FormDialog>
  )
}

export function AcmeFields({
  value,
  change,
  domains,
  workerNames,
  productionOnly = false,
}: {
  value: AcmeOptions
  change: (v: AcmeOptions) => void
  domains: Domain[]
  workerNames?: string[]
  productionOnly?: boolean
}) {
  return (
    <>
      <div className="form-grid">
        <Field label="联系邮箱">
          <input
            required
            type="email"
            autoComplete="email"
            value={value.email}
            placeholder="admin@example.com"
            onChange={(e) => change({ ...value, email: e.target.value })}
          />
        </Field>
        <Field label="验证方式">
          <select
            value={value.challenge}
            onChange={(e) => change({ ...value, challenge: e.target.value, domainId: undefined })}
          >
            <option value="http-01">HTTP-01 · Worker 验证</option>
            <option value="dns-01">DNS-01 · 托管 DNS 验证</option>
          </select>
        </Field>
      </div>
      {value.challenge === 'dns-01' ? (
        <Field label="托管 DNS" hint="泛域名证书使用 DNS-01。可在 DNS 托管页管理账号。">
          <select
            required
            value={value.domainId || ''}
            onChange={(e) => change({ ...value, domainId: e.target.value })}
          >
            <option value="">选择托管域名</option>
            {domains.map((d) => (
              <option key={d.id} value={d.id}>
                {d.name} · {providers[d.provider]}
              </option>
            ))}
          </select>
        </Field>
      ) : (
        <div className="cert-ingress">
          <b>验证入口</b>
          <span>
            {workerNames?.length
              ? workerNames.join('、') + ' · TCP 80'
              : '按域名使用服务绑定的 Worker · TCP 80'}
          </span>
        </div>
      )}
      {!productionOnly && (
        <Field label="签发环境">
          <select
            value={value.staging ? 'staging' : 'production'}
            onChange={(e) => change({ ...value, staging: e.target.value === 'staging' })}
          >
            <option value="staging">Staging · 测试证书</option>
            <option value="production">Production · 公信证书</option>
          </select>
        </Field>
      )}
    </>
  )
}

export function ServiceCertificate({
  site,
  nodes,
  previous,
  close,
  issued,
}: {
  site: Site
  nodes: NodeRow[]
  previous?: Cert
  close: () => void
  issued: (id: string) => void
}) {
  const [acme, setAcme] = useState(() => ({
    ...defaultAcme(),
    email: previous?.email || defaultAcmeEmail(site.domains),
    challenge: site.domains.some((d) => d.startsWith('*.')) ? 'dns-01' : 'http-01',
    staging: false,
  }))
  const [port, setPort] = useState(site.httpsPort || 443)
  const [http2, setH2] = useState(!!site.http2)
  const [redirect, setRedirect] = useState(site.redirectHttps)
  const dns = useResource((signal) => request<Domain[]>('/domains', 'GET', undefined, signal), [])
  const targets = nodes.filter((n) => site.nodeIds?.includes(n.id))
  const eligible = site.enabled && !!targets.length
  return (
    <FormDialog
      title={previous ? '为服务重新申请 HTTPS 证书' : '为服务申请 HTTPS 证书'}
      close={close}
      ok="申请并自动部署"
      disabled={!eligible}
      submit={async () => {
        const cert = await request<Cert>('/services/' + ident(site.id) + '/issue-certificate', 'POST', {
          ...acme,
          httpsPort: port,
          http2,
          redirectHttps: redirect,
        })
        Message.success('已提交签发，正在跟踪生效进度')
        issued(cert.id)
      }}
    >
      <div className="cert-request-site">
        <strong>{site.name}</strong>
        <span>{site.domains.join('、')}</span>
      </div>
      {!eligible && <ErrorBox error="请在服务配置中启用服务并分配 Worker" />}
      {acme.challenge === 'dns-01' && <ErrorBox error={dns.error} />}
      <AcmeFields
        value={acme}
        change={setAcme}
        domains={dns.data || []}
        workerNames={targets.map((n) => n.name)}
        productionOnly
      />
      <p className="hint">
        {previous
          ? '当前使用导入的 PEM。新证书签发成功后才会替换此服务的证书绑定。'
          : '签发正式证书后自动绑定服务，Worker 校验、热重载并回报生效结果。'}
      </p>
      <details className="cert-options">
        <summary>HTTPS 设置 · 端口 {port}</summary>
        <div className="stack">
          <Field label="HTTPS 监听端口">
            <input
              type="number"
              min={1}
              max={65535}
              required
              value={port}
              onChange={(e) => setPort(Number(e.target.value))}
            />
          </Field>
          <div className="checks">
            <label className="check">
              <input type="checkbox" checked={http2} onChange={(e) => setH2(e.target.checked)} />
              启用 HTTP/2
            </label>
            <label className="check">
              <input
                type="checkbox"
                disabled={!site.httpPort}
                checked={redirect}
                onChange={(e) => setRedirect(e.target.checked)}
              />
              HTTP 跳转 HTTPS
            </label>
          </div>
        </div>
      </details>
    </FormDialog>
  )
}
