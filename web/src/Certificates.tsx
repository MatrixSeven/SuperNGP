import { useState } from 'react'
import { Button, Message } from '@arco-design/web-react'
import { IconPlus } from '@arco-design/web-react/icon'
import { ident, request, time, useResource } from './api'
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
import { AcmeFields, defaultAcme, IngressFields } from './acme-form'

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
  published: '已生成发布版本',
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
  nodes,
  sites,
  close,
  saved,
}: {
  domains: Domain[]
  nodes: NodeRow[]
  sites: Site[]
  close: () => void
  saved: () => void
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
  const inferredIds = [
    ...new Set(
      sites
        .filter(
          (s) =>
            s.enabled &&
            s.domains.some((d) => namesList.some((name) => name.toLowerCase() === d.toLowerCase())),
        )
        .flatMap((s) => s.nodeIds || []),
    ),
  ]
  return (
    <FormDialog
      title="自动申请或导入证书"
      close={close}
      ok={mode === 'issue' ? '提交签发' : '导入证书'}
      submit={async () => {
        if (!namesList.length) throw Error('请填写证书域名')
        if (
          mode === 'issue' &&
          acme.challenge === 'http-01' &&
          !inferredIds.length &&
          !acme.http01NodeIds?.length
        )
          throw Error('当前域名尚无已绑定的服务，请选择至少一台 HTTP-01 公网入口 Worker')
        const options = mode === 'import' ? { chainPem: chain, keyPem: key } : acme
        await request('/certificates', 'POST', { name, domains: namesList, ...options })
        saved()
        close()
      }}
    >
      <Segments
        value={mode}
        onChange={setMode}
        items={[
          ['issue', "Let's Encrypt 签发"],
          ['import', '导入 PEM'],
        ]}
      />
      <Field label="证书名称">
        <input required value={name} onChange={(e) => setName(e.target.value)} />
      </Field>
      <Field label="证书域名" hint="多个域名用空格或换行分开">
        <textarea
          required
          value={names}
          onChange={(e) => setNames(e.target.value)}
          placeholder="example.com *.example.com"
        />
      </Field>
      {mode === 'issue' ? (
        <AcmeFields
          value={acme}
          change={setAcme}
          domains={domains}
          nodes={nodes}
          inferredIds={inferredIds}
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
  const [action, setAction] = useState<'renew' | 'check' | 'monitor'>(),
    [ingress, setIngress] = useState<string[]>(),
    [includePublic, setPublic] = useState(false),
    [cancel, setCancel] = useState(false),
    [replace, setReplace] = useState(false),
    [chain, setChain] = useState(''),
    [key, setKey] = useState('')
  const checks = useResource(
    (s) => request<Check[]>('/certificates/' + ident(cert.id) + '/checks', 'GET', undefined, s),
    [cert.id],
    10000,
  )
  const services = sites.filter((s) => s.enabled && s.certificateId === cert.id)
  const workerName = (id: string) => nodes.find((n) => n.id === id)?.name || id
  return (
    <Sheet title={cert.name} close={close}>
      <Panel title="当前证书" tools={<CertState c={cert} />}>
        <Details
          items={[
            ['域名', cert.domains?.join('、')],
            ['来源', cert.challenge !== 'import' ? "Let's Encrypt · " + cert.challenge : 'PEM 导入'],
            ...(cert.challenge === 'http-01'
              ? ([
                  ['签发 Worker', issuerName(cert, nodes)],
                  [
                    'HTTP-01 验证入口',
                    cert.http01NodeIds?.length
                      ? cert.http01NodeIds.map(workerName).join('、')
                      : '按域名匹配的服务入口选择',
                  ],
                ] as [string, string][])
              : []),
            ['签发环境', cert.challenge !== 'import' ? (cert.staging ? 'Staging' : 'Production') : '—'],
            ['到期时间', time(cert.expiresAt)],
            ['上次签发尝试', time(cert.lastAttempt)],
            ['上次更新', time(cert.updatedAt)],
            ['关联服务', services.map((s) => s.name).join('、') || '—'],
            ['公网定时探测', cert.publicProbe ? '已启用' : '已关闭'],
            ['自动发布', publishState[cert.autoPublish || ''] || '—'],
            ['目标服务', sites.find((s) => s.id === cert.siteId)?.name || cert.siteId || '—'],
            ['最近错误', cert.autoPublishError || cert.lastError || '—'],
          ]}
        />
        {cert.challenge !== 'import' && (
          <p className="hint gap-top">
            Master 定期安排续期，并更新已使用该证书的配置快照。Worker
            收到新版本后校验、重载并回报生效版本。
          </p>
        )}
        <div className="actions gap-top">
          {cert.challenge !== 'import' && cert.status !== 'cancelled' && (
            <Button
              disabled={cert.status === 'issuing' || cert.status === 'renewing'}
              onClick={() => setAction('renew')}
            >
              {cert.status === 'failed' ? '重试签发' : '立即续期'}
            </Button>
          )}
          {cert.challenge === 'http-01' && (
            <Button
              disabled={cert.status === 'issuing' || cert.status === 'renewing'}
              onClick={() => setIngress(cert.http01NodeIds || [])}
            >
              编辑验证入口
            </Button>
          )}
          {cert.siteId && cert.autoPublish === 'pending' && cert.status === 'failed' && (
            <Button onClick={() => setCancel(true)}>取消自动申请</Button>
          )}
          {cert.challenge === 'import' && <Button onClick={() => setReplace(true)}>替换导入证书</Button>}
          <Button onClick={() => setAction('check')}>执行 TLS 探测</Button>
          <Button onClick={() => setAction('monitor')}>公网探测设置</Button>
        </div>
      </Panel>
      <CertificateDeployments id={cert.id} />
      {ingress && (
        <FormDialog
          title="编辑 HTTP-01 验证入口"
          close={() => setIngress(undefined)}
          submit={async () => {
            await request('/certificates/' + ident(cert.id) + '/ingress', 'PUT', {
              http01NodeIds: ingress,
            })
            saved()
            setIngress(undefined)
            Message.success('已保存下次签发使用的验证入口')
          }}
        >
          <IngressFields
            nodes={nodes}
            ids={ingress}
            change={setIngress}
            inferredIds={[
              ...new Set(
                sites
                  .filter((s) => s.enabled && s.domains.some((d) => cert.domains?.includes(d)))
                  .flatMap((s) => s.nodeIds || []),
              ),
            ]}
          />
        </FormDialog>
      )}
      <Panel
        title="TLS 探测结果"
        tools={<Refresh click={checks.reload} loading={checks.loading} />}
        flush
      >
        <ErrorBox error={checks.error} />
        <Grid
          rows={checks.data}
          rowKey={(c) => c.id}
          columns={[
            {
              title: '探测目标',
              cell: (c) => (
                <>
                  {c.domain}
                  <small className="subline">
                    {c.scope === 'public'
                      ? '公网入口'
                      : nodes.find((n) => n.id === c.nodeId)?.name || c.nodeId || '—'}{' '}
                    · {c.address}:{c.port}
                  </small>
                </>
              ),
            },
            {
              title: '结果',
              cell: (c) => <Chip tone={c.ok ? 'good' : 'bad'}>{c.ok ? '通过' : '失败'}</Chip>,
            },
            { title: '时间', cell: (c) => time(c.time) },
            { title: '证书指纹 / 原因', cell: (c) => c.error || c.fingerprint || '—' },
          ]}
        />
      </Panel>
      {cancel && (
        <FormDialog
          title="取消自动申请"
          close={() => setCancel(false)}
          ok="确认取消申请"
          submit={async () => {
            await request('/certificates/' + ident(cert.id) + '/cancel-auto', 'POST', {})
            setCancel(false)
            saved()
          }}
        >
          <p>取消本次失败的自动申请，随后可从服务清单重新设置 HTTPS 参数和验证方式。</p>
        </FormDialog>
      )}
      {replace && (
        <FormDialog
          title="替换导入证书"
          ok="保存并同步"
          close={() => setReplace(false)}
          submit={async () => {
            await request('/certificates/' + ident(cert.id), 'PUT', { chainPem: chain, keyPem: key })
            setReplace(false)
            setChain('')
            setKey('')
            saved()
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
          title={
            action === 'monitor' ? '公网定时探测' : action === 'renew' ? '重新申请证书' : '执行 TLS 探测'
          }
          ok={
            action === 'monitor'
              ? cert.publicProbe
                ? '关闭定时探测'
                : '启用定时探测'
              : action === 'renew'
                ? '提交申请'
                : '开始探测'
          }
          close={() => setAction(undefined)}
          submit={async () => {
            await request(
              '/certificates/' +
                ident(cert.id) +
                '/' +
                action +
                (action === 'check' && includePublic ? '?public=1' : ''),
              action === 'monitor' ? 'PUT' : 'POST',
              action === 'monitor' ? { publicProbe: !cert.publicProbe } : {},
            )
            setAction(undefined)
            checks.reload()
            saved()
            Message.success('请求已处理，请查看结果')
          }}
        >
          <p>
            {action === 'monitor'
              ? 'Master 每小时通过公网 DNS 和系统信任根检查域名的 HTTPS 入口。'
              : action === 'renew'
                ? '使用已保存的 ACME 配置重新申请 ' + cert.name
                : '检查域名与目标节点实际提供的证书。'}
          </p>
          {action === 'check' && (
            <label className="check">
              <input
                type="checkbox"
                checked={includePublic}
                onChange={(e) => setPublic(e.target.checked)}
              />
              同时检查公网入口（443）
            </label>
          )}
        </FormDialog>
      )}
    </Sheet>
  )
}
export default function Certificates() {
  const [tab, setTab] = useState<'cert' | 'dns'>('cert'),
    [issue, setIssue] = useState(false),
    [focus, setFocus] = useState(() => new URLSearchParams(location.hash.split('?')[1]).get('id') || ''),
    [edit, setEdit] = useState<Domain | null>(),
    [records, setRecords] = useState<Domain>()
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
      <Heading
        title="证书自动申请与域名"
        description="通过 Let's Encrypt 自动申请和续期证书，管理托管域名与业务解析。"
      >
        <Refresh click={reload} loading={loading} />
        <Button
          type="primary"
          icon={<IconPlus />}
          onClick={() => (tab === 'cert' ? setIssue(true) : setEdit(null))}
        >
          {tab === 'cert' ? '自动申请 / 导入证书' : '添加托管域名'}
        </Button>
      </Heading>
      <ErrorBox error={error} />
      <div className="tabs-line">
        <Segments
          value={tab}
          onChange={setTab}
          items={[
            ['cert', '证书清单'],
            ['dns', '托管域名与业务 DNS'],
          ]}
        />
      </div>
      {tab === 'cert' ? (
        <Panel
          title="证书清单"
          tools={
            <a className="link-button" href="#ssl-monitors">
              独立 SSL 到期监控 →
            </a>
          }
          flush
        >
          <Grid
            rows={data?.certs}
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
              { title: '状态', cell: (c) => <CertState c={c} /> },
              {
                title: '验证方式 / 签发端',
                cell: (c) =>
                  c.challenge === 'import' ? (
                    'PEM 导入'
                  ) : c.challenge === 'dns-01' ? (
                    'DNS-01 · Master'
                  ) : (
                    <>
                      HTTP-01
                      <small className="subline">{issuerName(c, data?.nodes || [])}</small>
                    </>
                  ),
              },
              { title: '有效期至', cell: (c) => time(c.expiresAt) },
              { title: '服务自动发布', cell: (c) => publishState[c.autoPublish || ''] || '—' },
              { title: '最近错误', cell: (c) => c.autoPublishError || c.lastError || '—' },
              {
                title: '操作',
                cell: (c) => <LinkButton onClick={() => setFocus(c.id)}>详情与探测</LinkButton>,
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
          nodes={data?.nodes || []}
          sites={data?.sites || []}
          close={() => setIssue(false)}
          saved={reload}
        />
      )}
      {edit !== undefined && (
        <DomainForm initial={edit || undefined} close={() => setEdit(undefined)} saved={reload} />
      )}
      {records && <Records domain={records} close={() => setRecords(undefined)} />}
    </>
  )
}
