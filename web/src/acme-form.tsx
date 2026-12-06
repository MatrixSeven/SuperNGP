import { useState } from 'react'
import { Message } from '@arco-design/web-react'
import { ident, request, useResource } from './api'
import { providers } from './Dns'
import type { Domain } from './Dns'
import type { Site } from './models'
import { ErrorBox, Field, FormDialog } from './ui'

export interface AcmeOptions {
  email: string
  challenge: string
  domainId?: string
  staging: boolean
}
export const defaultAcme = (): AcmeOptions => ({
  email: '',
  challenge: 'dns-01',
  domainId: '',
  staging: true,
})
export function AcmeFields({
  value,
  change,
  domains,
}: {
  value: AcmeOptions
  change: (v: AcmeOptions) => void
  domains: Domain[]
}) {
  return (
    <>
      <Field label="ACME 联系邮箱">
        <input
          required
          type="email"
          autoComplete="off"
          value={value.email}
          onChange={(e) => change({ ...value, email: e.target.value })}
        />
      </Field>
      <Field label="验证方式">
        <select
          value={value.challenge}
          onChange={(e) => change({ ...value, challenge: e.target.value, domainId: undefined })}
        >
          <option value="dns-01">DNS-01 · DNS TXT 验证</option>
          <option value="http-01">HTTP-01 · HTTP 文件验证</option>
        </select>
      </Field>
      {value.challenge === 'dns-01' ? (
        <Field
          label="DNS 托管账号"
          hint="在「证书自动申请与域名 → 托管域名与业务 DNS」维护服务商和凭据。"
        >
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
        <p className="note">域名应指向已接入的 HTTP 服务，公网 80 端口需能接收验证请求。</p>
      )}
      <Field label="签发环境">
        <select
          value={value.staging ? 'staging' : 'production'}
          onChange={(e) => change({ ...value, staging: e.target.value === 'staging' })}
        >
          <option value="staging">Staging · 测试证书</option>
          <option value="production">Production · 公信证书</option>
        </select>
      </Field>
    </>
  )
}
export function ServiceCertificate({
  site,
  close,
  saved,
}: {
  site: Site
  close: () => void
  saved: () => void
}) {
  const [acme, setAcme] = useState(defaultAcme),
    [port, setPort] = useState(site.httpsPort || 443),
    [http2, setH2] = useState(!!site.http2),
    [redirect, setRedirect] = useState(site.redirectHttps)
  const domains = useResource((s) => request<Domain[]>('/domains', 'GET', undefined, s), [])
  const eligible = site.enabled && !!site.nodeIds?.length
  return (
    <FormDialog
      title={'自动申请证书 · ' + site.name}
      ok="申请并绑定 HTTPS"
      close={close}
      submit={async () => {
        if (!eligible) throw Error('请先启用服务并选择至少一个目标 Worker')
        await request('/services/' + ident(site.id) + '/issue-certificate', 'POST', {
          ...acme,
          httpsPort: port,
          http2,
          redirectHttps: redirect,
        })
        saved()
        close()
        Message.success('已提交签发请求，可在证书页面查看结果')
      }}
    >
      <p className="note">
        为 {site.domains.join('、')} 申请 Let's Encrypt 证书。签发成功后自动绑定该服务、发布 HTTPS
        配置，并由 Master 续期。
      </p>
      {!eligible && <ErrorBox error="请先启用服务并选择至少一个目标 Worker" />}
      <ErrorBox error={domains.error} />
      <AcmeFields value={acme} change={setAcme} domains={domains.data || []} />
      <Field label="签发后 HTTPS 监听端口">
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
          入站 HTTP/2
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
    </FormDialog>
  )
}
