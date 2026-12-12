import { useState } from 'react'
import { Button, Message } from '@arco-design/web-react'
import { IconPlus } from '@arco-design/web-react/icon'
import { ident, message, request, time, useResource } from './api'
import {
  Collapsible,
  Chip,
  Details,
  ErrorBox,
  Field,
  FormDialog,
  Grid,
  Heading,
  LinkButton,
  PageTabs,
  Panel,
  Refresh,
  RowMenu,
  Segments,
  Sheet,
} from './ui'
import { DomainForm, providers, Records } from './Dns'
import type { Domain } from './Dns'
import type { Cert, NodeRow, Site } from './models'
import CertificateDeployments from './CertificateDeployments'
import CertificateSwitch from './CertificateSwitch'
import { AcmeFields, canReissue, certificateBusy, defaultAcme, defaultAcmeEmail, matchedAcmeOptions, ReissueCertificate } from './acme-form'
import SSLMonitors from './SSLMonitors'
import { navigate, routeURL, useHashRoute } from './router'

export interface Check {
  scope: string
  id: string
  nodeId: string
  domain: string
  address: string
  port: number
  time: string
  ok: boolean
  error?: string
  issuedAt?: string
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

function certFailureReasons(c: Cert) {
  return [...new Set([c.lastError, c.autoPublishError].map((error) => error?.trim()).filter(Boolean))] as string[]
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
    [acme, setAcme] = useState(() => ({ ...defaultAcme(), challenge: '' })),
    [chain, setChain] = useState(''),
    [key, setKey] = useState('')
  const namesList = names
    .trim()
    .split(/[\s,，]+/)
    .filter(Boolean)
    .map((value) => value.toLowerCase().replace(/\.$/, ''))
  const options = matchedAcmeOptions({
    ...acme,
    email: acme.email || defaultAcmeEmail(namesList),
  }, domains, namesList)
  return (
    <FormDialog
      title="申请或导入证书"
      close={close}
      ok={mode === 'issue' ? '申请证书' : '导入证书'}
      submit={async () => {
        if (!namesList.length) throw Error('请填写域名或公网 IP')
        const payload = mode === 'import' ? { chainPem: chain, keyPem: key } : options
        const cert = await request<Cert>('/certificates', 'POST', { name, domains: namesList, ...payload })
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
      <Field label="域名或 IP" hint="多个地址用空格或换行分开">
        <textarea
          required
          rows={2}
          value={names}
          onChange={(e) => setNames(e.target.value)}
          placeholder="example.com 或公网 IP"
        />
      </Field>
      <Field label="名称（可选）">
        <input value={name} onChange={(e) => setName(e.target.value)} placeholder="默认使用第一个域名" />
      </Field>
      {mode === 'issue' ? (
        <AcmeFields
          value={options}
          change={(next) => setAcme({
            ...next,
            email: next.email === options.email ? acme.email : next.email,
            challenge: next.challenge === options.challenge ? acme.challenge : next.challenge,
            domainId: next.domainId === options.domainId ? acme.domainId : next.domainId,
          })}
          domains={domains}
          names={namesList}
        />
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
      <h3>{publicEntry ? '公网入口 · 浏览器看到' : '机器源站 · Nginx 提供'}</h3>
      {!rows.length ? (
        <p className="hint">暂无探测记录</p>
      ) : (
        rows.map((c) => (
          <details key={c.id} className="cert-probe-result collapsible-card">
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
                ['签发时间', time(c.issuedAt)],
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
export function CertSheet({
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
  const [renew, setRenew] = useState(false)
  const [monitor, setMonitor] = useState(false)
  const [checking, setChecking] = useState(false)
  const [probeError, setProbeError] = useState('')
  const [cancel, setCancel] = useState(false)
  const [replace, setReplace] = useState(false)
  const [switchBinding, setSwitchBinding] = useState(false)
  const [chain, setChain] = useState('')
  const [key, setKey] = useState('')
  const path = '/certificates/' + ident(cert.id)
  const checks = useResource(
    (signal) => request<Check[]>(path + '/checks', 'GET', undefined, signal),
    [cert.id],
  )
  const bound = sites.filter((s) => s.certificateId === cert.id)
  const tlsServices = bound.filter((s) => s.httpsPort > 0)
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
            ['签发时间', time(cert.issuedAt)],
            ['到期时间', time(cert.expiresAt)],
            [
              '使用服务',
              bound.length ? <div className="inline-badges">{bound.map((s) => <a key={s.id} className="link-button" href={routeURL('services', { tab: 'sites', site: s.id })}>{s.name}</a>)}</div> : requested ? '计划部署到 ' + requested.name : '未绑定',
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
        {certFailureReasons(cert).map((reason) => <ErrorBox key={reason} error={reason} />)}
        <div className="actions gap-top">
          {canReissue(cert) && (
            <Button disabled={certificateBusy(cert)} onClick={() => setRenew(true)}>
              {cert.status === 'failed' ? '重试签发' : '重新签发'}
            </Button>
          )}
          {cert.siteId && cert.autoPublish === 'pending' && cert.status === 'failed' && (
            <Button onClick={() => setCancel(true)}>取消本次申请</Button>
          )}
          {tlsServices.length > 0 && <Button onClick={() => setSwitchBinding(true)}>切换已有证书</Button>}
          {cert.challenge === 'import' && <Button onClick={() => setReplace(true)}>替换 PEM</Button>}
        </div>
        <Collapsible className="cert-options" title="签发详情与设置">
          <Details
            items={[
              ['签发环境', cert.challenge === 'import' ? '—' : cert.staging ? 'Staging' : 'Production'],
              ['最近尝试', time(cert.lastAttempt)],
              ['记录更新', time(cert.updatedAt)],
              ['自动部署', publishState[cert.autoPublish || ''] || '—'],
              ['公网定时探测', cert.publicProbe ? '已开启' : '已关闭'],
            ]}
          />
          <LinkButton onClick={() => setMonitor(true)}>公网探测设置</LinkButton>
        </Collapsible>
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
          <p className="note">公网入口与机器使用了不同证书。浏览器显示公网入口一侧的证书。</p>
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
            Message.success('已保存证书，请查看各机器的生效回报和暂缓同步清单')
          }}
        >
          <p className="hint">本次只同步在管机器。仍在恢复对账或已撤销凭据的机器会暂缓同步。</p>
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
      {switchBinding && tlsServices.length > 0 && (
        <CertificateSwitch sites={tlsServices} close={() => setSwitchBinding(false)} saved={() => {
          setSwitchBinding(false)
          saved()
        }} />
      )}
      {renew && (
        <ReissueCertificate
          cert={cert}
          close={() => setRenew(false)}
          submitted={() => {
            setRenew(false)
            saved()
          }}
        />
      )}
      {monitor && (
        <FormDialog
          title="公网定时探测"
          ok={cert.publicProbe ? '关闭定时探测' : '启用定时探测'}
          close={() => setMonitor(false)}
          submit={async () => {
            await request(path + '/monitor', 'PUT', { publicProbe: !cert.publicProbe })
            setMonitor(false)
            saved()
          }}
        >
          <p>开启后，Master 每小时检查公网入口证书。</p>
        </FormDialog>
      )}
    </Sheet>
  )
}

export default function Certificates() {
  const { params, setParams } = useHashRoute()
  const at = params.get('tab')
  const tab = at === 'dns' || at === 'monitors' ? at : 'cert'
  const search = params.get('q') || ''
  const focus = params.get('id') || ''
  const setFocus = (id: string) => setParams({ tab: 'cert', id })
  const [issue, setIssue] = useState(false),
    [renewId, setRenewId] = useState(''),
    [deleteCert, setDeleteCert] = useState<Cert>(),
    [edit, setEdit] = useState<Domain | null>(),
    [records, setRecords] = useState<Domain>()
  const siteCatalog = useResource((signal) => request<Site[]>('/services?view=summary', 'GET', undefined, signal), [])
  const { data, error, loading, reload: reloadLive } = useResource(
    async (s) => {
      const [certs, domains, nodes] = await Promise.all([
        request<Cert[]>('/certificates', 'GET', undefined, s),
        request<Domain[]>('/domains', 'GET', undefined, s),
        request<NodeRow[]>('/nodes?view=summary', 'GET', undefined, s),
      ])
      return { certs, domains, nodes }
    },
    [],
    10000,
  )
  const reload = () => {
    reloadLive()
    siteCatalog.reload()
  }
  const active = data?.certs.find((c) => c.id === focus)
  const renew = data?.certs.find((c) => c.id === renewId)
  return (
    <>
      <Heading title="证书与域名" description="托管证书用于部署到机器。SSL 到期监控通过 HTTPS 地址检查实际对外提供的证书。">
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
      <ErrorBox error={error || siteCatalog.error} />
      <div className="tabs-line">
        <PageTabs
          label="证书与域名"
          value={tab}
          onChange={(tab) => setParams({ tab, id: undefined, q: undefined })}
          items={[
            ['cert', '托管证书', { count: data?.certs.length }],
            ['dns', 'DNS 托管', { count: data?.domains.length }],
            ['monitors', 'SSL 到期监控'],
          ]}
        />
      </div>
      {tab === 'monitors' ? (
        <SSLMonitors embedded />
      ) : tab === 'cert' ? (
        <Panel flush>
          <div className="panel-toolbar"><input
              className="compact-select"
              type="search"
              aria-label="搜索证书"
              placeholder="搜索名称或域名"
              value={search}
              onChange={(e) => setParams({ q: e.target.value }, { replace: true })}
            /></div>
          <Grid
            className="certificate-inventory"
            loading={loading}
            rows={data?.certs.filter((c) =>
              [c.name, ...c.domains].join(' ').toLowerCase().includes(search.trim().toLowerCase()),
            )}
            rowKey={(c) => c.id}
            empty="尚未签发或导入证书"
            columns={[
              {
                title: '证书 / 域名',
                width: 248,
                cell: (c) => (
                  <div className="entry-cell">
                    <button type="button" className="link-button cert-list-name entry-clip" title={c.name}
                      onClick={() => setFocus(c.id)}>{c.name}</button>
                    <small className="entry-secondary entry-clip" title={c.domains.join('、')}>{c.domains.join('、')}</small>
                  </div>
                ),
              },
              {
                title: '签发',
                width: 125,
                cell: (c) => (
                  <>
                    <CertState c={c} />
                    {c.staging && <small className="subline">Staging</small>}
                    {certFailureReasons(c).length > 0 && (
                      <button type="button" className="cert-failure-reason" onClick={() => setFocus(c.id)}>
                        <span>{certFailureReasons(c).join(' · ')}</span>
                        <small>查看失败详情</small>
                      </button>
                    )}
                    {['failed', 'error'].includes(c.status) && !certFailureReasons(c).length && (
                      <small className="subline">暂无具体失败原因</small>
                    )}
                  </>
                ),
              },
              {
                title: '使用服务',
                cell: (c) => {
                  const bound = (siteCatalog.data || []).filter((s) => s.certificateId === c.id)
                  if (!bound.length) return <span className="entry-secondary">未绑定</span>
                  return <div className="cert-list-usage">
                    <a className="entry-clip link-button" title={bound[0].name}
                      href={routeURL('services', { tab: 'sites', site: bound[0].id })}>{bound[0].name}</a>
                    {bound.length > 1 && <RowMenu items={bound.slice(1).map((site) => ({ label: site.name,
                      run: () => navigate('services', { tab: 'sites', site: site.id }) }))} />}
                  </div>
                },
              },
              {
                title: '证书有效期',
                width: 197,
                cell: (c) => (
                  <div className="cert-list-dates">
                    <span><small>签发</small> {time(c.issuedAt)}</span>
                    <span><small>到期</small> {time(c.expiresAt)}</span>
                  </div>
                ),
              },
              {
                title: '操作',
                width: 146,
                cell: (c) => (
                  <div className="actions">
                    {canReissue(c) && !certificateBusy(c) && (
                      <LinkButton onClick={() => setRenewId(c.id)}>
                        {c.status === 'failed' ? '重试签发' : '重新签发'}
                      </LinkButton>
                    )}
                    {!certificateBusy(c) && siteCatalog.data && !siteCatalog.data.some((site) => site.certificateId === c.id) &&
                      <RowMenu items={[{ label: '删除', danger: true, run: () => setDeleteCert(c) }]} />}
                  </div>
                ),
              },
            ]}
          />
        </Panel>
      ) : (
        <Panel title="托管域名" flush>
          <Grid
            rows={data?.domains}
            loading={loading}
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
                    <LinkButton onClick={() => setRecords(d)}>DNS 解析</LinkButton>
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
          sites={siteCatalog.data || []}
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
      {renew && (
        <ReissueCertificate
          cert={renew}
          close={() => setRenewId('')}
          submitted={() => {
            setRenewId('')
            setFocus(renew.id)
            reload()
          }}
        />
      )}
      {deleteCert && (
        <FormDialog
          title="删除托管证书"
          close={() => setDeleteCert(undefined)}
          ok="确认删除"
          danger
          submit={async () => {
            await request('/certificates/' + ident(deleteCert.id), 'DELETE')
            if (focus === deleteCert.id) setFocus('')
            setDeleteCert(undefined)
            reload()
            Message.success('已删除托管证书')
          }}
        >
          <p>确认删除「{deleteCert.name}」的证书、私钥及签发配置？</p>
        </FormDialog>
      )}
      {edit !== undefined && (
        <DomainForm initial={edit || undefined} close={() => setEdit(undefined)} saved={reload} />
      )}
      {records && <Records domain={records} close={() => setRecords(undefined)} />}
    </>
  )
}
