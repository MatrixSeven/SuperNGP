import { useEffect, useState } from 'react'
import { Button, Message } from '@arco-design/web-react'
import { IconPlus } from '@arco-design/web-react/icon'
import { ident, message, request, time, useResource } from './api'
import {
  Chip,
  Details,
  ErrorBox,
  Field,
  FormDialog,
  Grid,
  Heading,
  LinkButton,
  Panel,
  Refresh,
  Segments,
  Sheet,
} from './ui'
import { DomainForm, providers, Records } from './Dns'
import type { Domain } from './Dns'
import type { Cert, NodeRow, Site } from './models'
import CertificateDeployments from './CertificateDeployments'
import { AcmeFields, defaultAcme } from './acme-form'
import SSLMonitors from './SSLMonitors'

interface Check {
  scope: string
  id: string
  nodeId: string
  domain: string
  address: string
  port: number
  time: string
  ok: boolean
  error?: string
  expiresAt?: string
  fingerprint?: string
  issuer?: string
}
const states: Record<string, string> = {
  cancelled: '已取消',
  queued: '等待签发',
  pending: '等待签发',
  issuing: '正在签发',
  issued: '已签发',
  valid: '有效',
  ready: '已就绪',
  failed: '失败',
  renewing: '续期中',
  imported: '已导入',
  error: '失败',
}
const publishState: Record<string, string> = {
  pending: '等待签发后发布',
  published: '已下发部署',
  cancelled: '已取消',
  failed: '自动发布失败',
}
function issuerName(c: Cert, nodes: NodeRow[]) {
  if (c.issuerWorkerId) return nodes.find((n) => n.id === c.issuerWorkerId)?.name || c.issuerWorkerId
  return ['queued', 'issuing', 'pending', 'renewing'].includes(c.status) ? '等待分配' : '签发节点未记录'
}
function CertState({ c }: { c: Cert }) {
  return (
    <Chip
      tone={
        c.status === 'failed' || c.status === 'error'
          ? 'bad'
          : c.expiresAt && new Date(c.expiresAt).getTime() > Date.now()
            ? 'good'
            : 'warn'
      }
    >
      {states[c.status] || c.status || '—'}
    </Chip>
  )
}
function Issue({
  domains,
  close,
  saved,
}: {
  domains: Domain[]
  close: () => void
  saved: (id: string) => void
}) {
  const [mode, setMode] = useState<'issue' | 'import'>('issue'),
    [name, setName] = useState(''),
    [names, setNames] = useState(''),
    [acme, setAcme] = useState(defaultAcme),
    [chain, setChain] = useState(''),
    [key, setKey] = useState('')
  const namesList = names
    .trim()
    .split(/[\s,，]+/)
    .filter(Boolean)
  return (
    <FormDialog
      title="申请或导入证书"
      close={close}
      ok={mode === 'issue' ? '申请证书' : '导入证书'}
      submit={async () => {
        if (!namesList.length) throw Error('请填写证书域名')
        const options = mode === 'import' ? { chainPem: chain, keyPem: key } : acme
        const cert = await request<Cert>('/certificates', 'POST', { name, domains: namesList, ...options })
        saved(cert.id)
        close()
      }}
    >
      <Segments
        value={mode}
        onChange={setMode}
        items={[
          ['issue', "Let's Encrypt"],
          ['import', '导入 PEM'],
        ]}
      />
      <Field label="域名" hint="多个域名用空格或换行分开">
        <textarea
          required
          rows={2}
          value={names}
          onChange={(e) => setNames(e.target.value)}
          placeholder="example.com"
        />
      </Field>
      <Field label="名称（可选）">
        <input value={name} onChange={(e) => setName(e.target.value)} placeholder="默认使用第一个域名" />
      </Field>
      {mode === 'issue' ? (
        <AcmeFields value={acme} change={setAcme} domains={domains} />
      ) : (
        <>
          <Field label="完整证书链 PEM">
            <textarea
              required
              rows={5}
              spellCheck={false}
              value={chain}
              onChange={(e) => setChain(e.target.value)}
            />
          </Field>
          <Field label="私钥 PEM">
            <textarea
              required
              rows={5}
              autoComplete="off"
              spellCheck={false}
              value={key}
              onChange={(e) => setKey(e.target.value)}
            />
          </Field>
        </>
      )}
      <p className="hint">
        在这里获取独立证书。需要申请后自动生效，可从
        <a className="link-button" href="#services">
          服务与路由
        </a>
        发起。
      </p>
    </FormDialog>
  )
}

