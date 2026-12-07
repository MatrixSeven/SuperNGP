import { useState } from 'react'
import { Message } from '@arco-design/web-react'
import { ident, request } from './api'
import type { IPAccess, Site } from './models'
import { Field, FormDialog } from './ui'

const rows = (s: string) => s.split(/[\s,，]+/).filter(Boolean)

export function ServiceIPAccess({ site, close, saved }: {
  site: Site
  close: () => void
  saved: (published: boolean) => void
}) {
  const [mode, setMode] = useState<IPAccess['mode']>(site.ipAccess?.mode || 'off')
  const [addresses, setAddresses] = useState(site.ipAccess?.addresses.join('\n') || '')
  const [source, setSource] = useState(site.ipAccess?.sourceHeader || '')
  const [proxies, setProxies] = useState(site.ipAccess?.trustedProxies?.join('\n') || '')
  const [publish, setPublish] = useState(true)
  return (
    <FormDialog
      title={'IP 访问控制 · ' + site.name}
      close={close}
      ok={publish ? '保存并下发规则' : '保存规则草稿'}
      submit={async () => {
        const result = await request<{ revisions: Record<string, number> }>(
          '/services/' + ident(site.id) + '/ip-access', 'PUT',
          { policy: mode === 'off' ? null : { mode, addresses: rows(addresses), sourceHeader: source, trustedProxies: rows(proxies) }, publish },
        )
        const count = Object.keys(result.revisions).length
        Message.success(count ? '规则已下发给 ' + count + ' 台 Worker，等待生效回报' : '规则草稿已保存')
        saved(count > 0)
        close()
      }}
    >
      <Field label="访问策略">
        <select value={mode} onChange={(e) => setMode(e.target.value as IPAccess['mode'])}>
          <option value="off">关闭访问控制</option>
          <option value="deny">黑名单 · 拒绝名单内的 IP</option>
          <option value="allow">白名单 · 只允许名单内的 IP</option>
        </select>
      </Field>
      {mode !== 'off' && (
        <>
          <Field label={mode === 'deny' ? '拒绝的 IP 或 CIDR' : '允许的 IP 或 CIDR'} hint="支持 IPv4 和 IPv6，可按行填写。">
            <textarea rows={5} required value={addresses} onChange={(e) => setAddresses(e.target.value)}
              placeholder={'203.0.113.10\n198.51.100.0/24\n2001:db8::/32'} />
          </Field>
          {mode === 'allow' && <p className="note">名单以外的请求会收到 HTTP 403。</p>}
          <Field label="客户端 IP 来源">
            <select value={source} onChange={(e) => setSource(e.target.value)}>
              <option value="">Nginx 直连 IP</option>
              <option value="CF-Connecting-IP">Cloudflare · CF-Connecting-IP</option>
              <option value="X-Forwarded-For">代理 · X-Forwarded-For</option>
              <option value="X-Real-IP">代理 · X-Real-IP</option>
            </select>
          </Field>
          {source && (
            <Field label="受信代理网段" hint="填写实际连接 Nginx 的 CDN 或反代网段。仅这些来源提供的请求头会用于判定。">
              <textarea rows={3} required value={proxies} onChange={(e) => setProxies(e.target.value)} />
            </Field>
          )}
        </>
      )}
      <label className="check">
        <input type="checkbox" checked={publish} onChange={(e) => setPublish(e.target.checked)} />
        立即下发给本服务已发布的 Worker
      </label>
      <p className="hint">Worker 校验并热重载后，新请求按新规则处理。可在部署详情看生效回报。</p>
    </FormDialog>
  )
}
