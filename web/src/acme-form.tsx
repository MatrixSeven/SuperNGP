import { useState } from 'react'
import { Message } from '@arco-design/web-react'
import { ident, request, useResource } from './api'
import { providers } from './Dns'
import type { Domain } from './Dns'
import type { NodeRow, Site } from './models'
import { ErrorBox, Field, FormDialog } from './ui'
import { NodeStatus } from './node-ui'

export interface AcmeOptions {
  email: string
  challenge: string
  domainId?: string
  http01NodeIds?: string[]
  staging: boolean
}
export const defaultAcme = (): AcmeOptions => ({
  email: '',
  challenge: 'dns-01',
  domainId: '',
  staging: true,
})
export function IngressFields({
  nodes,
  ids,
  change,
  inferredIds,
}: {
  nodes: NodeRow[]
  ids: string[]
  change: (ids: string[]) => void
  inferredIds: string[]
}) {
  return (
    <section className="form-block stack">
      <h3>HTTP-01 公网入口 Worker</h3>
      <p className="hint">
        选中域名解析或负载均衡可能命中的所有公网 80 端口入口，可包含独立验证节点。至少一台入口 Worker 需要上报
        ACME 签发能力，由它向 Master 回传证书。
      </p>
      <div className="checks">
        {nodes
          .filter((n) => n.status !== 'retired')
          .map((n) => (
            <label className="check" key={n.id}>
              <input
                type="checkbox"
                disabled={n.status === 'pending'}
                checked={ids.includes(n.id)}
                onChange={(e) => change(e.target.checked ? [...ids, n.id] : ids.filter((id) => id !== n.id))}
              />
              {n.name}
              <NodeStatus node={n} />
              {n.capabilities?.includes('acme-http01') && <small>可签发</small>}
            </label>
          ))}
      </div>
      {!ids.length && (
        <small className="hint">
          {inferredIds.length
            ? '留空将采用域名匹配的服务入口 · ' +
              inferredIds.map((id) => nodes.find((n) => n.id === id)?.name || id).join('、')
            : '独立域名没有服务绑定时，须指定至少一台已接入的 Worker。'}
        </small>
      )}
    </section>
  )
}
export function AcmeFields({
  value,
  change,
  domains,
  nodes,
  inferredIds,
  productionOnly = false,
}: {
  value: AcmeOptions
  change: (v: AcmeOptions) => void
  domains: Domain[]
  nodes: NodeRow[]
  inferredIds: string[]
  productionOnly?: boolean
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
          onChange={(e) =>
            change({
              ...value,
              challenge: e.target.value,
              domainId: undefined,
              http01NodeIds: undefined,
            })
          }
        >
          <option value="dns-01">DNS-01 · Master 使用云 DNS 验证</option>
          <option value="http-01">HTTP-01 · Worker 公网 80 端口验证</option>
        </select>
      </Field>
      {value.challenge === 'dns-01' ? (
        <Field label="DNS 托管账号" hint="在「证书自动申请与域名 → 托管域名与业务 DNS」维护服务商和凭据。">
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
        <IngressFields
          nodes={nodes}
          ids={value.http01NodeIds || []}
          change={(ids) => change({ ...value, http01NodeIds: ids })}
          inferredIds={inferredIds}
        />
      )}
      {productionOnly ? (
        <p className="hint">
          签发环境为 Production。可在
          <a className="link-button" href="#certificates">
            证书管理
          </a>
          独立申请 Staging 测试证书。
        </p>
      ) : (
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
  close,
  saved,
}: {
  site: Site
  nodes: NodeRow[]
  close: () => void
  saved: () => void
}) {
  const [acme, setAcme] = useState(() => ({ ...defaultAcme(), staging: false })),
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
        配置。Master 定期安排续期，并向已发布该证书的节点下发更新。
      </p>
      {!eligible && <ErrorBox error="请先启用服务并选择至少一个目标 Worker" />}
      <ErrorBox error={domains.error} />
      <AcmeFields
        value={acme}
        change={setAcme}
        domains={domains.data || []}
        nodes={nodes}
        inferredIds={site.nodeIds || []}
        productionOnly
      />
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