function TLSResults({
  checks,
  publicEntry,
  nodes,
}: {
  checks: Check[]
  publicEntry: boolean
  nodes: NodeRow[]
}) {
  const rows = checks.filter((c) => (publicEntry ? c.scope === 'public' : c.scope === 'node'))
  return (
    <div className="cert-probe-group">
      <h3>{publicEntry ? '公网入口 · 浏览器看到' : 'Worker 源站 · Nginx 提供'}</h3>
      {!rows.length ? (
        <p className="hint">暂无探测记录</p>
      ) : (
        rows.map((c) => (
          <details key={c.id} className="cert-probe-result">
            <summary>
              <span className="cert-probe-name">
                <b>{c.domain}</b>
                <small>{c.issuer || (c.ok ? '已取得证书' : '探测失败')}</small>
              </span>
              <Chip tone={c.ok ? 'good' : 'bad'}>
                {c.ok ? (publicEntry ? '公信验证通过' : '指纹匹配') : '失败'}
              </Chip>
            </summary>
            <Details
              items={[
                [
                  '连接地址',
                  (nodes.find((n) => n.id === c.nodeId)?.name
                    ? nodes.find((n) => n.id === c.nodeId)?.name + ' · '
                    : '') +
                    c.address +
                    ':' +
                    c.port,
                ],
                ['到期时间', time(c.expiresAt)],
                ['探测时间', time(c.time)],
                [c.error ? '失败原因' : 'SHA-256 指纹', c.error || c.fingerprint || '—'],
              ]}
            />
          </details>
        ))
      )}
    </div>
  )
}
function CertSheet({
  cert,
  sites,
  nodes,
  close,
  saved,
}: {
  cert: Cert
  sites: Site[]
  nodes: NodeRow[]
  close: () => void
  saved: () => void
}) {
  const [action, setAction] = useState<'renew' | 'monitor'>()
  const [checking, setChecking] = useState(false)
  const [probeError, setProbeError] = useState('')
  const [cancel, setCancel] = useState(false)
  const [replace, setReplace] = useState(false)
  const [chain, setChain] = useState('')
  const [key, setKey] = useState('')
  const path = '/certificates/' + ident(cert.id)
  const checks = useResource(
    (signal) => request<Check[]>(path + '/checks', 'GET', undefined, signal),
    [cert.id],
  )
  const bound = sites.filter((s) => s.enabled && s.certificateId === cert.id)
  const requested = sites.find((s) => s.id === cert.siteId)
  const rows = checks.data || []
  const differentEdge = rows.some(
    (edge) =>
      edge.scope === 'public' &&
      edge.ok &&
      rows.some(
        (origin) =>
          origin.scope === 'node' &&
          origin.ok &&
          origin.domain === edge.domain &&
          origin.fingerprint !== edge.fingerprint,
      ),
  )
  async function checkTLS() {
    setChecking(true)
    setProbeError('')
    try {
      const results = await request<Check[]>(path + '/check?public=1', 'POST', {})
      checks.reload()
      if (!results.length) Message.info('当前证书没有可探测的具体域名')
    } catch (e) {
      setProbeError(message(e))
    } finally {
      setChecking(false)
    }
  }
  return (
    <Sheet title={cert.name} close={close}>
      <Panel title="签发状态" tools={<CertState c={cert} />}>
        <Details
          items={[
            ['域名', cert.domains.join('、')],
            ['到期时间', time(cert.expiresAt)],
            [
              '使用服务',
              bound.map((s) => s.name).join('、') || (requested ? '计划部署到 ' + requested.name : '未绑定'),
            ],
            [
              '签发方式',
              cert.challenge === 'http-01'
                ? 'HTTP-01 · ' + issuerName(cert, nodes)
                : cert.challenge === 'dns-01'
                  ? 'DNS-01 · Master'
                  : 'PEM 导入',
            ],
          ]}
        />
        <ErrorBox error={cert.autoPublishError || cert.lastError} />
        <div className="actions gap-top">
          {cert.challenge !== 'import' && cert.status !== 'cancelled' && (
            <Button
              disabled={['issuing', 'renewing', 'queued'].includes(cert.status)}
              onClick={() => setAction('renew')}
            >
              {cert.status === 'failed' ? '重试签发' : '立即续期'}
            </Button>
          )}
          {cert.siteId && cert.autoPublish === 'pending' && cert.status === 'failed' && (
            <Button onClick={() => setCancel(true)}>取消本次申请</Button>
          )}
          {cert.challenge === 'import' && <Button onClick={() => setReplace(true)}>替换证书</Button>}
        </div>
        <details className="cert-options">
          <summary>签发详情与设置</summary>
          <Details
            items={[
              ['签发环境', cert.challenge === 'import' ? '—' : cert.staging ? 'Staging' : 'Production'],
              ['最近尝试', time(cert.lastAttempt)],
              ['记录更新', time(cert.updatedAt)],
              ['自动部署', publishState[cert.autoPublish || ''] || '—'],
              ['公网定时探测', cert.publicProbe ? '已开启' : '已关闭'],
            ]}
          />
          <LinkButton onClick={() => setAction('monitor')}>公网探测设置</LinkButton>
        </details>
      </Panel>
      <CertificateDeployments id={cert.id} />
      <Panel
        title="实际 TLS 证书"
        tools={
          <Button onClick={checkTLS} loading={checking}>
            核验源站与公网
          </Button>
        }
      >
        <ErrorBox error={probeError || checks.error} />
        {differentEdge && (
          <p className="note">公网入口与 Worker 使用了不同证书。浏览器显示公网入口一侧的证书。</p>
        )}
        <div className="cert-probes">
          <TLSResults checks={rows} publicEntry={false} nodes={nodes} />
          <TLSResults checks={rows} publicEntry nodes={nodes} />
        </div>
      </Panel>
      {cancel && (
        <FormDialog
          title="取消自动申请"
          close={() => setCancel(false)}
          ok="确认取消"
          submit={async () => {
            await request(path + '/cancel-auto', 'POST', {})
            setCancel(false)
            saved()
          }}
        >
          <p>取消后，可从服务清单重新申请证书。</p>
        </FormDialog>
      )}
      {replace && (
        <FormDialog
          title="替换导入证书"
          ok="保存并同步"
          close={() => setReplace(false)}
          submit={async () => {
            await request(path, 'PUT', { chainPem: chain, keyPem: key })
            setReplace(false)
            setChain('')
            setKey('')
            saved()
            Message.success('已保存证书，使用该证书的 Worker 会同步并重载')
          }}
        >
          <Field label="完整证书链 PEM">
            <textarea required rows={5} value={chain} onChange={(e) => setChain(e.target.value)} />
          </Field>
          <Field label="私钥 PEM">
            <textarea
              required
              rows={5}
              autoComplete="off"
              spellCheck={false}
              value={key}
              onChange={(e) => setKey(e.target.value)}
            />
          </Field>
        </FormDialog>
      )}
      {action && (
        <FormDialog
          title={action === 'renew' ? '立即续期' : '公网定时探测'}
          ok={action === 'renew' ? '提交申请' : cert.publicProbe ? '关闭定时探测' : '启用定时探测'}
          close={() => setAction(undefined)}
          submit={async () => {
            if (action === 'renew') {
              await request(path + '/renew', 'POST', {})
              Message.success('已提交签发，成功后将自动同步使用该证书的 Worker')
            } else {
              await request(path + '/monitor', 'PUT', { publicProbe: !cert.publicProbe })
            }
            setAction(undefined)
            saved()
          }}
        >
          <p>
            {action === 'renew'
              ? '根据现有 ACME 配置重新签发，Worker 将在签发成功后热重载。'
              : '开启后，Master 每小时检查公网入口证书。'}
          </p>
        </FormDialog>
      )}
    </Sheet>
  )
}

