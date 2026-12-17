import { useState } from 'react'
import { Button } from '@arco-design/web-react'
import { request } from './api'
import type { NodeRow, OriginTLS, Upstream } from './models'
import { Chip, Collapsible, ErrorBox, Field } from './ui'

export function OriginTLSFields({ policy, change }: {
  policy?: OriginTLS
  change: (value?: OriginTLS) => void
}) {
  return <div className="stack">
    <label className="check">
      <input type="checkbox" checked={!!policy}
        onChange={(e) => change(e.target.checked ? { serverName: '' } : undefined)} />
      校验 HTTPS 回源证书
    </label>
    {policy && <>
      <Field label="后端证书期望域名" hint="填写后端证书覆盖的域名。此设置不影响访客访问站点时使用的证书或上游 Host。">
        <input required maxLength={253} placeholder="origin.example.com" value={policy.serverName}
          onChange={(e) => change({ ...policy, serverName: e.target.value.trim() })} />
      </Field>
      <label className="check">
        <input type="checkbox" checked={!policy.disableSni}
          onChange={(e) => change({ ...policy, disableSni: !e.target.checked })} />
        握手时发送期望域名作为 SNI
      </label>
      <Field label="自定义 CA（选填）" hint="留空使用目标机器的系统 CA 证书包。填写后仅信任这里的 CA。仅接受 PEM 证书，最多 128 KiB，请勿粘贴私钥。">
        <textarea rows={3} spellCheck={false} placeholder="-----BEGIN CERTIFICATE-----" maxLength={131072}
          value={policy.caPem || ''} onChange={(e) => change({ ...policy, caPem: e.target.value || undefined })} />
      </Field>
    </>}
  </div>
}

interface ProbeResult {
  target: string
  host?: string
  steps: { stage: string; detail: string; millis: number; failed?: boolean }[]
}

export function UpstreamProbe({ nodes, group, siteId, routeIndex }: {
  nodes: NodeRow[]
  group?: Upstream
  siteId?: string
  routeIndex?: number
}) {
  const choices = nodes.filter((n) => n.status === 'online' && !n.detachPending && n.capabilities?.includes('upstream-probe'))
  const [node, setNode] = useState(choices[0]?.id || '')
  const [server, setServer] = useState(0)
  const [head, setHead] = useState(false)
  const [loading, setLoading] = useState(false)
  const [result, setResult] = useState<ProbeResult>()
  const [error, setError] = useState('')
  const backends = group?.nodeServers?.[node] || group?.servers || []
  function reset() {
    setResult(undefined)
    setError('')
  }
  async function test() {
    reset()
    setLoading(true)
    try {
      const source = siteId ? { siteId, routeIndex } : { upstreamId: group?.id }
      setResult(await request<ProbeResult>('/upstreams/probe', 'POST', { ...source, nodeId: node, serverIndex: server, head }))
    } catch (err) {
      setError((err as Error).message)
    } finally {
      setLoading(false)
    }
  }
  return <Collapsible className="form-block" title="上游连接测试" summary="已保存的草稿 · 无需发布">
    {!choices.length ? (
      <small className="hint">请先绑定在线且支持连接测试的机器，旧版 Worker 需要升级。</small>
    ) : <div className="stack">
      <div className="form-grid">
        <Field label="测试机器">
          <select disabled={loading} value={node} onChange={(e) => { reset(); setNode(e.target.value); setServer(0) }}>
            {choices.map((n) => <option key={n.id} value={n.id}>{n.name}</option>)}
          </select>
        </Field>
        {group && <Field label="测试后端" hint={group.nodeServers?.[node] ? '机器专用后端' : '默认后端'}>
          <select disabled={loading} value={server} onChange={(e) => { reset(); setServer(Number(e.target.value)) }}>
            {backends.map((b, i) => <option key={i} value={i}>{b.address}{b.backup ? ' · 备用' : ''}</option>)}
          </select>
        </Field>}
      </div>
      <div className="actions">
        <label className="check">
          <input type="checkbox" checked={head} disabled={loading} onChange={(e) => { reset(); setHead(e.target.checked) }} />
          发送 HTTP HEAD，不跟随跳转
        </label>
        <Button size="small" loading={loading} disabled={!node || !!group && !backends[server]} onClick={test}>
          测试连接
        </Button>
      </div>
      <ErrorBox error={error} />
      {result && <div role="status" className="stack">
        <small className="hint" style={{ overflowWrap: 'anywhere' }}>{result.target}{head && result.host && ' · Host ' + result.host}</small>
        {result.steps.map((step) => <div className="actions" key={step.stage}>
          <Chip tone={step.failed ? 'bad' : 'good'}>{step.stage}</Chip>
          <span style={{ overflowWrap: 'anywhere' }}>{step.detail}</span>
          <small className="hint">{step.millis} ms</small>
        </div>)}
      </div>}
    </div>}
  </Collapsible>
}
