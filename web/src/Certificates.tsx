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
import { NodeStatus, Revisions } from './node-ui'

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
function Issue({ domains, close, saved }: { domains: Domain[]; close: () => void; saved: () => void }) {
  const [mode, setMode] = useState<'issue' | 'import'>('issue'),
    [name, setName] = useState(''),
    [names, setNames] = useState(''),
    [email, setEmail] = useState(''),
    [challenge, setChallenge] = useState('dns-01'),
    [domainId, setDomain] = useState(''),
    [staging, setStaging] = useState(true),
    [chain, setChain] = useState(''),
    [key, setKey] = useState('')
  return (
    <FormDialog
      title="添加证书"
      close={close}
      ok={mode === 'issue' ? '提交签发' : '导入证书'}
      submit={async () => {
        const target = names
          .trim()
          .split(/[\s,，]+/)
          .filter(Boolean)
        if (!target.length) throw Error('请填写证书域名')
        const options =
          mode === 'import'
            ? { chainPem: chain, keyPem: key }
            : {
                email,
                challenge,
                staging,
                ...(challenge === 'dns-01'
                  ? { domainId, dnsProvider: domains.find((d) => d.id === domainId)?.provider }
                  : {}),
              }
        await request('/certificates', 'POST', { name, domains: target, ...options })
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
        <>
          <Field label="ACME 联系邮箱">
            <input
              required
              type="email"
              autoComplete="off"
              value={email}
              onChange={(e) => setEmail(e.target.value)}
            />
          </Field>
          <Field label="验证方式">
            <select value={challenge} onChange={(e) => setChallenge(e.target.value)}>
              <option value="dns-01">DNS-01 · DNS TXT 验证</option>
              <option value="http-01">HTTP-01 · HTTP 文件验证</option>
            </select>
          </Field>
          {challenge === 'dns-01' ? (
            <Field label="DNS 托管账号" hint="可在「托管域名」中维护服务商和凭据。">
              <select required value={domainId} onChange={(e) => setDomain(e.target.value)}>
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
              value={staging ? 'staging' : 'production'}
              onChange={(e) => setStaging(e.target.value === 'staging')}
            >
              <option value="staging">Staging · 测试证书</option>
              <option value="production">Production · 公信证书</option>
            </select>
          </Field>
        </>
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
    [includePublic, setPublic] = useState(false),
    [replace, setReplace] = useState(false),
    [chain, setChain] = useState(''),
    [key, setKey] = useState('')
  const checks = useResource(
    (s) => request<Check[]>('/certificates/' + ident(cert.id) + '/checks', 'GET', undefined, s),
    [cert.id],
    10000,
  )
  const services = sites.filter((s) => s.enabled && s.certificateId === cert.id),
    targets = nodes.filter((n) => services.some((s) => s.nodeIds?.includes(n.id)))
  return (
    <Sheet title={cert.name} close={close}>
      <Panel title="当前证书" tools={<CertState c={cert} />}>
        <Details
          items={[
            ['域名', cert.domains?.join('、')],
            ['来源', cert.challenge !== 'import' ? "Let's Encrypt · " + cert.challenge : 'PEM 导入'],
            ['签发环境', cert.challenge !== 'import' ? (cert.staging ? 'Staging' : 'Production') : '—'],
            ['到期时间', time(cert.expiresAt)],
            ['上次签发尝试', time(cert.lastAttempt)],
            ['上次更新', time(cert.updatedAt)],
            ['关联服务', services.map((s) => s.name).join('、') || '—'],
            ['公网定时探测', cert.publicProbe ? '已启用' : '已关闭'],
            ['最近错误', cert.lastError || '—'],
          ]}
        />
        <div className="actions gap-top">
          {cert.challenge !== 'import' && (
            <Button
              disabled={cert.status === 'issuing' || cert.status === 'renewing'}
              onClick={() => setAction('renew')}
            >
              立即续期
            </Button>
          )}
          {cert.challenge === 'import' && <Button onClick={() => setReplace(true)}>替换导入证书</Button>}
          <Button onClick={() => setAction('check')}>执行 TLS 探测</Button>
          <Button onClick={() => setAction('monitor')}>公网探测设置</Button>
        </div>
      </Panel>
      <Panel title="部署目标" flush>
        <Grid
          rows={targets}
          rowKey={(n) => n.id}
          empty="暂无绑定此证书的目标 Worker"
          columns={[
            { title: 'Worker', cell: (n) => n.name },
            { title: '状态', cell: (n) => <NodeStatus node={n} /> },
            { title: '目标 / 生效配置', cell: (n) => <Revisions node={n} /> },
          ]}
        />
      </Panel>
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
            action === 'monitor' ? '公网定时探测' : action === 'renew' ? '立即续期证书' : '执行 TLS 探测'
          }
          ok={
            action === 'monitor'
              ? cert.publicProbe
                ? '关闭定时探测'
                : '启用定时探测'
              : action === 'renew'
                ? '提交续期'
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
    [focus, setFocus] = useState(''),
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
      <Heading title="证书与域名" description="管理证书签发、节点 TLS 探测及业务域名解析。">
        <Refresh click={reload} loading={loading} />
        <Button
          type="primary"
          icon={<IconPlus />}
          onClick={() => (tab === 'cert' ? setIssue(true) : setEdit(null))}
        >
          {tab === 'cert' ? '添加证书' : '添加托管域名'}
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
        <Panel title="证书清单" flush>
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
              { title: '验证方式', cell: (c) => (c.challenge === 'import' ? 'PEM 导入' : c.challenge) },
              { title: '有效期至', cell: (c) => time(c.expiresAt) },
              { title: '最近错误', cell: (c) => c.lastError || '—' },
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
      {issue && <Issue domains={data?.domains || []} close={() => setIssue(false)} saved={reload} />}
      {edit !== undefined && (
        <DomainForm initial={edit || undefined} close={() => setEdit(undefined)} saved={reload} />
      )}
      {records && <Records domain={records} close={() => setRecords(undefined)} />}
    </>
  )
}