function resolveCertTab(): 'cert' | 'dns' | 'monitors' {
  const [route, qs] = location.hash.slice(1).split('?')
  if (route === 'ssl-monitors') return 'monitors'
  const t = new URLSearchParams(qs).get('tab')
  if (t === 'dns' || t === 'monitors') return t
  return 'cert'
}

export default function Certificates() {
  const [tab, setTab] = useState<'cert' | 'dns' | 'monitors'>(resolveCertTab),
    [issue, setIssue] = useState(false),
    [search, setSearch] = useState(''),
    [focus, setFocus] = useState(() => new URLSearchParams(location.hash.split('?')[1]).get('id') || ''),
    [edit, setEdit] = useState<Domain | null>(),
    [records, setRecords] = useState<Domain>()
  useEffect(() => {
    const sync = () => {
      setTab(resolveCertTab())
      const id = new URLSearchParams(location.hash.split('?')[1]).get('id')
      if (id) setFocus(id)
    }
    window.addEventListener('hashchange', sync)
    return () => window.removeEventListener('hashchange', sync)
  }, [])
  const { data, error, loading, reload } = useResource(
    async (s) => {
      const [certs, domains, nodes, sites] = await Promise.all([
        request<Cert[]>('/certificates', 'GET', undefined, s),
        request<Domain[]>('/domains', 'GET', undefined, s),
        request<NodeRow[]>('/nodes', 'GET', undefined, s),
        request<Site[]>('/services', 'GET', undefined, s),
      ])
      return { certs, domains, nodes, sites }
    },
    [],
    10000,
  )
  const active = data?.certs.find((c) => c.id === focus)
  return (
    <>
      <Heading title="证书与安全" description="统一管理 ACME 证书申请续期、DNS 托管账号与独立 SSL 到期监控。">
        {tab !== 'monitors' && <Refresh click={reload} loading={loading} />}
        {tab !== 'monitors' && (
          <Button
            type="primary"
            icon={<IconPlus />}
            onClick={() => (tab === 'cert' ? setIssue(true) : setEdit(null))}
          >
            {tab === 'cert' ? '申请或导入证书' : '添加托管域名'}
          </Button>
        )}
      </Heading>
      <ErrorBox error={error} />
      <div className="tabs-line">
        <Segments
          value={tab}
          onChange={setTab}
          items={[
            ['cert', '托管证书'],
            ['dns', 'DNS 托管'],
            ['monitors', 'SSL 到期监控'],
          ]}
        />
      </div>
      {tab === 'monitors' ? (
        <SSLMonitors embedded />
      ) : tab === 'cert' ? (
        <Panel
          title="证书清单"
          tools={
            <input
              className="compact-select"
              type="search"
              aria-label="搜索证书"
              placeholder="搜索名称或域名"
              value={search}
              onChange={(e) => setSearch(e.target.value)}
            />
          }
          flush
        >
          <Grid
            rows={data?.certs.filter((c) =>
              [c.name, ...c.domains].join(' ').toLowerCase().includes(search.trim().toLowerCase()),
            )}
            rowKey={(c) => c.id}
            empty="尚未签发或导入证书"
            columns={[
              {
                title: '证书 / 域名',
                cell: (c) => (
                  <>
                    <LinkButton onClick={() => setFocus(c.id)}>{c.name}</LinkButton>
                    <small className="subline">{c.domains?.join('、')}</small>
                  </>
                ),
              },
              {
                title: '签发',
                cell: (c) => (
                  <>
                    <CertState c={c} />
                    {c.staging && <small className="subline">Staging</small>}
                  </>
                ),
              },
              {
                title: '使用服务',
                cell: (c) =>
                  data?.sites
                    .filter((s) => s.enabled && s.certificateId === c.id)
                    .map((s) => s.name)
                    .join('、') || '未绑定',
              },
              { title: '到期时间', cell: (c) => time(c.expiresAt) },
              {
                title: '操作',
                cell: (c) => <LinkButton onClick={() => setFocus(c.id)}>查看生效</LinkButton>,
              },
            ]}
          />
        </Panel>
      ) : (
        <Panel title="托管域名" flush>
          <Grid
            rows={data?.domains}
            rowKey={(d) => d.id}
            empty="尚未添加托管域名"
            columns={[
              { title: '解析区域', cell: (d) => d.name },
              { title: '服务商', cell: (d) => providers[d.provider] || d.provider },
              {
                title: 'API 凭据',
                cell: (d) => (
                  <Chip tone={d.hasCredentials ? 'good' : 'warn'}>
                    {d.hasCredentials ? '已配置' : '未配置'}
                  </Chip>
                ),
              },
              {
                title: '操作',
                cell: (d) => (
                  <div className="actions">
                    <LinkButton onClick={() => setRecords(d)}>业务解析</LinkButton>
                    <LinkButton onClick={() => setEdit(d)}>编辑账号</LinkButton>
                  </div>
                ),
              },
            ]}
          />
        </Panel>
      )}
      {active && data && (
        <CertSheet
          cert={active}
          sites={data.sites}
          nodes={data.nodes}
          close={() => setFocus('')}
          saved={reload}
        />
      )}
      {issue && (
        <Issue
          domains={data?.domains || []}
          close={() => setIssue(false)}
          saved={(id) => {
            setFocus(id)
            reload()
          }}
        />
      )}
      {edit !== undefined && (
        <DomainForm initial={edit || undefined} close={() => setEdit(undefined)} saved={reload} />
      )}
      {records && <Records domain={records} close={() => setRecords(undefined)} />}
    </>
  )
}
